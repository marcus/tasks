package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCLIDeleteGuardsDescendantNotes(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"task","id":"00000001","state":"NEXT","title":"Parent"}
{"type":"task","id":"00000002","parent":"00000001","state":"TODO","title":"Child"}
`)
	token := func() string {
		res := runCLI(t, dir, "history", "--json")
		var doc struct {
			Revision string `json:"store_revision"`
		}
		if res.status != 0 || json.Unmarshal([]byte(res.stdout), &doc) != nil || doc.Revision == "" {
			t.Fatalf("history: %+v", res)
		}
		return doc.Revision
	}
	before := token()
	if edited := runCLI(t, dir, "note", "00000002", "other writer"); edited.status != 0 {
		t.Fatalf("note: %+v", edited)
	}
	current := storeBytes(t, dir)
	remove := func(pin string) cliResult {
		return runCLI(t, dir, "delete", "00000001", "--cascade", "--store-revision", pin, "--json")
	}
	if empty := remove(""); empty.status == 0 {
		t.Fatal("empty pin silently disabled guard")
	}
	if stale := remove(before); stale.status == 0 || !strings.Contains(stale.stdout, "stale") || current != storeBytes(t, dir) {
		t.Fatalf("stale delete: %+v", stale)
	}
	if deleted := remove(token()); deleted.status != 0 || strings.Contains(storeBytes(t, dir), "00000002") {
		t.Fatalf("fresh delete: %+v", deleted)
	}
}
