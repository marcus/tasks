package api

import (
	"testing"
	"time"
)

func TestRecurrenceStartAnchorThroughCreatePatchAndCompletion(t *testing.T) {
	h := newHarnessConfigured(t, func(h *harness) { h.now = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) })
	created := h.json("POST", "/api/v1/tasks", `{"title":"Window","scheduled":"2026-12-06","deadline":"2026-12-07","recurrence":".+1m","recur_anchor":"scheduled"}`, nil)
	assertStatus(t, created, 201)
	id := created.data()["id"].(string)
	if created.data()["recur_anchor"] != "scheduled" {
		t.Fatal(created.data())
	}
	rolled := h.json("PATCH", "/api/v1/tasks/"+id, `{"state":"DONE"}`, h.withIfMatch(created.etag()))
	assertStatus(t, rolled, 200)
	if rolled.data()["scheduled"] != "2027-01-06" || rolled.data()["deadline"] != "2027-01-07" {
		t.Fatal(rolled.data())
	}
	cleared := h.json("PATCH", "/api/v1/tasks/"+id, `{"recur_anchor":null}`, h.withIfMatch(rolled.etag()))
	assertStatus(t, cleared, 200)
	if cleared.data()["recur_anchor"] != nil {
		t.Fatal(cleared.data())
	}
	assertStatus(t, h.json("PATCH", "/api/v1/tasks/"+id, `{"recur_anchor":"scheduled"}`, h.withIfMatch(rolled.etag())), 412)
	set := h.json("PATCH", "/api/v1/tasks/"+id, `{"recur_anchor":"scheduled"}`, h.withIfMatch(cleared.etag()))
	assertStatus(t, set, 200)
	cleared = h.json("PATCH", "/api/v1/tasks/"+id, `{"recurrence":null}`, h.withIfMatch(set.etag()))
	assertStatus(t, cleared, 200)
	if cleared.data()["recur_anchor"] != nil {
		t.Fatal(cleared.data())
	}
	for _, body := range []string{`{"recur_anchor":"scheduled"}`, `{"recurrence":".+1m","recur_anchor":"deadline"}`, `{"recurrence":".+1m","recur_anchor":true}`} {
		assertStatus(t, h.json("POST", "/api/v1/tasks", `{"title":"Bad",`+body[1:], nil), 422)
	}
}

func TestAtomicRecurrenceAnchorPATCHMatchesCreateReachability(t *testing.T) {
	h := newHarness(t)
	created := h.json("POST", "/api/v1/tasks", `{"title":"Parity","scheduled":"2028-01-01","deadline":"2029-01-01","recurrence":"2y:02:5fri","recur_anchor":"scheduled"}`, nil)
	assertStatus(t, created, 201)
	bare := h.json("POST", "/api/v1/tasks", `{"title":"Parity via patch","scheduled":"2028-01-01","deadline":"2029-01-01"}`, nil)
	assertStatus(t, bare, 201)
	id := bare.data()["id"].(string)
	patched := h.json("PATCH", "/api/v1/tasks/"+id, `{"recurrence":"2y:02:5fri","recur_anchor":"scheduled"}`, h.withIfMatch(bare.etag()))
	assertStatus(t, patched, 200)
	assertStatus(t, h.json("PATCH", "/api/v1/tasks/"+id, `{"recur_anchor":null}`, h.withIfMatch(patched.etag())), 422)
}
