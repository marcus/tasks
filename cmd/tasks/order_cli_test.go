package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const orderFixture = `{"type":"meta","version":2}
{"type":"section","id":"0e000001","title":"Inbox"}
{"type":"task","id":"0e000002","parent":"0e000001","state":"TODO","title":"Alpha"}
{"type":"task","id":"0e000003","parent":"0e000001","state":"NEXT","title":"Bravo"}
{"type":"task","id":"0e000004","parent":"0e000001","state":"DONE","title":"Charlie","closed":"2026-07-01"}
`

// ADR 0019 through the CLI: the same order write and clear the HTTP routes
// offer, with refs resolved like any other command's.
func TestCLIOrderAViewAndClearIt(t *testing.T) {
	dir := seedStore(t, orderFixture)
	stored := func() string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "tasks.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	ordered := runCLI(t, dir, "order", "today", "Charlie", "0e000002", "Bravo", "--json")
	var document struct {
		View    string   `json:"view"`
		TaskIDs []string `json:"task_ids"`
		Changed bool     `json:"changed"`
	}
	if ordered.status != 0 || json.Unmarshal([]byte(ordered.stdout), &document) != nil ||
		document.View != "today" || !document.Changed || strings.Join(document.TaskIDs, ",") != "0e000002,0e000003,0e000004" {
		t.Fatalf("order: %#v", ordered)
	}
	if !strings.Contains(stored(), `"title":"Alpha","ranks":{"today":"`) {
		t.Fatalf("stored: %s", stored())
	}
	// The task --json output carries the ranks.
	shown := runCLI(t, dir, "show", "0e000002", "--json")
	if shown.status != 0 || !strings.Contains(shown.stdout, `"ranks":{"today":"`) {
		t.Fatalf("show: %#v", shown)
	}
	same := runCLI(t, dir, "order", "today", "Charlie", "Alpha")
	if same.status != 0 || !strings.Contains(same.stdout, "already in that order") {
		t.Fatalf("no-op: %#v", same)
	}
	for _, args := range [][]string{
		{"order", "today"},
		{"order", "today", "--clear", "Alpha"},
		{"order", "Today", "Alpha"},
		{"order", "today", "Alpha", "0e000002"},
		{"order", "today", "Alpha", "--store-revision", "s1.stale"},
		{"order", "today", "Nope"},
	} {
		before := stored()
		if refused := runCLI(t, dir, args...); refused.status == 0 || stored() != before {
			t.Errorf("%v: %#v", args, refused)
		}
	}
	cleared := runCLI(t, dir, "order", "today", "--clear")
	if cleared.status != 0 || !strings.Contains(cleared.stdout, "from 3 tasks") || strings.Contains(stored(), `"ranks"`) {
		t.Fatalf("clear: %#v %s", cleared, stored())
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || !strings.Contains(stored(), `"ranks"`) {
		t.Fatalf("undo: %#v", undo)
	}
}
