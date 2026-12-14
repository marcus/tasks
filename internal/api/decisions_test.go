package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The batch route's fixture: three flat proposals, a proposal tree (a parent
// with a proposed child and an accepted open child), and one task that was
// never proposed.
const (
	batchPassport = "ccee0002"
	batchDentist  = "ccee0003"
	batchInk      = "ccee0004"
	batchOffsite  = "ccee0005"
	batchVenue    = "ccee0006"
	batchDates    = "ccee0007"
	batchAccepted = "ccee0008"
)

const batchFixtureOrg = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Book the dentist","body":"Seen in the reminder mail."}
{"type":"task","id":"ccee0004","parent":"ccee0001","state":"PROPOSED","title":"Order printer ink"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0006","parent":"ccee0005","state":"PROPOSED","title":"Pick a venue"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates"}
{"type":"task","id":"ccee0008","parent":"ccee0001","state":"TODO","title":"Accepted work"}
`

const batchRoute = "/api/v1/proposals/decisions"

func newBatchHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, batchFixtureOrg, "", "")
}

// revisionOf is the bare revision a client copies out of a task resource into
// a batch item. It is the task's ETag without the quotes.
func (h *harness) revisionOf(id string) string {
	h.t.Helper()
	answered := h.get("/api/v1/tasks/" + id)
	assertStatus(h.t, answered, 200)
	revision, _ := answered.data()["revision"].(string)
	if `"`+revision+`"` != answered.etag() {
		h.t.Fatalf("revision %q is not the ETag %q", revision, answered.etag())
	}
	return revision
}

// batchBody builds a decisions body over the CURRENT revision of each id.
func (h *harness) batchBody(action string, members map[string]any, ids ...string) string {
	h.t.Helper()
	items := []map[string]string{}
	for _, id := range ids {
		items = append(items, map[string]string{"id": id, "revision": h.revisionOf(id)})
	}
	body := map[string]any{"action": action, "items": items}
	for name, value := range members {
		body[name] = value
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(encoded)
}

func (h *harness) decide(body string) answer {
	h.t.Helper()
	return h.json("POST", batchRoute, body, nil)
}

// batchTasks is `data.tasks` as rows.
func batchTasks(a answer) []map[string]any {
	list, _ := a.dig("data", "tasks").([]any)
	rows := []map[string]any{}
	for _, element := range list {
		if row, ok := element.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

func batchStates(a answer) string {
	parts := []string{}
	for _, row := range batchTasks(a) {
		parts = append(parts, fmt.Sprintf("%v=%v", row["id"], row["state"]))
	}
	return strings.Join(parts, ",")
}

// refusedItems is `error.details.items` as rows.
func refusedItems(a answer) []map[string]any {
	list, _ := a.dig("error", "details", "items").([]any)
	rows := []map[string]any{}
	for _, element := range list {
		if row, ok := element.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

func refusedIDs(a answer) string {
	return strings.Join(stringsOf(a.dig("error", "details", "ids")), ",")
}

func (h *harness) stateOf(id string) string {
	h.t.Helper()
	answered := h.get("/api/v1/tasks/" + id)
	assertStatus(h.t, answered, 200)
	state, _ := answered.data()["state"].(string)
	return state
}

// The acceptance test: a batch of N approvals is ONE history entry, one store
// revision, and one undo restores all N to PROPOSED.
func TestBatchApproveIsOneWriteOneRevisionAndOneUndo(t *testing.T) {
	h := newBatchHarness(t)
	original := string(h.storeBytes())
	before := h.storeRevision()

	approved := h.decide(h.batchBody("approve", nil, batchInk, batchPassport, batchDentist))
	assertStatus(t, approved, 200)
	// The tasks come back in the order the request listed them, each as the
	// single route would have returned it.
	if got := batchStates(approved); got != batchInk+"=INBOX,"+batchPassport+"=INBOX,"+batchDentist+"=INBOX" {
		t.Fatalf("tasks = %s", got)
	}
	for _, row := range batchTasks(approved) {
		id, _ := row["id"].(string)
		if row["revision"] != h.revisionOf(id) {
			t.Errorf("%s revision %v is not the revision the store now holds", id, row["revision"])
		}
	}

	// One store revision: the response names it, it is the store's current one,
	// and it is what the ETag carries.
	revision, _ := approved.dig("meta", "store_revision").(string)
	if revision == "" || revision == before || revision != h.storeRevision() {
		t.Fatalf("store_revision %q (before %q, store %q)", revision, before, h.storeRevision())
	}
	if approved.etag() != `"`+revision+`"` {
		t.Errorf("etag %q, want the store revision", approved.etag())
	}
	if approved.dig("meta", "changed") != true {
		t.Errorf("meta.changed = %v", approved.dig("meta", "changed"))
	}
	if approved.dig("meta", "effects") != nil {
		t.Errorf("a plain approval reported effects: %s", approved.Body)
	}

	// One history entry.
	peek := h.get("/api/v1/history")
	if peek.dig("data", "undo") != "approve 3 proposals" {
		t.Fatalf("undo label = %v", peek.dig("data", "undo"))
	}
	undone := h.historyStep("undo", revision)
	assertStatus(t, undone, 200)
	if undone.dig("data", "label") != "approve 3 proposals" {
		t.Errorf("undo applied %v", undone.dig("data", "label"))
	}
	if string(h.storeBytes()) != original {
		t.Fatalf("one undo did not restore every proposal:\n%s", h.storeBytes())
	}
	if after := h.get("/api/v1/history"); after.dig("data", "undo") != nil {
		t.Errorf("the batch left more than one entry: %s", after.Body)
	}

	// One redo reapplies every decision.
	redone := h.historyStep("redo", h.storeRevision())
	assertStatus(t, redone, 200)
	for _, id := range []string{batchInk, batchPassport, batchDentist} {
		if got := h.stateOf(id); got != "INBOX" {
			t.Errorf("after redo %s = %s", id, got)
		}
	}
}

// One listener hears one change for the whole batch.
func TestBatchDecisionAnnouncesOneStoreChange(t *testing.T) {
	h := newBatchHarness(t)
	_, live := eventServer(t, h, 0)
	opened, _ := openStream(t, live, nil)
	if got := frameRevision(t, opened.nextEvent(t)); got != h.storeRevision() {
		t.Fatalf("first frame %q, store %q", got, h.storeRevision())
	}

	approved := h.decide(h.batchBody("approve", nil, batchPassport, batchDentist, batchInk))
	assertStatus(t, approved, 200)
	revision, _ := approved.dig("meta", "store_revision").(string)
	if got := frameRevision(t, opened.nextEvent(t)); got != revision {
		t.Fatalf("change frame %q, want the batch's revision %q", got, revision)
	}
	// The very next frame belongs to the next write: the batch left no second
	// revision behind for the stream to announce.
	h.patchPriority(batchAccepted, "A")
	if got := frameRevision(t, opened.nextEvent(t)); got != h.storeRevision() {
		t.Fatalf("next frame %q, want the following write's %q", got, h.storeRevision())
	}
}

// A stale revision on any item refuses the batch and changes nothing.
func TestBatchRefusesEverythingWhenOneRevisionIsStale(t *testing.T) {
	h := newBatchHarness(t)
	body := h.batchBody("approve", nil, batchPassport, batchDentist, batchInk)

	// Another surface retitles one proposal after this client read all three.
	retitled := h.json("PATCH", "/api/v1/tasks/"+batchDentist, `{"title":"Book the hygienist"}`,
		h.withIfMatch(h.etagOf(batchDentist)))
	assertStatus(t, retitled, 200)
	before := string(h.storeBytes())
	revisionBefore := h.storeRevision()
	historyBefore := h.get("/api/v1/history").Body

	refused := h.decide(body)
	assertError(t, refused, 412, "stale_revision")
	if !strings.Contains(refused.message(), "Nothing was written") {
		t.Errorf("message = %q", refused.message())
	}
	if got := refusedIDs(refused); got != batchDentist {
		t.Errorf("details.ids = %s, want only the stale proposal", got)
	}
	items := refusedItems(refused)
	if len(items) != 1 || items[0]["id"] != batchDentist || items[0]["code"] != "stale_revision" {
		t.Fatalf("details.items = %v", items)
	}
	// The stale item carries the task as it stands now, which is what the
	// single route's 412 attaches as `details.current`.
	current, _ := items[0]["current"].(map[string]any)
	if current["title"] != "Book the hygienist" || current["revision"] != h.revisionOf(batchDentist) {
		t.Errorf("current = %v", current)
	}

	if string(h.storeBytes()) != before || h.storeRevision() != revisionBefore {
		t.Error("a refused batch wrote to the store")
	}
	if h.get("/api/v1/history").Body != historyBefore {
		t.Error("a refused batch moved the history")
	}
	for _, id := range []string{batchPassport, batchDentist, batchInk} {
		if got := h.stateOf(id); got != "PROPOSED" {
			t.Errorf("%s = %s after a refused batch", id, got)
		}
	}

	// The same batch over fresh revisions lands.
	assertStatus(t, h.decide(h.batchBody("approve", nil, batchPassport, batchDentist, batchInk)), 200)
}

// Every refused item is named, with the reason a single decision would have
// given, and the status is the most fundamental failure among them.
func TestBatchRefusalNamesEveryOffendingItem(t *testing.T) {
	h := newBatchHarness(t)
	before := string(h.storeBytes())
	passport, ink := h.revisionOf(batchPassport), h.revisionOf(batchInk)
	accepted := h.revisionOf(batchAccepted)
	item := func(id, revision string) string {
		return fmt.Sprintf(`{"id":%q,"revision":%q}`, id, revision)
	}

	// A task that was never proposed: 422, with the domain's own sentence.
	notProposed := h.decide(`{"action":"reject","items":[` + item(batchPassport, passport) + `,` +
		item(batchAccepted, accepted) + `]}`)
	assertError(t, notProposed, 422, "validation_failed")
	if got := refusedIDs(notProposed); got != batchAccepted {
		t.Errorf("details.ids = %s", got)
	}
	items := refusedItems(notProposed)
	if len(items) != 1 || items[0]["code"] != "validation_failed" ||
		items[0]["message"] != "task is TODO, not PROPOSED" {
		t.Errorf("details.items = %v", items)
	}
	if !strings.Contains(notProposed.message(), "cannot be rejected") {
		t.Errorf("message = %q", notProposed.message())
	}

	// A missing id outranks it: 404, and BOTH offending items are still named,
	// in the order the request listed them.
	missing := h.decide(`{"action":"approve","items":[` + item(batchAccepted, accepted) + `,` +
		item(batchInk, ink) + `,` + item("ffff0000", passport) + `]}`)
	assertError(t, missing, 404, "not_found")
	if got := refusedIDs(missing); got != batchAccepted+",ffff0000" {
		t.Errorf("details.ids = %s", got)
	}
	items = refusedItems(missing)
	if len(items) != 2 || items[0]["code"] != "validation_failed" || items[1]["code"] != "not_found" {
		t.Errorf("details.items = %v", items)
	}

	// A parent whose proposed child is left out is named in the same answer as
	// the other failures, so one response is enough to flag every row.
	offsite := h.revisionOf(batchOffsite)
	mixed := h.decide(`{"action":"approve","items":[` + item(batchOffsite, offsite) + `,` +
		item(batchAccepted, accepted) + `,` + item(batchInk, ink) + `]}`)
	assertError(t, mixed, 422, "validation_failed")
	if got := refusedIDs(mixed); got != batchOffsite+","+batchAccepted {
		t.Errorf("details.ids = %s", got)
	}
	items = refusedItems(mixed)
	if len(items) != 2 || items[0]["code"] != "conflict" ||
		strings.Join(stringsOf(items[0]["proposed_descendant_ids"]), ",") != batchVenue ||
		items[1]["code"] != "validation_failed" {
		t.Errorf("details.items = %v", items)
	}

	// The same task listed again is refused rather than collapsed, and named
	// once however often it appears.
	repeated := h.decide(`{"action":"approve","items":[` + item(batchInk, ink) + `,` +
		item(batchPassport, passport) + `,` + item(batchInk, ink) + `,` + item(batchInk, ink) + `]}`)
	assertError(t, repeated, 422, "validation_failed")
	if got := refusedIDs(repeated); got != batchInk {
		t.Errorf("details.ids = %s", got)
	}
	if items := refusedItems(repeated); len(items) != 1 || items[0]["message"] != "task is listed more than once" {
		t.Errorf("details.items = %v", items)
	}
	// It does not hide a missing id, which still decides the status.
	hidden := h.decide(`{"action":"approve","items":[` + item(batchInk, ink) + `,` + item(batchInk, ink) + `,` +
		item("ffff0000", passport) + `]}`)
	assertError(t, hidden, 404, "not_found")
	if got := refusedIDs(hidden); got != batchInk+",ffff0000" {
		t.Errorf("details.ids = %s", got)
	}

	if string(h.storeBytes()) != before {
		t.Error("a refused batch wrote to the store")
	}
}

// Leaves first is asked of the batch as a whole: a tree selected whole is one
// write, and a parent whose proposed child is left out refuses the batch.
func TestBatchDecidesAWholeTreeAndRefusesAnIncompleteOne(t *testing.T) {
	h := newBatchHarness(t)
	before := string(h.storeBytes())

	incomplete := h.decide(h.batchBody("approve", nil, batchPassport, batchOffsite))
	assertError(t, incomplete, 409, "conflict")
	if got := refusedIDs(incomplete); got != batchOffsite {
		t.Errorf("details.ids = %s", got)
	}
	items := refusedItems(incomplete)
	if len(items) != 1 || items[0]["message"] != "decide proposed descendants first" ||
		strings.Join(stringsOf(items[0]["proposed_descendant_ids"]), ",") != batchVenue {
		t.Errorf("details.items = %v", items)
	}
	if !strings.Contains(incomplete.message(), "undecided proposals beneath them") {
		t.Errorf("message = %q", incomplete.message())
	}
	if string(h.storeBytes()) != before {
		t.Error("a refused batch wrote to the store — the decidable proposal included")
	}

	// Parent listed first: the store still decides the tree leaves first.
	whole := h.decide(h.batchBody("reject", nil, batchOffsite, batchVenue))
	assertStatus(t, whole, 200)
	if got := batchStates(whole); got != batchOffsite+"=CANCELLED,"+batchVenue+"=CANCELLED" {
		t.Errorf("tasks = %s", got)
	}
	if h.get("/api/v1/history").dig("data", "undo") != "reject 2 proposals" {
		t.Errorf("history = %s", h.get("/api/v1/history").Body)
	}
}

// `complete: true` is the batch spelling of `approve?complete=true`: every
// proposal is accepted and completed in the one write, and the tasks the
// completion cascaded over are reported as effects.
func TestBatchApproveCompleteClosesEveryTask(t *testing.T) {
	h := newBatchHarness(t)
	original := string(h.storeBytes())

	done := h.decide(h.batchBody("approve", map[string]any{"complete": true},
		batchOffsite, batchVenue, batchPassport))
	assertStatus(t, done, 200)
	if got := batchStates(done); got != batchOffsite+"=DONE,"+batchVenue+"=DONE,"+batchPassport+"=DONE" {
		t.Fatalf("tasks = %s", got)
	}
	// The accepted child under the offsite was closed by the cascade. It is
	// not a decided proposal, so it is not in `tasks`; `meta.effects` names it.
	touched := stringsOf(done.dig("meta", "effects", "touched_ids"))
	if strings.Join(touched, ",") != batchOffsite+","+batchVenue+","+batchPassport+","+batchDates {
		t.Errorf("effects.touched_ids = %v", touched)
	}
	if got := h.stateOf(batchDates); got != "DONE" {
		t.Errorf("the accepted child = %s", got)
	}

	revision, _ := done.dig("meta", "store_revision").(string)
	undone := h.historyStep("undo", revision)
	assertStatus(t, undone, 200)
	if undone.dig("data", "label") != "approve + complete 3 proposals" {
		t.Errorf("undo applied %v", undone.dig("data", "label"))
	}
	if string(h.storeBytes()) != original {
		t.Error("one undo did not restore the proposals and the cascaded child")
	}
}

// Reject notes are recorded on every task, in either of the two spellings the
// single route takes.
func TestBatchRejectRecordsItsNotesOnEveryTask(t *testing.T) {
	h := newBatchHarness(t)
	rejected := h.decide(h.batchBody("reject",
		map[string]any{"notes": []string{"Not this quarter.", "Ask again in spring."}},
		batchDentist, batchInk))
	assertStatus(t, rejected, 200)
	for _, row := range batchTasks(rejected) {
		if row["state"] != "CANCELLED" || row["rejected"] != "2026-07-15" || row["closed"] != "2026-07-15" {
			t.Errorf("task = %v/%v/%v", row["state"], row["rejected"], row["closed"])
		}
		body := stringsOf(row["body"])
		if !containsString(body, "Not this quarter.") || !containsString(body, "Ask again in spring.") {
			t.Errorf("%v body = %v", row["id"], body)
		}
	}
	// The original note of the one that had a body is still first.
	if body := stringsOf(batchTasks(rejected)[0]["body"]); body[0] != "Seen in the reminder mail." {
		t.Errorf("body = %v", body)
	}

	single := h.decide(h.batchBody("reject", map[string]any{"notes": "Just the one."}, batchPassport))
	assertStatus(t, single, 200)
	if !containsString(stringsOf(batchTasks(single)[0]["body"]), "Just the one.") {
		t.Errorf("the single note was not appended: %s", single.Body)
	}
}

// PARITY with the single routes. A batch of one answers with the task the
// single route answers with, and leaves the same history label, so a client
// that always sends a batch and one that falls back to per-item writes on an
// older server show their user the same thing.
func TestBatchOfOneMatchesTheSingleRoutes(t *testing.T) {
	cases := []struct {
		name   string
		single func(*harness) answer
		batch  func(*harness) answer
		label  string
	}{
		{"approve",
			func(h *harness) answer {
				return h.json("POST", "/api/v1/tasks/"+batchDentist+"/approve", "", h.withIfMatch(h.etagOf(batchDentist)))
			},
			func(h *harness) answer { return h.decide(h.batchBody("approve", nil, batchDentist)) },
			"approve proposal: Book the dentist"},
		{"approve and complete",
			func(h *harness) answer {
				return h.json("POST", "/api/v1/tasks/"+batchDentist+"/approve?complete=true", "",
					h.withIfMatch(h.etagOf(batchDentist)))
			},
			func(h *harness) answer {
				return h.decide(h.batchBody("approve", map[string]any{"complete": true}, batchDentist))
			},
			"approve + complete proposal: Book the dentist"},
		{"reject",
			func(h *harness) answer {
				return h.json("POST", "/api/v1/tasks/"+batchDentist+"/reject", `{"notes":["No.","Not now."]}`,
					h.withIfMatch(h.etagOf(batchDentist)))
			},
			func(h *harness) answer {
				return h.decide(h.batchBody("reject", map[string]any{"notes": []string{"No.", "Not now."}}, batchDentist))
			},
			"reject proposal: Book the dentist"},
		// Empty notes are passed on as sent: the single route joins them into
		// a blank body line, and so must a batch of one.
		{"reject with empty notes",
			func(h *harness) answer {
				return h.json("POST", "/api/v1/tasks/"+batchDentist+"/reject", `{"notes":["",""]}`,
					h.withIfMatch(h.etagOf(batchDentist)))
			},
			func(h *harness) answer {
				return h.decide(h.batchBody("reject", map[string]any{"notes": []string{"", ""}}, batchDentist))
			},
			"reject proposal: Book the dentist"},
	}
	for _, test := range cases {
		alone, batched := newBatchHarness(t), newBatchHarness(t)
		one, many := test.single(alone), test.batch(batched)
		assertStatus(t, one, 200)
		assertStatus(t, many, 200)

		want, _ := json.Marshal(one.data())
		tasks := batchTasks(many)
		if len(tasks) != 1 {
			t.Fatalf("%s: tasks = %s", test.name, many.Body)
		}
		got, _ := json.Marshal(tasks[0])
		if string(got) != string(want) {
			t.Errorf("%s: the batch returned a different task\n single %s\n batch  %s", test.name, want, got)
		}
		if string(alone.storeBytes()) != string(batched.storeBytes()) {
			t.Errorf("%s: the two routes wrote different bytes", test.name)
		}
		if one.dig("meta", "store_revision") != many.dig("meta", "store_revision") {
			t.Errorf("%s: store revisions differ", test.name)
		}
		for _, h := range []*harness{alone, batched} {
			if label := h.get("/api/v1/history").dig("data", "undo"); label != test.label {
				t.Errorf("%s: history label = %v, want %q", test.name, label, test.label)
			}
		}
	}
}

// The body's shape is this adapter's to refuse, by field, before the store is
// asked anything.
func TestBatchDecisionValidatesItsBody(t *testing.T) {
	h := newBatchHarness(t)
	before := string(h.storeBytes())
	revision := h.revisionOf(batchPassport)
	item := fmt.Sprintf(`{"id":%q,"revision":%q}`, batchPassport, revision)

	tooMany := make([]string, 0, 201)
	for index := 0; index <= 200; index++ {
		tooMany = append(tooMany, fmt.Sprintf(`{"id":"%08x","revision":%q}`, index, revision))
	}
	cases := []struct {
		name  string
		body  string
		field string
		want  string
	}{
		{"no action", `{"items":[` + item + `]}`, "action", "is required"},
		{"an unknown action", `{"action":"maybe","items":[` + item + `]}`, "action", "must be approve or reject"},
		// Approve and complete is approve with `complete`, as on the single
		// route; it is not a third action name.
		{"the compound as an action", `{"action":"approve_complete","items":[` + item + `]}`, "action", "must be approve or reject"},
		{"the restore verb", `{"action":"unreject","items":[` + item + `]}`, "action", "must be approve or reject"},
		{"a non-text action", `{"action":1,"items":[` + item + `]}`, "action", "must be approve or reject"},
		{"complete that is not a boolean", `{"action":"approve","complete":"yes","items":[` + item + `]}`,
			"complete", "must be true or false"},
		{"a null complete", `{"action":"approve","complete":null,"items":[` + item + `]}`,
			"complete", "must be true or false"},
		{"complete on a reject", `{"action":"reject","complete":true,"items":[` + item + `]}`,
			"complete", "is only allowed when action is approve"},
		{"no items", `{"action":"approve"}`, "items", "is required"},
		{"items that are not a list", `{"action":"approve","items":{}}`, "items", "must be a list of proposals"},
		{"null items", `{"action":"approve","items":null}`, "items", "must be a list of proposals"},
		{"an empty batch", `{"action":"approve","items":[]}`, "items", "must list at least one proposal"},
		{"too many items", `{"action":"approve","items":[` + strings.Join(tooMany, ",") + `]}`,
			"items", "must list at most 200 proposals"},
		// A malformed item is named by its place in the list.
		{"an item that is not an object", `{"action":"approve","items":[` + item + `,"` + batchPassport + `"]}`,
			"items[1]", "must be an object with id and revision"},
		{"an item with a bad id", `{"action":"approve","items":[{"id":"Renew","revision":"` + revision + `"}]}`,
			"items[0].id", "must be a stable task id"},
		{"an item without an id", `{"action":"approve","items":[` + item + `,` + item + `,{"revision":"` + revision + `"}]}`,
			"items[2].id", "must be a stable task id"},
		{"an item without a revision", `{"action":"approve","items":[{"id":"` + batchPassport + `"}]}`,
			"items[0].revision", "must be the revision the task was read at"},
		{"an item with a blank revision", `{"action":"approve","items":[{"id":"` + batchPassport + `","revision":" "}]}`,
			"items[0].revision", "must be the revision the task was read at"},
		{"an item with a null revision", `{"action":"approve","items":[{"id":"` + batchPassport + `","revision":null}]}`,
			"items[0].revision", "must be the revision the task was read at"},
		// A value this store could not have produced is a mistake in the
		// request, not a stale read, and is named by the member the client sent.
		{"a revision that is not one", `{"action":"approve","items":[` + item + `,{"id":"` + batchDentist + `","revision":"v1.dead.beef.cafe"}]}`,
			"items[1].revision", "is not a well-formed task revision"},
		{"an unknown item member", `{"action":"approve","items":[{"id":"` + batchPassport + `","revision":"` + revision + `","etag":"x"}]}`,
			"items[0]", "unknown request field etag"},
		{"an unknown member", `{"action":"approve","items":[` + item + `],"reason":"x"}`,
			"unknown", "unknown request field reason"},
		{"notes on an approval", `{"action":"approve","items":[` + item + `],"notes":"why"}`,
			"notes", "are only allowed when action is reject"},
		{"notes that are not text", `{"action":"reject","items":[` + item + `],"notes":[1,2]}`,
			"notes", "must be text or an ordered list of text"},
		{"a null note on a reject", `{"action":"reject","items":[` + item + `],"notes":["why",null]}`,
			"notes", "must be text or an ordered list of text"},
		{"a null note on an approval", `{"action":"approve","items":[` + item + `],"notes":[null]}`,
			"notes", "must be text or an ordered list of text"},
	}
	for _, test := range cases {
		answered := h.decide(test.body)
		assertError(t, answered, 422, "validation_failed")
		reasons := stringsOf(answered.dig("error", "details", "fields", test.field))
		if len(reasons) != 1 || reasons[0] != test.want {
			t.Errorf("%s: details.fields.%s = %v, want %q (%s)", test.name, test.field, reasons, test.want, answered.Body)
		}
	}

	// The transport refusals every body-carrying route shares.
	assertError(t, h.do(request{method: "POST", path: batchRoute, contentType: "application/json"}),
		400, "malformed_request")
	assertError(t, h.decide("[]"), 400, "malformed_request")
	assertError(t, h.decide(`{"action":`), 400, "malformed_request")
	assertError(t, h.do(request{method: "POST", path: batchRoute, body: "approve", contentType: "text/plain"}),
		415, "unsupported_media_type")
	assertError(t, h.json("POST", batchRoute+"?complete=true", `{"action":"approve","items":[`+item+`]}`, nil),
		422, "validation_failed")
	assertError(t, h.json("POST", batchRoute, `{"action":"approve","items":[`+item+`]}`,
		map[string]string{"Origin": "http://evil.example"}), 403, "forbidden_origin")
	// Only POST is routed.
	assertError(t, h.get(batchRoute), 404, "not_found")

	// An If-Match would be a precondition this route cannot honour, so it is
	// refused rather than ignored.
	withHeader := h.json("POST", batchRoute, `{"action":"approve","items":[`+item+`]}`,
		h.withIfMatch(`"`+revision+`"`))
	assertError(t, withHeader, 422, "validation_failed")
	if !strings.Contains(withHeader.message(), "If-Match is not used on a batch") {
		t.Errorf("message = %q", withHeader.message())
	}

	// Every malformed item is named in the one answer.
	several := h.decide(`{"action":"approve","items":[{"id":"Renew","revision":"` + revision + `"},` + item +
		`,{"id":"` + batchDentist + `"},{"id":"nope","revision":"x","etag":1}]}`)
	assertError(t, several, 422, "validation_failed")
	fields, _ := several.dig("error", "details", "fields").(map[string]any)
	for _, name := range []string{"items[0].id", "items[2].revision", "items[3]", "items[3].id", "items[3].revision"} {
		if _, named := fields[name]; !named {
			t.Errorf("details.fields has no %s: %s", name, several.Body)
		}
	}
	if len(fields) != 5 {
		t.Errorf("details.fields = %v, want only the malformed items", fields)
	}

	if string(h.storeBytes()) != before {
		t.Fatal("a refused request wrote to the store")
	}
	// No notes is spelled four ways, and none of them is a reason to refuse an
	// approval: absent, null, an empty list and an empty string.
	assertStatus(t, h.decide(`{"action":"approve","items":[`+item+`],"notes":[],"complete":false}`), 200)
	assertStatus(t, h.decide(h.batchBody("approve", map[string]any{"notes": nil}, batchDentist)), 200)
	assertStatus(t, h.decide(h.batchBody("approve", map[string]any{"notes": ""}, batchInk)), 200)
	// On a reject they record nothing.
	bare := h.decide(h.batchBody("reject", map[string]any{"notes": []string{""}}, batchVenue))
	assertStatus(t, bare, 200)
	if body := batchTasks(bare)[0]["body"]; fmt.Sprint(body) != "[]" {
		t.Errorf("an empty note was recorded: %v", body)
	}
}

// The route gates on the store's health like every other write.
func TestBatchDecisionRefusesAnInvalidStore(t *testing.T) {
	h := newBatchHarness(t)
	body := h.batchBody("approve", nil, batchPassport)
	h.writeStore("{not-json\n")
	assertError(t, h.decide(body), 503, "store_invalid")
}

// The route is logged under its own name, never as an unmatched path.
func TestBatchDecisionIsLoggedByRoute(t *testing.T) {
	h := newBatchHarness(t)
	assertStatus(t, h.decide(h.batchBody("approve", nil, batchPassport)), 200)
	if !strings.Contains(h.logs.String(), `"route":"`+batchRoute+`","status":200`) {
		t.Errorf("log = %s", h.logs.String())
	}
}

// The contract test: what the route really answers validates against the
// schema docs/api/openapi.yaml publishes for that status, success and every
// refusal alike. Hand-written examples are checked elsewhere; these are live.
func TestBatchDecisionResponsesMatchTheirSchemas(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(openAPIResource, loadOpenAPI(t)); err != nil {
		t.Fatalf("add openapi resource: %v", err)
	}
	check := func(name string, answered answer, status int) {
		t.Helper()
		if answered.Status != status {
			t.Errorf("%s = %d, want %d: %s", name, answered.Status, status, answered.Body)
			return
		}
		pointer := fmt.Sprintf("/paths/%s/post/responses/%d/content/application~1json/schema",
			pointerToken("/proposals/decisions"), status)
		schema, err := compiler.Compile(openAPIResource + "#" + pointer)
		if err != nil {
			t.Fatalf("compile %s: %v", pointer, err)
		}
		value, err := jsonschema.UnmarshalJSON(strings.NewReader(answered.Body))
		if err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if err := schema.Validate(value); err != nil {
			t.Errorf("%s does not match its schema:\n%v", name, err)
		}
	}

	h := newBatchHarness(t)
	stale := h.batchBody("approve", nil, batchPassport, batchDentist)
	assertStatus(t, h.json("PATCH", "/api/v1/tasks/"+batchDentist, `{"title":"Book the dentist on Thursday"}`,
		h.withIfMatch(h.etagOf(batchDentist))), 200)
	check("a stale item", h.decide(stale), 412)

	missing := strings.Replace(h.batchBody("reject", nil, batchPassport), batchPassport, "ffffffff", 1)
	check("a missing item", h.decide(missing), 404)
	check("a parent without its proposed child", h.decide(h.batchBody("approve", nil, batchOffsite)), 409)
	check("a task that is not a proposal", h.decide(h.batchBody("approve", nil, batchPassport, batchAccepted)), 422)
	check("an unknown action", h.decide(h.batchBody("approve_complete", nil, batchPassport)), 422)
	cascade := newHarnessWith(t, batchCascadeOrg, "", "")
	check("a completion refused at commit",
		cascade.decide(cascade.batchBody("approve", map[string]any{"complete": true}, batchPassport, "ccee0005")), 422)

	check("an approval", h.decide(h.batchBody("approve", nil, batchPassport, batchDentist)), 200)
	check("a rejection with notes", h.decide(h.batchBody("reject", map[string]any{"notes": "Not this quarter."}, batchInk)), 200)
	// A completion that cascades carries meta.effects.
	cascaded := h.decide(h.batchBody("approve", map[string]any{"complete": true}, batchOffsite, batchVenue))
	check("an approval that completes a tree", cascaded, 200)
	if cascaded.dig("meta", "effects", "touched_ids") == nil {
		t.Errorf("the cascade is not reported: %s", cascaded.Body)
	}
}

// The documented maximum is a batch the server really takes: two hundred
// proposals, each with the revision a client read, fit one request body beside
// a note and are one write and one undo step.
func TestBatchOfTheMaximumSizeIsOneWrite(t *testing.T) {
	var org strings.Builder
	org.WriteString(`{"type":"meta","version":2}` + "\n" + `{"type":"section","id":"ccee0001","title":"Inbox"}` + "\n")
	for index := 1; index <= store.MaxProposalBatch; index++ {
		fmt.Fprintf(&org, `{"type":"task","id":"dd%06x","parent":"ccee0001","state":"PROPOSED","title":"Proposal %d"}`+"\n", index, index)
	}
	h := newHarnessWith(t, org.String(), "", "")
	before := string(h.storeBytes())

	listed := h.get("/api/v1/tasks?scope=proposed")
	assertStatus(t, listed, 200)
	items := []map[string]any{}
	for _, row := range listed.rows() {
		items = append(items, map[string]any{"id": row["id"], "revision": row["revision"]})
	}
	if len(items) != store.MaxProposalBatch {
		t.Fatalf("listed %d proposals, want %d", len(items), store.MaxProposalBatch)
	}
	body, err := json.Marshal(map[string]any{
		"action": "reject", "items": items, "notes": strings.Repeat("Not this quarter. ", 40),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) >= bodyLimit {
		t.Fatalf("a full batch is %d bytes, over the %d-byte body limit", len(body), bodyLimit)
	}

	answered := h.decide(string(body))
	assertStatus(t, answered, 200)
	if got := len(batchTasks(answered)); got != store.MaxProposalBatch {
		t.Errorf("returned %d tasks", got)
	}
	if label := h.get("/api/v1/history").dig("data", "undo"); label != "reject 200 proposals" {
		t.Errorf("history = %v", label)
	}
	undone := h.json("POST", "/api/v1/history/undo",
		fmt.Sprintf(`{"store_revision":%q}`, answered.dig("meta", "store_revision")), nil)
	assertStatus(t, undone, 200)
	if string(h.storeBytes()) != before {
		t.Error("one undo did not restore all two hundred proposals")
	}
}

// The cascade fixture: proposals whose completion would close a task that may
// not be closed that way. "Plan the offsite" holds an accepted task with
// follow-ups and "Tidy the shed" holds a chain step.
const batchCascadeOrg = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates","flow":{"current_id":"ask","steps":[{"id":"ask","title":"Ask about dates","next":[{"id":"confirm","delay_days":2}],"max_open":0,"checklist":[]},{"id":"confirm","title":"Confirm the dates","next":[],"max_open":0,"checklist":[]}]},"flow_origin":{"flow_id":"ccee0007","step_id":"ask"}}
{"type":"task","id":"ccee0009","parent":"ccee0001","state":"PROPOSED","title":"Tidy the shed"}
{"type":"task","id":"ccee000a","parent":"ccee0009","state":"TODO","title":"Sort the tools","chain":{"next_id":"ccee000b","delay_days":2,"active":true,"repeating":true}}
{"type":"task","id":"ccee000b","parent":"ccee0001","state":"TODO","title":"Oil the hinges","tags":["defer"],"chain":{"next_id":"ccee000a","delay_days":0,"active":false,"repeating":true}}
`

// A batch whose items all pass their own checks can still be refused when it
// is committed: completing a proposal cascades DONE over the accepted tasks
// under it, and one with follow-ups or a place in a chain may not be closed
// that way. That refusal names the item it belongs to like every other, in the
// same `details`, and says that nothing was written.
func TestBatchRefusedAtCommitNamesTheItemAtFault(t *testing.T) {
	const offsite, shed = "ccee0005", "ccee0009"
	h := newHarnessWith(t, batchCascadeOrg, "", "")
	before := string(h.storeBytes())
	complete := map[string]any{"complete": true}

	followUps := h.decide(h.batchBody("approve", complete, batchPassport, offsite))
	assertError(t, followUps, 422, "validation_failed")
	if got := followUps.message(); got != "One or more of these tasks cannot be approved. Nothing was written." {
		t.Errorf("message = %q", got)
	}
	if got := refusedIDs(followUps); got != offsite {
		t.Errorf("details.ids = %s, want the proposal whose completion closes the task with follow-ups", got)
	}
	items := refusedItems(followUps)
	if len(items) != 1 || items[0]["id"] != offsite || items[0]["code"] != "validation_failed" ||
		items[0]["message"] != "resolve follow-ups or weather holds before closing this task" {
		t.Errorf("details.items = %v", items)
	}

	// Both at fault are named in one answer, in request order.
	both := h.decide(h.batchBody("approve", complete, shed, batchPassport, offsite))
	assertError(t, both, 422, "validation_failed")
	if got := refusedIDs(both); got != shed+","+offsite {
		t.Errorf("details.ids = %s", got)
	}
	if items := refusedItems(both); len(items) != 2 ||
		items[0]["message"] != "chain steps must be open tasks. Remove the chain before closing a step." {
		t.Errorf("details.items = %v", items)
	}

	if string(h.storeBytes()) != before {
		t.Fatal("a batch refused at commit wrote to the store")
	}
	if label := h.get("/api/v1/history").dig("data", "undo"); label != nil {
		t.Errorf("a batch refused at commit left a history entry: %v", label)
	}
	// Without the completion nothing cascades and the same batch is one write.
	assertStatus(t, h.decide(h.batchBody("approve", nil, shed, batchPassport, offsite)), 200)
}

// A refusal of the decision that no one item accounts for keeps the shape of
// the others: the store's sentence, the statement that nothing was written,
// and both lists present and empty. No request reaches this through the real
// store today, so the mapping is held to directly.
func TestBatchRefusalThatNamesNoItemKeepsTheShape(t *testing.T) {
	h := newBatchHarness(t)
	batch := application.ProposalBatch{Action: application.ProposalReject}
	render := func(result store.MutationResult) (*httpError, map[string]any) {
		t.Helper()
		failure, ok := h.server.proposalBatchFailure(application.Outcome{MutationResult: result}, batch).(*httpError)
		if !ok {
			t.Fatalf("not an HTTP error for %+v", result)
		}
		w := jsonout.New()
		w.BeginObject()
		if failure.Details != nil {
			failure.Details(w)
		}
		w.EndObject()
		var details map[string]any
		if err := json.Unmarshal(w.Bytes(), &details); err != nil {
			t.Fatalf("details: %v in %s", err, w.Bytes())
		}
		return failure, details
	}

	failure, details := render(store.MutationResult{
		Status: store.MutationInvalid, Errors: []string{"a rule about the batch as a whole"},
	})
	if failure.Status != 422 || failure.Code != "validation_failed" ||
		failure.Message != "a rule about the batch as a whole. Nothing was written." {
		t.Errorf("failure = %d %s %q", failure.Status, failure.Code, failure.Message)
	}
	if ids, items := details["ids"].([]any), details["items"].([]any); ids == nil || items == nil ||
		len(ids) != 0 || len(items) != 0 || len(details) != 2 {
		t.Errorf("details = %v, want ids and items present and empty", details)
	}
	// A refusal with no sentence still says what was refused.
	if bare, _ := render(store.MutationResult{Status: store.MutationInvalid}); bare.Message !=
		"These proposals cannot be rejected together. Nothing was written." {
		t.Errorf("message = %q", bare.Message)
	}
	// What is not about the decision keeps the shared mapping.
	if unhealthy, _ := render(store.MutationResult{Status: store.MutationStoreInvalid}); unhealthy.Status != 503 ||
		unhealthy.Code != "store_invalid" {
		t.Errorf("store_invalid = %d %s", unhealthy.Status, unhealthy.Code)
	}
}

// A task that lives only in the archive is not a live proposal. Its id is a
// missing one as far as a decision is concerned.
func TestBatchRefusesAnArchivedID(t *testing.T) {
	archive := `{"type":"meta","version":2}
{"type":"task","id":"ccee00a1","state":"CANCELLED","title":"Rent a projector","closed":"2026-05-02","rejected":"2026-05-02","archived":"2026-05-31"}
`
	h := newHarnessWith(t, batchFixtureOrg, archive, "")
	before := string(h.storeBytes())
	archived := h.get("/api/v1/tasks/ccee00a1")
	assertStatus(t, archived, 200)
	if archived.data()["source"] != "archive" {
		t.Fatalf("the fixture task is not archived: %s", archived.Body)
	}
	revision, _ := archived.data()["revision"].(string)

	answered := h.decide(fmt.Sprintf(`{"action":"approve","items":[{"id":%q,"revision":%q},{"id":"ccee00a1","revision":%q}]}`,
		batchPassport, h.revisionOf(batchPassport), revision))
	assertError(t, answered, 404, "not_found")
	if got := refusedIDs(answered); got != "ccee00a1" {
		t.Errorf("details.ids = %s", got)
	}
	if items := refusedItems(answered); len(items) != 1 || items[0]["message"] != "no live task with that id" {
		t.Errorf("details.items = %v", items)
	}
	if string(h.storeBytes()) != before {
		t.Error("a refused batch wrote to the store")
	}
}

// The newer-value guard (ADR 0020) refuses a completion that would close a task
// repeating by a cookie a newer Tasks wrote. Over the batch route that refusal
// names the proposal whose completion reaches the task, in the same details as
// any commit-time refusal, and nothing is written.
func TestBatchRefusedByTheNewerValueGuardNamesTheItem(t *testing.T) {
	const holidays = "ccee0003"
	h := newHarnessWith(t, `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Plan the holidays"}
{"type":"task","id":"ccee0004","parent":"ccee0003","state":"INBOX","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`, "", "")
	before := string(h.storeBytes())

	refused := h.decide(h.batchBody("approve", map[string]any{"complete": true}, batchPassport, holidays))
	assertError(t, refused, 422, "validation_failed")
	if got := refusedIDs(refused); got != holidays {
		t.Errorf("details.ids = %s, want the proposal whose completion reaches the newer repeat", got)
	}
	items := refusedItems(refused)
	if len(items) != 1 || items[0]["id"] != holidays ||
		!strings.Contains(fmt.Sprint(items[0]["message"]), `on "Send the cards" was written by a newer Tasks`) {
		t.Errorf("details.items = %v", items)
	}
	if string(h.storeBytes()) != before {
		t.Fatal("a refused batch wrote to the store")
	}
	assertStatus(t, h.decide(h.batchBody("approve", nil, batchPassport, holidays)), 200)
}
