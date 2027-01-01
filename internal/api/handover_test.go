package api

import (
	"strings"
	"testing"
)

// Delegate, claim, report, hand in, send back, over HTTP: who may write what,
// which preconditions each route takes, and what the task resource says.
func TestHandoverOverHTTP(t *testing.T) {
	h := newBatchHarness(t)
	route := "/api/v1/tasks/" + batchAccepted
	current := func() map[string]string { return h.withIfMatch(h.etagOf(batchAccepted)) }
	wildcard := h.withIfMatch("*")
	marker := func(a answer) map[string]any {
		t.Helper()
		assertStatus(t, a, 200)
		out, _ := a.data()["delegation"].(map[string]any)
		return out
	}
	assertStatus(t, h.json("POST", route+"/delegate", `{"mode":"research"}`, current()), 200)
	assertError(t, h.json("PUT", route+"/progress", `{"text":"x","worker":"clara/1","claimed_at":"2026-01-01T00:00:00Z"}`, wildcard), 409, "conflict")
	claim := marker(h.json("POST", route+"/claim", `{"worker":"clara/1"}`, current()))
	held := `,"worker":"clara/1","claimed_at":"` + claim["at"].(string) + `"}`

	before := h.etagOf(batchAccepted)
	assertError(t, h.json("PUT", route+"/progress", `{"text":"x"`+held, nil), 428, "missing_precondition")
	first := h.json("PUT", route+"/progress", `{"text":"Reading"`+held, wildcard)
	if line, _ := marker(first)["progress"].(map[string]any); line["text"] != "Reading" || line["at"] == nil {
		t.Fatalf("progress = %v", first.Body)
	}
	if first.dig("meta", "changed") != true || h.etagOf(batchAccepted) != before {
		t.Fatal("a progress line must be written and leave the revision alone")
	}
	soon := h.json("PUT", route+"/progress", `{"text":"Too soon"`+held, wildcard)
	assertStatus(t, soon, 200)
	if soon.dig("meta", "changed") != false || soon.dig("meta", "retry_after_seconds") != float64(15) {
		t.Fatalf("throttled meta = %s", soon.Body)
	}
	refused := h.json("PUT", route+"/result", strings.Replace(`{"summary":"x"`+held, "clara/1", "clara/2", 1), wildcard)
	assertError(t, refused, 409, "conflict")
	if refused.dig("error", "details", "holder") != "clara/1" {
		t.Fatalf("details = %s", refused.Body)
	}
	assertError(t, h.json("PUT", route+"/progress", `{"text":"x","worker":"clara/1","claimed_at":"2026-01-01T00:00:00Z"}`, wildcard), 409, "conflict")
	for _, body := range []string{`{"text":"x"}`, `{"text":"x","worker":"clara/1"}`, `{"text":"x","percent":3` + held, `{"text":"` + strings.Repeat("x", 201) + `"` + held} {
		assertError(t, h.json("PUT", route+"/progress", body, wildcard), 422, "validation_failed")
	}

	assertError(t, h.json("POST", route+"/send_back", `{"note":"No result yet"}`, current()), 422, "validation_failed")
	assertStrings(t, h.get("/api/v1/tasks?scope=awaiting_review").ids(), []string{}, "nothing waits yet")
	done := h.json("PUT", route+"/result", `{"summary":"Go.\n\nBecause.","work_ref":"pr/1"`+held, wildcard)
	got := marker(done)
	if result, _ := got["result"].(map[string]any); result["summary"] != "Go.\n\nBecause." || got["status"] != "claimed" ||
		got["work_ref"] != "pr/1" || done.data()["awaiting_review"] != true || done.data()["state"] != "TODO" {
		t.Fatalf("result = %s", done.Body)
	}
	assertStrings(t, h.get("/api/v1/tasks?scope=awaiting_review").ids(), []string{batchAccepted}, "scope=awaiting_review")
	for _, query := range []string{"&state=DONE", "&delegated=true", "&agent=clara"} {
		assertError(t, h.get("/api/v1/tasks?scope=awaiting_review"+query), 422, "validation_failed")
	}

	// Sending back is a decision about the result that was read.
	assertError(t, h.json("POST", route+"/send_back", `{"note":"More"}`, wildcard), 428, "missing_precondition")
	assertError(t, h.json("POST", route+"/send_back", `{"note":"More"}`, h.withIfMatch(before)), 412, "stale_revision")
	back := h.json("POST", route+"/send_back", `{"note":"More"}`, current())
	got = marker(back)
	if note, _ := got["sent_back"].(map[string]any); note["note"] != "More" || got["status"] != "ready" || got["agent"] != "clara" ||
		got["result"] != nil || back.data()["awaiting_review"] != false || back.data()["agent_ready"] != true {
		t.Fatalf("sent back = %s", back.Body)
	}
}
