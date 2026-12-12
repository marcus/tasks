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
	if set.dig("meta", "changed") != true || retry.dig("meta", "changed") != false {
		t.Fatalf("wrong chain receipts: %s / %s", set.Body, retry.Body)
	}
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

func TestOneTimeChainAPI(t *testing.T) {
	h := newHarness(t)
	const path = "/api/v1/chains/aaaa0006"
	const last = "/api/v1/chains/aaaa0002"
	const steps = `[{"id":"aaaa0006"},{"id":"aaaa0007","delay_days":1},{"id":"aaaa0002"}]`
	header := func() map[string]string {
		return h.withIfMatch(fmt.Sprintf("%q", h.get("/api/v1/meta").dig("meta", "store_revision")))
	}
	for _, body := range []string{`{"repeat":null,"steps":` + steps + `}`, `{"repeat":"no","steps":` + steps + `}`, `{"repeat":false,"steps":[{"id":"aaaa0006"},{"id":"aaaa0007","delay_days":1}]}`} {
		assertError(t, h.json("PUT", path, body, header()), 422, "validation_failed")
	}
	setup := `{"repeat":false,"steps":` + steps + `}`
	assertStatus(t, h.json("PUT", path, setup, header()), 200)
	terminal := h.get("/api/v1/tasks/aaaa0002")
	if terminal.dig("data", "chain", "next_id") != "" || terminal.dig("data", "chain", "repeating") != false || terminal.dig("data", "available") != false {
		t.Fatalf("terminal: %s", terminal.Body)
	}
	assertStatus(t, h.json("DELETE", last, "", header()), 200)
	for _, id := range []string{"aaaa0006", "aaaa0007", "aaaa0002"} {
		if task := h.get("/api/v1/tasks/" + id); task.dig("data", "chain") != nil || task.dig("data", "deferred") != false {
			t.Fatalf("removal via terminal: %s", task.Body)
		}
	}
	assertStatus(t, h.json("PUT", path, setup, header()), 200)
	for _, id := range []string{"aaaa0006", "aaaa0007", "aaaa0002"} {
		answer := h.json("PATCH", "/api/v1/tasks/"+id, `{"state":"DONE"}`, h.withIfMatch(h.etagOf(id)))
		assertStatus(t, answer, 200)
		if answer.dig("data", "state") != "DONE" || answer.dig("data", "chain") != nil || answer.dig("data", "closed") != "2026-07-15" {
			t.Fatalf("finished: %s", answer.Body)
		}
	}
	first := h.get("/api/v1/tasks/aaaa0006")
	if first.dig("data", "state") != "DONE" || first.dig("data", "scheduled") != "2026-07-03" {
		t.Fatal("final step restarted the chain")
	}
}
