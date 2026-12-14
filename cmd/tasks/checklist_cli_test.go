package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// daymark GH #3 / ADR 0018 through the CLI: the same checklist PATCH writes.
func TestCLIChecklistVerbsAndMigration(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"Trip","body":"Captured [2026-07-01].\n- [x] Passport\n- [ ] Chargers"}
`)
	file := filepath.Join(dir, "tasks.jsonl")
	if migrated := runCLI(t, dir, "migrate", "checklists", "--json"); migrated.status != 0 || !strings.Contains(migrated.stdout, `"migrated_ids":["aaaa0002"]`) {
		t.Fatalf("migrate: %#v", migrated)
	}
	if again := runCLI(t, dir, "migrate", "checklists"); again.status != 0 || !strings.Contains(again.stdout, "no checklists to migrate") {
		t.Fatalf("second migrate: %#v", again)
	}
	steps := [][]string{
		{"checklist", "Trip", "add", "Adapters", "--note", "two of them"},
		{"checklist", "Trip", "heading", "Later"},
		{"checklist", "Trip", "check", "2"},
		{"checklist", "Trip", "uncheck", "1"},
		{"checklist", "Trip", "remove", "4"},
		{"checklist", "Trip", "cancel", "1"},
		{"checklist", "Trip", "uncancel", "1"},
	}
	for _, args := range steps {
		if result := runCLI(t, dir, args...); result.status != 0 {
			t.Fatalf("%v: %#v", args, result)
		}
	}
	raw, _ := os.ReadFile(file)
	want := `"checklist":[{"title":"Passport"},{"title":"Chargers","done":true},{"title":"Adapters","note":"two of them"}]`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("stored %s\nwant %s", raw, want)
	}
	listed := runCLI(t, dir, "checklist", "Trip")
	if listed.status != 0 || !strings.Contains(listed.stdout, "  2  [x] Chargers") {
		t.Fatalf("list: %#v", listed)
	}
	for _, args := range [][]string{
		{"checklist", "Trip", "check", "9"},
		{"checklist", "Trip", "--set-json", `[{"title":"a","heading":"b"}]`},
		{"checklist", "Trip", "bogus"},
		{"checklist", "Trip", "--set-json", ""},
	} {
		if result := runCLI(t, dir, args...); result.status == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	if set := runCLI(t, dir, "checklist", "Trip", "--set-json", `[]`); set.status != 0 {
		t.Fatalf("clear: %#v", set)
	}
	if raw, _ := os.ReadFile(file); strings.Contains(string(raw), `"checklist"`) {
		t.Fatal("an empty checklist must leave no field")
	}
}
