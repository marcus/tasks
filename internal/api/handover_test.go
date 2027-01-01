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
	assertError(t, h.json("PUT", route+"/progress", `{"text":"x","worker":"clara/1"}`, wildcard), 409, "conflict")
	assertStatus(t, h.json("POST", route+"/claim", `{"worker":"clara/1"}`, current()), 200)

	before := h.etagOf(batchAccepted)
	assertError(t, h.json("PUT", route+"/progress", `{"text":"x","worker":"clara/1"}`, nil), 428, "missing_precondition")
	first := h.json("PUT", route+"/progress", `{"text":"Reading","worker":"clara/1"}`, wildcard)
	if line, _ := marker(first)["progress"].(map[string]any); line["text"] != "Reading" || line["at"] == nil {
		t.Fatalf("progress = %v", first.Body)
	}
	if first.dig("meta", "changed") != true || h.etagOf(batchAccepted) != before {
		t.Fatal("a progress line must be written and leave the revision alone")
	}
	soon := h.json("PUT", route+"/progress", `{"text":"Too soon","worker":"clara/1"}`, wildcard)
	assertStatus(t, soon, 200)
	if soon.dig("meta", "changed") != false || soon.dig("meta", "retry_after_seconds") != float64(15) {
		t.Fatalf("throttled meta = %s", soon.Body)
	}
	refused := h.json("PUT", route+"/result", `{"summary":"x","worker":"clara/2"}`, wildcard)
	assertError(t, refused, 409, "conflict")
	if refused.dig("error", "details", "holder") != "clara/1" {
		t.Fatalf("details = %s", refused.Body)
	}
	for _, body := range []string{`{"text":"x"}`, `{"text":"x","worker":"clara/1","percent":3}`, `{"text":"` + strings.Repeat("x", 201) + `","worker":"clara/1"}`} {
		assertError(t, h.json("PUT", route+"/progress", body, wildcard), 422, "validation_failed")
	}

	assertError(t, h.json("POST", route+"/send_back", `{"note":"No result yet"}`, current()), 422, "validation_failed")
	assertStrings(t, h.get("/api/v1/tasks?scope=awaiting_review").ids(), []string{}, "nothing waits yet")
	done := h.json("PUT", route+"/result", `{"summary":"Go.\n\nBecause.","worker":"clara/1","work_ref":"pr/1"}`, wildcard)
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
