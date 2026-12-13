package api

import (
	"fmt"
	"strings"
	"testing"
)

const branchingFlow = `{"current_id":"a","steps":[
  {"id":"a","title":"A","next":[{"id":"b","delay_days":2},{"id":"c"}]},
  {"id":"b","title":"B","next":[{"id":"d","delay_days":1}]},
  {"id":"c","title":"C","next":[{"id":"d","delay_days":4}]},
  {"id":"d","title":"D","checklist":["Water plants","Feed cat"],"max_open":%d}
]}`

func (h *harness) configureFlow(id, graph string) answer {
	return h.json("PUT", "/api/v1/flows/"+id, graph, h.withIfMatch(h.etagOf(id)))
}

func (h *harness) finishFlow(id string) answer {
	h.t.Helper()
	closed := h.json("PATCH", "/api/v1/tasks/"+id, `{"state":"DONE"}`, h.withIfMatch(h.etagOf(id)))
	assertStatus(h.t, closed, 200)
	if closed.dig("data", "state") != "DONE" || closed.dig("data", "flow") != nil {
		h.t.Fatalf("did not close %s: %s", id, closed.Body)
	}
	return closed
}

func TestFlowBranchingLimitsAndUndo(t *testing.T) {
	for _, limit := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("limit=%d", limit), func(t *testing.T) {
			h := newHarness(t)
			original := h.etagOf(fixEval)
			setup := h.configureFlow(fixEval, fmt.Sprintf(branchingFlow, limit))
			assertStatus(t, setup, 200)
			if setup.etag() == original || setup.dig("data", "flow", "current_id") != "a" {
				t.Fatalf("bad setup: %s", setup.Body)
			}
			assertError(t, h.json("DELETE", "/api/v1/flows/"+fixEval, "", h.withIfMatch(original)), 412, "stale_revision")
			before := string(h.storeBytes())
			a := h.finishFlow(fixEval)
			spawned := stringsOf(a.dig("meta", "effects", "touched_ids"))
			if len(spawned) != 3 || spawned[0] != fixEval {
				t.Fatalf("wanted A, B and C: %s", a.Body)
			}
			b, c := spawned[1], spawned[2]
			after := string(h.storeBytes())
			assertError(t, h.json("PATCH", "/api/v1/tasks/"+fixEval, `{"state":"DONE"}`, h.withIfMatch(setup.etag())), 412, "stale_revision")
			if string(h.storeBytes()) != after {
				t.Fatal("retry changed the file")
			}
			for _, step := range []struct{ verb, want string }{{"undo", before}, {"redo", after}} {
				token := h.get("/api/v1/meta").dig("meta", "store_revision")
				response := h.json("POST", "/api/v1/history/"+step.verb, fmt.Sprintf(`{"store_revision":%q}`, token), nil)
				assertStatus(t, response, 200)
				if string(h.storeBytes()) != step.want {
					t.Fatalf("%s did not restore every task", step.verb)
				}
			}
			for _, step := range []struct{ id, key, date string }{{b, "b", "2026-07-17"}, {c, "c", "2026-07-15"}} {
				row := h.get("/api/v1/tasks/" + step.id)
				if row.dig("data", "scheduled") != step.date || row.dig("data", "section_id") != fixWork || row.dig("data", "flow", "current_id") != step.key || row.dig("data", "flow_origin", "flow_id") != fixEval {
					t.Fatalf("spawn: %s", row.Body)
				}
			}
			h.now = h.now.AddDate(0, 0, 3)
			one := stringsOf(h.finishFlow(b).dig("meta", "effects", "touched_ids"))[1]
			d := h.get("/api/v1/tasks/" + one)
			if d.dig("data", "flow") != nil || d.dig("data", "flow_origin", "step_id") != "d" || d.dig("data", "title") != "D" || d.dig("data", "scheduled") != "2026-07-19" {
				t.Fatalf("terminal: %s", d.Body)
			}
			// The template's checklist is the new task's own (ADR 0018).
			assertStrings(t, stringsOf(d.dig("data", "body")), []string{"Captured [2026-07-18]."}, "body")
			titles := []string{}
			for _, entry := range d.dig("data", "checklist").([]any) {
				item := entry.(map[string]any)
				if item["done"] != nil {
					t.Fatalf("a new copy's entry is open: %v", item)
				}
				titles = append(titles, item["title"].(string))
			}
			assertStrings(t, titles, []string{"Water plants", "Feed cat"}, "checklist")
			closed := h.finishFlow(c)
			if limit == 1 {
				assertStrings(t, stringsOf(closed.dig("meta", "effects", "skipped_steps")), []string{"d"}, "suppressed")
				if closed.dig("meta", "effects", "touched_ids") != nil {
					t.Fatal("created second D despite cap")
				}
				return
			}
			two := stringsOf(closed.dig("meta", "effects", "touched_ids"))[1]
			if one == two || h.get("/api/v1/tasks/"+two).dig("data", "scheduled") != "2026-07-22" {
				t.Fatal("converging edges must create separate D tasks")
			}
		})
	}
}

func TestFlowWeatherAndNoRecursiveExecution(t *testing.T) {
	h := newHarness(t)
	graph := `{"current_id":"x","steps":[{"id":"x","title":"Water","max_open":1,"next":[{"id":"x","delay_days":1,"weather":{"city":"2988507","condition":"dry"}},{"id":"x"}]}]}`
	assertStatus(t, h.configureFlow(fixGarden, graph), 200)
	from := h.finishFlow(fixGarden)
	assertStrings(t, stringsOf(from.dig("meta", "effects", "skipped_steps")), []string{"x"}, "same turn cap")
	ids := stringsOf(from.dig("meta", "effects", "touched_ids"))
	if len(ids) != 2 || ids[1] == ids[0] {
		t.Fatalf("self-loop must create exactly one new task: %v", ids)
	}
	path := "/api/v1/tasks/" + ids[1]
	held := h.get(path)
	if held.dig("data", "weather_hold", "city") != "2988507" || held.dig("data", "deferred") != true {
		t.Fatalf("weather: %s", held.Body)
	}
	assertError(t, h.json("PATCH", path, `{"state":"DONE"}`, h.withIfMatch(held.etag())), 422, "validation_failed")
	ready := h.json("POST", path+"/weather_ready", "", h.withIfMatch(held.etag()))
	assertStatus(t, ready, 200)
	if ready.dig("data", "weather_hold") != nil || ready.dig("data", "deferred") != false || ready.dig("data", "scheduled") != "2026-07-16" || ready.dig("data", "available") != false {
		t.Fatalf("lost scheduled gate: %s", ready.Body)
	}
	assertError(t, h.json("POST", path+"/weather_ready", "", h.withIfMatch(held.etag())), 412, "stale_revision")
	h.now = h.now.AddDate(0, 0, 1)
	if h.get(path).dig("data", "available") != true {
		t.Fatal("due and released task stayed held")
	}
	cleared := h.json("DELETE", "/api/v1/flows/"+ids[1], "", h.withIfMatch(ready.etag()))
	assertStatus(t, cleared, 200)
	if cleared.dig("data", "flow") != nil {
		t.Fatal("flow not removed")
	}
	if run := h.finishFlow(ids[1]); run.dig("meta", "effects") != nil {
		t.Fatal("removed graph fired")
	}
}

func TestFlowRefusesInvalidRulesAndUnsafeCascades(t *testing.T) {
	h := newHarness(t)
	base := `{"current_id":"a","steps":[{"id":"a","title":"A","next":[{"id":"a","delay_days":1,"weather":{"city":"1","condition":"rain"}}]}]}`
	for _, bad := range []string{
		strings.Replace(base, `"city":"1"`, `"city":"https://example.org"`, 1), strings.Replace(base, `"rain"`, `"fog"`, 1),
		strings.Replace(base, `"delay_days":1`, `"delay_days":-1`, 1), strings.Replace(base, `"delay_days":1`, `"delay_days":1.5`, 1),
		strings.Replace(base, `"title":"A"`, `"title":"A","max_open":-1`, 1),
		strings.Replace(base, `"title":"A"`, `"title":"A","checklist":["\n"]`, 1),
		strings.Replace(base, `"title":"A"`, `"title":"A","script":"run"`, 1),
		strings.Replace(base, `"current_id":"a"`, `"current_id":"other"`, 1),
		strings.Replace(base, `"next":[{"id":"a"`, `"next":[{"id":"missing"`, 1),
	} {
		before := string(h.storeBytes())
		assertError(t, h.configureFlow(fixTravel, bad), 422, "validation_failed")
		if string(h.storeBytes()) != before {
			t.Fatal("invalid graph changed the file")
		}
	}
	for _, id := range []string{fixPR, fixFlight, fixOld} {
		assertError(t, h.configureFlow(id, base), 422, "validation_failed")
	}
	assertStatus(t, h.configureFlow(fixGrand, base), 200)
	before := string(h.storeBytes())
	assertError(t, h.json("PATCH", "/api/v1/tasks/"+fixPR, `{"state":"DONE"}`, h.withIfMatch(h.etagOf(fixPR))), 422, "validation_failed")
	assertError(t, h.json("DELETE", "/api/v1/tasks/"+fixPR+"?cascade=true", "", h.withIfMatch(h.etagOf(fixPR))), 422, "validation_failed")
	assertError(t, h.json("POST", "/api/v1/projects/"+fixWork+"/complete", "", nil), 409, "conflict")
	if string(h.storeBytes()) != before {
		t.Fatal("cascade changed the file")
	}
}

func TestFlowCapSerializesConcurrentBranches(t *testing.T) {
	h := newHarness(t)
	assertStatus(t, h.configureFlow(fixEval, fmt.Sprintf(branchingFlow, 1)), 200)
	spawned := stringsOf(h.finishFlow(fixEval).dig("meta", "effects", "touched_ids"))
	result := make(chan answer, 2)
	for _, id := range spawned[1:] {
		header := h.withIfMatch(h.etagOf(id))
		go func() { result <- h.json("PATCH", "/api/v1/tasks/"+id, `{"state":"DONE"}`, header) }()
	}
	created, skipped := 0, 0
	for range 2 {
		answer := <-result
		assertStatus(t, answer, 200)
		if len(stringsOf(answer.dig("meta", "effects", "touched_ids"))) == 2 {
			created++
		}
		if len(stringsOf(answer.dig("meta", "effects", "skipped_steps"))) == 1 {
			skipped++
		}
	}
	if created != 1 || skipped != 1 {
		t.Fatalf("created %d, skipped %d", created, skipped)
	}
}

func TestFlowSlotReopensAndEditingOneBranchDoesNotRewriteAnother(t *testing.T) {
	h := newHarness(t)
	assertStatus(t, h.configureFlow(fixEval, fmt.Sprintf(branchingFlow, 1)), 200)
	ids := stringsOf(h.finishFlow(fixEval).dig("meta", "effects", "touched_ids"))
	b, c := ids[1], ids[2]
	modified := strings.NewReplacer(`"current_id":"a"`, `"current_id":"b"`, `"title":"D"`, `"title":"Modified"`).Replace(fmt.Sprintf(branchingFlow, 1))
	assertStatus(t, h.configureFlow(b, modified), 200)
	one := stringsOf(h.finishFlow(b).dig("meta", "effects", "touched_ids"))[1]
	if row := h.get("/api/v1/tasks/" + one); row.dig("data", "title") != "Modified" {
		t.Fatal("branch edit was lost")
	}
	h.finishFlow(one)
	two := stringsOf(h.finishFlow(c).dig("meta", "effects", "touched_ids"))[1]
	if row := h.get("/api/v1/tasks/" + two); row.dig("data", "title") != "D" || two == one {
		t.Fatal("follow-up was changed or reused")
	}
}
