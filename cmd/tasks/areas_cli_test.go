package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// daymark GH #4 through the CLI: the same create, order and remove the HTTP
// routes offer.
func TestCLIAreasCreateMoveAndRemove(t *testing.T) {
	dir := seedStore(t, projectLifecycleFixture+`{"type":"section","id":"aaaa0005","title":"Work"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"TODO","title":"File report"}
`)
	order := func() []string {
		t.Helper()
		listed := runCLI(t, dir, "projects", "--all", "--file-order", "--json")
		var rows []map[string]any
		if err := json.Unmarshal([]byte(listed.stdout), &rows); err != nil || listed.status != 0 {
			t.Fatalf("list: %d %q %q", listed.status, listed.stdout, listed.stderr)
		}
		titles := []string{}
		for _, row := range rows {
			titles = append(titles, row["title"].(string))
		}
		return titles
	}
	created := projectJSON(t, runCLI(t, dir, "project", "create", "Home", "--area", "--json"))
	if created["kind"] != "area" {
		t.Fatalf("created %#v", created)
	}
	if got := strings.Join(order(), ","); got != "Active project,Finished project,Work,Home" {
		t.Fatalf("order %s", got)
	}
	if moved := runCLI(t, dir, "project", "move", "Home", "--before", "Work"); moved.status != 0 {
		t.Fatalf("move: %#v", moved)
	}
	if got := strings.Join(order(), ","); got != "Active project,Finished project,Home,Work" {
		t.Fatalf("order after move %s", got)
	}
	if bad := runCLI(t, dir, "project", "move", "Home", "--after", "Active project"); bad.status == 0 {
		t.Fatal("moved an area among projects")
	}
	before, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl"))
	refused := runCLI(t, dir, "project", "remove", "Work")
	if refused.status == 0 || !strings.Contains(refused.stderr, "only an empty project or area") {
		t.Fatalf("remove non-empty: %#v", refused)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl")); string(after) != string(before) {
		t.Fatal("a refused removal changed the file")
	}
	if removed := runCLI(t, dir, "project", "rm", "Home"); removed.status != 0 || !strings.Contains(removed.stdout, `removed "Home"`) {
		t.Fatalf("remove: %#v", removed)
	}
	if got := strings.Join(order(), ","); got != "Active project,Finished project,Work" {
		t.Fatalf("order after remove %s", got)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 {
		t.Fatalf("undo: %#v", undo)
	}
	if got := strings.Join(order(), ","); got != "Active project,Finished project,Home,Work" {
		t.Fatalf("order after undo %s", got)
	}
}

// Review of GH #4: the CLI names the section a person means, refuses the
// structural ones, checks titles like HTTP, and dry runs tell the truth.
func TestCLIAreaRefsAndRefusals(t *testing.T) {
	dir := seedStore(t, projectLifecycleFixture+`{"type":"section","id":"aaaa0008","parent":"aaaa0001","title":"Projects for fall"}
{"type":"section","id":"aaaa0005","title":"Done pile"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"DONE","title":"Old","closed":"2026-07-01"}
{"type":"section","id":"aaaa0007","title":"Done pile 2"}
`)
	if checked := runCLI(t, dir, "check"); checked.status != 0 {
		t.Fatalf("fixture invalid: %#v", checked)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl"))
	for _, args := range [][]string{
		{"project", "remove", "Done pile"},
		{"project", "remove", "Projects"},
		{"project", "remove", "Done pile", "--dry-run"},
		{"project", "move", "Projects", "--after", "Done pile"},
		{"project", "move", "Active project", "--after", "Done pile", "--dry-run"},
		{"project", "create", "done PILE"},
	} {
		if result := runCLI(t, dir, args...); result.status == 0 {
			t.Errorf("%v succeeded: %#v", args, result)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl")); string(after) != string(before) {
		t.Fatal("a refused command changed the file")
	}
	if moved := runCLI(t, dir, "project", "move", "Done pile", "--after", "Done pile 2"); moved.status != 0 {
		t.Fatalf("a finished-only area must still move: %#v", moved)
	}
	if removed := runCLI(t, dir, "project", "remove", "Done pile 2"); removed.status != 0 {
		t.Fatalf("remove exact: %#v", removed)
	}
}
