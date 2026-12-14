package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

const projectRefusalFixture = `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"section","id":"aa000002","title":"Projects"}
{"type":"section","id":"aa000003","parent":"aa000002","title":"Garden"}
{"type":"task","id":"aa000010","parent":"aa000003","state":"NEXT","title":"Plant"}
{"type":"task","id":"aa000011","parent":"aa000003","state":"TODO","title":"Water"}
{"type":"section","id":"aa000004","title":"Home"}
{"type":"task","id":"aa000012","parent":"aa000004","state":"TODO","title":"Fix the gate"}
`

// tasks GH #46: project complete and drop said only "failed to complete
// project" when the store refused with a reason, so an area could not be told
// from a broken store. The reason names the way forward: it follows the
// command's own line, in the prose and in the --json document, and nothing is
// written.
func TestProjectCloseSaysWhyItIsRefused(t *testing.T) {
	refusals := []struct{ ref, why string }{
		{"Home", taskquery.SectionActionRefusal(taskquery.SectionArea, "complete")},
		{"Garden", "clear task chains, flows and weather holds"},
	}
	for _, verb := range []string{"complete", "drop"} {
		dir := seedStore(t, projectRefusalFixture)
		if set := runCLI(t, dir, "chain", "set", "aa000010", "aa000011"); set.status != 0 {
			t.Fatalf("chain set = %d %q", set.status, set.stderr)
		}
		before := storeBytes(t, dir)
		for _, refusal := range refusals {
			if refusal.why == "" {
				t.Fatalf("no refusal text for %s", refusal.ref)
			}
			refused := runCLI(t, dir, "project", verb, refusal.ref)
			lines := strings.Split(strings.TrimSpace(refused.stderr), "\n")
			if refused.status != 1 || len(lines) != 2 ||
				lines[0] != "failed to "+verb+" project" || !strings.HasPrefix(lines[1], refusal.why) {
				t.Errorf("project %s %s = %d %q, want the command's line then %q",
					verb, refusal.ref, refused.status, refused.stderr, refusal.why)
			}

			asJSON := runCLI(t, dir, "project", verb, refusal.ref, "--json")
			var doc map[string]any
			if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil {
				t.Fatalf("project %s %s --json printed %q: %v", verb, refusal.ref, asJSON.stdout, err)
			}
			message, _ := doc["message"].(string)
			if asJSON.status != 1 || doc["error"] != "conflict" || doc["rolled_back"] != false ||
				!strings.Contains(message, refusal.why) {
				t.Errorf("project %s %s --json = %d %v, want a conflict whose message holds %q",
					verb, refusal.ref, asJSON.status, doc, refusal.why)
			}
		}
		if storeBytes(t, dir) != before {
			t.Errorf("a refused project %s changed the file", verb)
		}
	}
}

// A command that already leads with the store's reason passes it as the
// summary, and the refusal says it once, in the prose and in --json. The
// commands that do this (project rename, move, remove, place) refuse most of
// these cases before they write, so the adapter is exercised directly.
func TestARefusalThatLeadsWithItsReasonSaysItOnce(t *testing.T) {
	const reason = "only an empty project or area can be removed; move or archive what it holds first"
	result := store.MutationResult{Status: store.MutationConflict, Errors: []string{reason}}
	for _, args := range [][]string{{"project", "remove", "Home"}, {"project", "remove", "Home", "--json"}} {
		stdout, stderr := captureOutput(t, func() int {
			return mutationResultFailed(result, args, "project remove", reason)
		})
		if stdout.status != 1 || strings.TrimSpace(stderr.text) != reason {
			t.Errorf("%v: stderr = %d %q, want the reason once", args, stdout.status, stderr.text)
		}
		if len(args) == 4 {
			var doc map[string]any
			if err := json.Unmarshal([]byte(stdout.text), &doc); err != nil || doc["message"] != reason {
				t.Errorf("%v: --json printed %q (%v), want the reason once as message", args, stdout.text, err)
			}
		}
	}
}
