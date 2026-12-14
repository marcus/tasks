package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/determinism"
)

func runCLIWithEnv(t *testing.T, dir string, extra map[string]string, argv ...string) cliResult {
	t.Helper()
	previousEnv := env
	env = determinism.Env{
		"TASKS_FILE":      filepath.Join(dir, "tasks.jsonl"),
		"TASKS_ARCHIVE":   filepath.Join(dir, "archive.jsonl"),
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "cfg"),
		"TASKS_PIN_NOW":   "2026-07-20T12:00:00Z",
		"TZ":              "UTC",
	}
	for key, value := range extra {
		env[key] = value
	}
	defer func() { env = previousEnv }()
	stdout, stderr := captureOutput(t, func() int { return run(argv) })
	return cliResult{stdout: stdout.text, stderr: stderr.text, status: stdout.status}
}

// --by wins, then TASKS_PROPOSER, then TASKS_WORKER_ID as an agent, then
// nothing; the value lands in the record and every read shows it.
func TestCLIProposeRecordsWhoProposedIt(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	for _, tc := range []struct {
		title string
		env   map[string]string
		args  []string
		want  any
	}{
		{"By flag", map[string]string{"TASKS_PROPOSER": "Env"}, []string{"--by", "Wren", "--by-kind", "agent"},
			map[string]any{"name": "Wren", "kind": "agent"}},
		{"By env", map[string]string{"TASKS_PROPOSER": "Pat", "TASKS_PROPOSER_KIND": "Human", "TASKS_WORKER_ID": "w/1"}, nil,
			map[string]any{"name": "Pat", "kind": "human"}},
		{"By worker", map[string]string{"TASKS_WORKER_ID": "claude-code/abc"}, nil,
			map[string]any{"name": "claude-code/abc", "kind": "agent"}},
		{"By nobody", nil, nil, nil},
		{"By capture", nil, []string{"--by", "Wren"}, map[string]any{"name": "Wren"}},
	} {
		verb := []string{"propose", tc.title}
		if tc.title == "By capture" {
			verb = []string{"capture", tc.title, "--state", "PROPOSED"}
		}
		result := runCLIWithEnv(t, dir, tc.env, append(verb, tc.args...)...)
		if result.status != 0 {
			t.Fatalf("%s: exit %d, stderr %q", tc.title, result.status, result.stderr)
		}
		got, present := recordForTitle(t, dir, tc.title)["proposed_by"]
		if tc.want == nil && present {
			t.Fatalf("%s: proposed_by = %#v, want absent", tc.title, got)
		}
		if tc.want != nil && !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: proposed_by = %#v, want %#v", tc.title, got, tc.want)
		}
	}

	shown := runCLI(t, dir, "show", "By flag")
	if !strings.Contains(shown.stdout, "  proposed by: Wren (agent)\n") {
		t.Fatalf("show = %q", shown.stdout)
	}
	listed := runCLI(t, dir, "list", "--proposed")
	if !strings.Contains(listed.stdout, "By flag") || !strings.Contains(listed.stdout, "(proposed by Wren)") {
		t.Fatalf("list --proposed = %q", listed.stdout)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(runCLI(t, dir, "show", "By env", "--json").stdout), &row); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(row["proposed_by"], map[string]any{"name": "Pat", "kind": "human"}) {
		t.Fatalf("show --json proposed_by = %#v", row["proposed_by"])
	}
	if err := json.Unmarshal([]byte(runCLI(t, dir, "show", "By nobody", "--json").stdout), &row); err != nil {
		t.Fatal(err)
	}
	if value, ok := row["proposed_by"]; !ok || value != nil {
		t.Fatalf("an unknown proposer is null, got %#v (present %v)", value, ok)
	}
}

func TestCLIRefusesAProposerItCannotStore(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	before := storeBytes(t, dir)
	for _, tc := range []struct {
		env  map[string]string
		args []string
		want string
	}{
		{nil, []string{"capture", "Plain", "--by", "Wren"}, "--by and --by-kind are only for proposals"},
		{nil, []string{"propose", "Kind only", "--by-kind", "agent"}, "--by-kind needs --by"},
		{nil, []string{"propose", "Bad kind", "--by", "Wren", "--by-kind", "robot"}, "--by: proposed_by.kind must be agent or human"},
		{nil, []string{"propose", "Padded", "--by", " Wren"}, "--by: proposed_by.name must not start or end with whitespace"},
		{map[string]string{"TASKS_PROPOSER": "a\x1bb"}, []string{"propose", "Escaped"},
			"TASKS_PROPOSER: proposed_by.name must be a single line without control characters"},
		{nil, []string{"propose", "No value", "--by"}, "missing value for --by"},
	} {
		result := runCLIWithEnv(t, dir, tc.env, tc.args...)
		if result.status == 0 || !strings.Contains(result.stderr, tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", tc.args, result.status, result.stderr, tc.want)
		}
	}
	if storeBytes(t, dir) != before {
		t.Fatal("a refused proposer wrote")
	}
}
