package api

import (
	"strings"
	"testing"
)

// A list a newer Tasks wrote (ADR 0020, tasks GH #41): reads answer 200 rather
// than 503, the rest of the list takes writes, and a write that would change
// the newer value is refused with the reason.
const newerValueOrg = `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"aa000012","parent":"aa000001","state":"TODO","title":"Unrelated"}
`

func TestNewerValueKeepsTheListServed(t *testing.T) {
	h := newHarnessWith(t, newerValueOrg, "", "")
	for _, path := range []string{"/api/v1/meta", "/api/v1/tasks", "/api/v1/tasks/aa000010", "/readyz"} {
		assertStatus(t, h.get(path), 200)
	}
	if got, _ := h.get("/api/v1/tasks/aa000010").dig("data", "recurrence").(string); got != "y:07-04@09:00" {
		t.Errorf("recurrence = %q, want the stored value", got)
	}

	retitle := h.json("PATCH", "/api/v1/tasks/aa000010", `{"title":"Send the holiday cards"}`, h.withIfMatch(h.etagOf("aa000010")))
	assertStatus(t, retitle, 200)
	done := h.json("PATCH", "/api/v1/tasks/aa000012", `{"state":"DONE"}`, h.withIfMatch(h.etagOf("aa000012")))
	assertStatus(t, done, 200)

	refused := h.json("PATCH", "/api/v1/tasks/aa000010", `{"state":"DONE"}`, h.withIfMatch(h.etagOf("aa000010")))
	if refused.Status < 400 || refused.Status >= 500 || !strings.Contains(refused.Body, "written by a newer Tasks") {
		t.Fatalf("completing a newer repeat = %d %s, want a 4xx naming the newer Tasks", refused.Status, refused.Body)
	}
	if !strings.Contains(string(h.storeBytes()), `"recur":"y:07-04@09:00"`) {
		t.Error("the newer value did not survive the writes")
	}
}
