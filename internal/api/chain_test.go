package api

import (
	"fmt"
	"testing"
)

func TestChainHTTPJourney(t *testing.T) {
	h := newHarness(t)
	const path = "/api/v1/chains/aaaa0006"
	const setup = `{"steps":[{"id":"aaaa0006","delay_days":2},{"id":"aaaa0007"},{"id":"aaaa0002","delay_days":1}]}`
	revision := func() string { return fmt.Sprintf("%q", h.get("/api/v1/meta").dig("meta", "store_revision")) }
	original := revision()
	oldETag := h.etagOf("aaaa0006")
	set := h.json("PUT", path, setup, h.withIfMatch(original))
	assertStatus(t, set, 200)
	assertStrings(t, stringsOf(set.dig("data", "task_ids")), []string{"aaaa0006", "aaaa0007", "aaaa0002"}, "cycle")
	if set.etag() != revision() || set.etag() == original {
		t.Error("missing updated store token")
	}
	assertError(t, h.json("PUT", path, setup, h.withIfMatch(original)), 412, "stale_revision")
	retry := h.json("PUT", path, setup, h.withIfMatch(set.etag()))
	assertStatus(t, retry, 200)
	if retry.etag() != set.etag() {
		t.Error("an identical edit should be a no-op")
	}

	const first = "/api/v1/tasks/aaaa0006"
	const second = "/api/v1/tasks/aaaa0007"
	const done = `{"state":"DONE"}`
	assertError(t, h.json("PATCH", first, done, h.withIfMatch(oldETag)), 412, "stale_revision")
	assertError(t, h.json("PATCH", second, done, h.withIfMatch(h.etagOf("aaaa0007"))), 422, "validation_failed")
	current := h.etagOf("aaaa0006")
	advanced := h.json("PATCH", first, done, h.withIfMatch(current))
	assertStatus(t, advanced, 200)
	assertStrings(t, stringsOf(advanced.dig("meta", "effects", "touched_ids")), []string{"aaaa0006", "aaaa0007"}, "advanced steps")
	if advanced.dig("data", "chain", "active") != false || advanced.dig("data", "scheduled") != nil || advanced.dig("data", "available") != false {
		t.Fatalf("completed step not dormant: %s", advanced.Body)
	}
	assertError(t, h.json("PATCH", first, done, h.withIfMatch(current)), 412, "stale_revision")
	active := h.get(second)
	if active.dig("data", "chain", "active") != true || active.dig("data", "scheduled") != "2026-07-17" || active.dig("data", "available") != false {
		t.Fatalf("successor: %s", active.Body)
	}
	h.now = h.now.AddDate(0, 0, 5)
	active = h.get(second)
	if active.dig("data", "available") != true {
		t.Fatalf("future gate did not open: %s", active.Body)
	}
	assertStatus(t, h.json("PATCH", second, done, h.withIfMatch(active.etag())), 200)
	third := h.get("/api/v1/tasks/aaaa0002")
	if third.dig("data", "scheduled") != "2026-07-20" || third.dig("data", "available") != true {
		t.Fatalf("late completion: %s", third.Body)
	}
	assertError(t, h.json("DELETE", path, "", h.withIfMatch(set.etag())), 412, "stale_revision")
	assertStatus(t, h.json("DELETE", path, "", h.withIfMatch(revision())), 200)
	if removed := h.get(first); removed.dig("data", "chain") != nil || removed.dig("data", "deferred") != false {
		t.Fatalf("clear: %s", removed.Body)
	}
}

func TestChainRejectsInvalidStepsBeforeWriting(t *testing.T) {
	h := newHarness(t)
	before := string(h.storeBytes())
	header := h.withIfMatch(fmt.Sprintf("%q", h.get("/api/v1/meta").dig("meta", "store_revision")))
	for _, steps := range []string{
		`[]`, `[{"id":"aaaa0006"}]`, `[{"id":"aaaa0006"},{"id":"aaaa0006"}]`,
		`[{"id":"aaaa0006","delay_days":-1},{"id":"aaaa0007"}]`,
		`[{"id":"aaaa0006","delay_days":1.5},{"id":"aaaa0007"}]`,
		`[{"id":"aaaa0006","days":3},{"id":"aaaa0007"}]`,
		`[{"id":"aaaa0006"},{"id":"aaaa0004"}]`, `[{"id":"aaaa0006"},{"id":"aaaa0005"}]`,
		`[{"id":"aaaa0006"},{"id":"aaaa0008"}]`, `[{"id":"aaaa0006"},{"id":"aaaa000a"}]`,
	} {
		reply := h.json("PUT", "/api/v1/chains/aaaa0006", `{"steps":`+steps+`}`, header)
		assertError(t, reply, 422, "validation_failed")
		if string(h.storeBytes()) != before {
			t.Fatalf("%s changed the file", steps)
		}
	}
}
