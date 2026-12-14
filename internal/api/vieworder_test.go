package api

import (
	"strings"
	"testing"
)

// ADR 0019: a view's own task order, kept as each task's rank in the view.
const viewOrderFixture = `{"type":"meta","version":2}
{"type":"section","id":"0e000001","title":"Inbox"}
{"type":"task","id":"0e000002","parent":"0e000001","state":"TODO","title":"Alpha"}
{"type":"task","id":"0e000003","parent":"0e000001","state":"NEXT","title":"Bravo"}
{"type":"task","id":"0e000004","parent":"0e000001","state":"TODO","title":"Charlie"}
{"type":"task","id":"0e000005","parent":"0e000001","state":"DONE","title":"Delta","closed":"2026-07-01"}
`

const viewOrderArchive = `{"type":"meta","version":2}
{"type":"task","id":"0e000009","state":"DONE","title":"Old","closed":"2026-01-01","archived":"2026-02-01","archived_parent":"0e000001"}
`

func (h *harness) ranksOf(id string) map[string]any {
	h.t.Helper()
	task := h.get("/api/v1/tasks/" + id)
	assertStatus(h.t, task, 200)
	ranks, _ := task.dig("data", "ranks").(map[string]any)
	return ranks
}

// viewOrder is the order the ranks give the listed tasks in a view.
func (h *harness) viewOrder(view string, ids ...string) []string {
	h.t.Helper()
	type ranked struct{ id, rank string }
	rows := []ranked{}
	for _, id := range ids {
		rank, _ := h.ranksOf(id)[view].(string)
		if rank == "" {
			h.t.Fatalf("%s has no rank in %s", id, view)
		}
		rows = append(rows, ranked{id, rank})
	}
	for i := range rows {
		for j := i + 1; j < len(rows); j++ {
			if rows[j].rank < rows[i].rank {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	out := []string{}
	for _, row := range rows {
		out = append(out, row.id)
	}
	return out
}

func TestViewOrderRanksTasksAndMovesOneAtATime(t *testing.T) {
	h := newHarnessWith(t, viewOrderFixture, viewOrderArchive, "")
	if h.ranksOf("0e000002") != nil {
		t.Fatal("a task with no ranks must not carry the member")
	}
	first := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000004","0e000002","0e000003"]}`, nil)
	assertStatus(t, first, 200)
	if first.dig("meta", "changed") != true || first.dig("data", "view") != "today" {
		t.Fatalf("first order: %s", first.Body)
	}
	// Touched ids come in file order, in data and in the effects.
	assertStrings(t, stringsOf(first.dig("data", "task_ids")), []string{"0e000002", "0e000003", "0e000004"}, "ranked")
	assertStrings(t, stringsOf(first.dig("meta", "effects", "touched_ids")), []string{"0e000002", "0e000003", "0e000004"}, "effects")
	if first.dig("meta", "store_revision") != h.storeRevision() {
		t.Fatal("the response must carry the new store revision")
	}
	assertStrings(t, h.viewOrder("today", "0e000002", "0e000003", "0e000004"), []string{"0e000004", "0e000002", "0e000003"}, "today")
	// The stored field sits between checklist and body, sorted by view.
	if !strings.Contains(string(h.storeBytes()), `"title":"Charlie","ranks":{"today":"`) {
		t.Fatalf("stored form: %s", h.storeBytes())
	}

	// Moving one task rewrites that task alone.
	moved := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000002","0e000003","0e000004"]}`, nil)
	assertStatus(t, moved, 200)
	assertStrings(t, stringsOf(moved.dig("data", "task_ids")), []string{"0e000004"}, "one move")
	assertStrings(t, h.viewOrder("today", "0e000002", "0e000003", "0e000004"), []string{"0e000002", "0e000003", "0e000004"}, "after move")

	// Another view is independent, and a closed task can hold a rank.
	other := h.json("POST", "/api/v1/views/smart:550e8400-e29b-41d4-a716-446655440000/order", `{"task_ids":["0e000005","0e000002"]}`, nil)
	assertStatus(t, other, 200)
	if len(h.ranksOf("0e000002")) != 2 {
		t.Fatalf("ranks: %v", h.ranksOf("0e000002"))
	}

	// Already in order: no write, no history entry.
	before := string(h.storeBytes())
	same := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000002","0e000004"]}`, nil)
	assertStatus(t, same, 200)
	if same.dig("meta", "changed") != false || string(h.storeBytes()) != before || len(stringsOf(same.dig("data", "task_ids"))) != 0 {
		t.Fatalf("a no-op order wrote: %s", same.Body)
	}

	// Undo restores the previous ranks.
	undo := h.json("POST", "/api/v1/history/undo", `{"store_revision":"`+h.storeRevision()+`"}`, nil)
	assertStatus(t, undo, 200)
	if len(h.ranksOf("0e000002")) != 1 {
		t.Fatalf("undo left %v", h.ranksOf("0e000002"))
	}
	undo = h.json("POST", "/api/v1/history/undo", `{"store_revision":"`+h.storeRevision()+`"}`, nil)
	assertStatus(t, undo, 200)
	assertStrings(t, h.viewOrder("today", "0e000002", "0e000003", "0e000004"), []string{"0e000004", "0e000002", "0e000003"}, "after undo")

	// Clearing removes the view from every task and nothing else.
	cleared := h.do(request{method: "DELETE", path: "/api/v1/views/today/order"})
	assertStatus(t, cleared, 200)
	assertStrings(t, stringsOf(cleared.dig("data", "task_ids")), []string{"0e000002", "0e000003", "0e000004"}, "cleared")
	if strings.Contains(string(h.storeBytes()), `"ranks"`) {
		t.Fatalf("clear left ranks: %s", h.storeBytes())
	}
	again := h.do(request{method: "DELETE", path: "/api/v1/views/today/order"})
	assertStatus(t, again, 200)
	if again.dig("meta", "changed") != false {
		t.Fatal("clearing nothing reported a change")
	}
}

func TestViewOrderRefusals(t *testing.T) {
	h := newHarnessWith(t, viewOrderFixture, viewOrderArchive, "")
	before := string(h.storeBytes())
	for _, body := range []string{
		`{"task_ids":[]}`,
		`{"task_ids":"0e000002"}`,
		`{}`,
		`{"task_ids":["0e000002","0e000002"]}`,
		`{"task_ids":["nope"]}`,
		`{"task_ids":["0e0000ff"]}`, // unknown
		`{"task_ids":["0e000001"]}`, // a section
		`{"task_ids":["0e000009"]}`, // archived
		`{"task_ids":["0e000002"],"extra":1}`,
		`{"task_ids":["0e000002"],"store_revision":""}`,
	} {
		answered := h.json("POST", "/api/v1/views/today/order", body, nil)
		assertError(t, answered, 422, "validation_failed")
	}
	for _, view := range []string{"Today", "smart_list", "-x"} {
		answered := h.json("POST", "/api/v1/views/"+view+"/order", `{"task_ids":["0e000002"]}`, nil)
		assertError(t, answered, 422, "validation_failed")
		if answered.dig("error", "details", "fields", "view") == nil {
			t.Errorf("%s: %s", view, answered.Body)
		}
		assertError(t, h.do(request{method: "DELETE", path: "/api/v1/views/" + view + "/order"}), 422, "validation_failed")
	}
	unknown := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000002","0e0000ff"]}`, nil)
	if reasons := stringsOf(unknown.dig("error", "details", "fields", "task_ids")); len(reasons) != 1 || !strings.Contains(reasons[0], "0e0000ff") {
		t.Errorf("unknown id refusal: %s", unknown.Body)
	}
	tooMany := make([]string, 5001)
	for index := range tooMany {
		tooMany[index] = `"0e000002"`
	}
	assertStatus(t, h.json("POST", "/api/v1/views/today/order", `{"task_ids":[`+strings.Join(tooMany, ",")+`]}`, nil), 422)
	// A stale pin is the placement's 412, and writes nothing.
	stale := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000002"],"store_revision":"s1.0000"}`, nil)
	assertError(t, stale, 412, "stale_revision")
	if !strings.Contains(stale.message(), "Review the order") {
		t.Errorf("stale message: %s", stale.message())
	}
	assertError(t, h.do(request{method: "DELETE", path: "/api/v1/views/today/order?store_revision=s1.0000"}), 412, "stale_revision")
	assertError(t, h.do(request{method: "DELETE", path: "/api/v1/views/today/order?store_revision="}), 422, "validation_failed")
	assertStatus(t, h.do(request{method: "DELETE", path: "/api/v1/views/today/order", body: `{"x":1}`}), 400)
	if string(h.storeBytes()) != before {
		t.Fatal("a refused order changed the file")
	}
	// A current pin is accepted.
	pinned := h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000003","0e000002"],"store_revision":"`+h.storeRevision()+`"}`, nil)
	assertStatus(t, pinned, 200)
	// Ranks are not a task field a PATCH or create may set.
	assertStatus(t, h.json("PATCH", "/api/v1/tasks/0e000002", `{"ranks":{"today":"V"}}`, h.withIfMatch(h.etagOf("0e000002"))), 422)
	assertStatus(t, h.json("POST", "/api/v1/tasks", `{"title":"New","ranks":{"today":"V"}}`, nil), 422)
	// The computed views still answer on their own route.
	assertStatus(t, h.get("/api/v1/views/next"), 200)
	assertStatus(t, h.do(request{method: "PUT", path: "/api/v1/views/today/order", body: `{"task_ids":["0e000002"]}`}), 404)
}

// A reorder is a change of place: a field edit or a drag carrying the task's
// revision from before it stays good.
func TestViewOrderChangesOnlyTheLocationRevision(t *testing.T) {
	h := newHarnessWith(t, viewOrderFixture, "", "")
	before := strings.Trim(h.etagOf("0e000002"), `"`)
	assertStatus(t, h.json("POST", "/api/v1/views/today/order", `{"task_ids":["0e000003","0e000002"]}`, nil), 200)
	after := strings.Trim(h.etagOf("0e000002"), `"`)
	was, now := strings.Split(before, "."), strings.Split(after, ".")
	if len(was) != 4 || len(now) != 4 || was[1] != now[1] || was[3] != now[3] || was[2] == now[2] {
		t.Fatalf("revision %s -> %s", before, after)
	}
	// An edit carrying the pre-order revision still applies.
	assertStatus(t, h.json("PATCH", "/api/v1/tasks/0e000002", `{"priority":"A"}`, h.withIfMatch(`"`+before+`"`)), 200)
	if h.ranksOf("0e000002")["today"] == nil {
		t.Fatal("an edit dropped the task's rank")
	}
}

func TestViewOrderRoutesLogTheirTemplate(t *testing.T) {
	if got := routeName("/api/v1/views/today/order"); got != "/api/v1/views/{view}/order" {
		t.Errorf("routeName = %q", got)
	}
	if got := routeName("/api/v1/views/next"); got != "/api/v1/views/{name}" {
		t.Errorf("routeName = %q", got)
	}
}
