package api

import (
	"strings"
	"testing"
)

// daymark GH #3 / ADR 0018: a task's checklist is a field, written whole
// through PATCH, migrated once from note lines, and reset by a repeat.
const checklistFixture = `{"type":"meta","version":2}
{"type":"section","id":"cccc0001","title":"Inbox"}
{"type":"task","id":"cccc0002","parent":"cccc0001","state":"TODO","title":"Routine","scheduled":"2026-07-15","recur":"++1d","body":"Captured [2026-07-01].\nSteps:\n- [x] first\n- [ ] second"}
{"type":"task","id":"cccc0003","parent":"cccc0001","state":"TODO","title":"Plain","body":"No list here"}
`

func TestChecklistMigratesPatchesAndResetsOnARoll(t *testing.T) {
	h := newHarnessWith(t, checklistFixture, "", "")
	migrated := h.do(request{method: "POST", path: "/api/v1/migrations/checklists"})
	assertStatus(t, migrated, 200)
	assertStrings(t, stringsOf(migrated.dig("data", "migrated_ids")), []string{"cccc0002"}, "migrated")
	if migrated.dig("meta", "changed") != true {
		t.Fatal("a migration that moved lines must report a change")
	}
	task := h.get("/api/v1/tasks/cccc0002")
	assertStrings(t, stringsOf(task.dig("data", "body")), []string{"Captured [2026-07-01].", "Steps:"}, "body")
	if got := h.recordFor("Routine")["checklist"]; got == nil {
		t.Fatalf("no checklist field: %s", h.storeBytes())
	}
	if !strings.Contains(string(h.storeBytes()), `"checklist":[{"title":"first","done":true},{"title":"second"}],"body"`) {
		t.Fatalf("stored form: %s", h.storeBytes())
	}
	// A second run moves nothing and writes nothing.
	before := string(h.storeBytes())
	again := h.do(request{method: "POST", path: "/api/v1/migrations/checklists"})
	assertStatus(t, again, 200)
	if again.dig("meta", "changed") != false || string(h.storeBytes()) != before {
		t.Fatal("a second migration wrote")
	}

	// PATCH replaces the checklist whole, headings and notes included.
	patched := h.json("PATCH", "/api/v1/tasks/cccc0002",
		`{"checklist":[{"heading":"Morning"},{"title":"first","done":true,"note":"slowly"},{"title":"second","done":true}]}`,
		h.withIfMatch(h.etagOf("cccc0002")))
	assertStatus(t, patched, 200)
	if len(patched.dig("data", "checklist").([]any)) != 3 {
		t.Fatalf("patched %v", patched.dig("data", "checklist"))
	}
	// Completing the repeat opens every entry for the next occurrence.
	done := h.json("PATCH", "/api/v1/tasks/cccc0002", `{"state":"DONE"}`, h.withIfMatch(h.etagOf("cccc0002")))
	assertStatus(t, done, 200)
	if !strings.Contains(string(h.storeBytes()), `"checklist":[{"heading":"Morning"},{"title":"first","note":"slowly"},{"title":"second"}]`) {
		t.Fatalf("after the roll: %s", h.storeBytes())
	}
	// null clears it; a bad item is refused and nothing is written.
	bad := h.json("PATCH", "/api/v1/tasks/cccc0003", `{"checklist":[{"title":"x","heading":"y"}]}`, h.withIfMatch(h.etagOf("cccc0003")))
	assertStatus(t, bad, 422)
	cleared := h.json("PATCH", "/api/v1/tasks/cccc0002", `{"checklist":null}`, h.withIfMatch(h.etagOf("cccc0002")))
	assertStatus(t, cleared, 200)
	if strings.Contains(string(h.storeBytes()), `"checklist"`) {
		t.Fatal("null did not clear the checklist")
	}
	// A create may start with one.
	created := h.json("POST", "/api/v1/tasks", `{"title":"Pack","checklist":[{"title":"socks"}]}`, nil)
	assertStatus(t, created, 201)
	if len(created.dig("data", "checklist").([]any)) != 1 {
		t.Fatalf("created %v", created.dig("data", "checklist"))
	}
}

// Review: two clients replacing a checklist under one ETag can't both win.
func TestChecklistEditsChangeTheTaskRevision(t *testing.T) {
	h := newHarnessWith(t, checklistFixture, "", "")
	tag := h.etagOf("cccc0003")
	first := h.json("PATCH", "/api/v1/tasks/cccc0003", `{"checklist":[{"title":"a"}]}`, h.withIfMatch(tag))
	assertStatus(t, first, 200)
	second := h.json("PATCH", "/api/v1/tasks/cccc0003", `{"checklist":[{"title":"b"}]}`, h.withIfMatch(tag))
	assertStatus(t, second, 412)
	if !strings.Contains(string(h.storeBytes()), `"checklist":[{"title":"a"}]`) {
		t.Fatalf("the first edit was lost: %s", h.storeBytes())
	}
	// Members a newer writer added survive a read-modify-write.
	kept := h.json("PATCH", "/api/v1/tasks/cccc0003", `{"checklist":[{"title":"a","color":"red","done":true}]}`, h.withIfMatch(h.etagOf("cccc0003")))
	assertStatus(t, kept, 200)
	if !strings.Contains(string(h.storeBytes()), `"checklist":[{"title":"a","done":true,"color":"red"}]`) {
		t.Fatalf("unknown member: %s", h.storeBytes())
	}
}
