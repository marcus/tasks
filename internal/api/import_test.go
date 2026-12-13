package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/importer"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func importSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "import", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// importBody is a request body with the source text and any other members.
func importBody(source string, members map[string]any) string {
	body := map[string]any{"source": source}
	for key, value := range members {
		body[key] = value
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func (h *harness) importPreview(source string, members map[string]any) answer {
	h.t.Helper()
	before, archive := string(h.storeBytes()), h.archiveBytes()
	answered := h.json("POST", importPreviewPath, importBody(source, members), nil)
	if before != string(h.storeBytes()) || archive != h.archiveBytes() {
		h.t.Fatal("an import preview wrote")
	}
	return answered
}

func TestImportAPIPreviewApplyStaleAndUndo(t *testing.T) {
	h := newHarness(t)
	source := importSource(t, "reminders.json")
	before, archive := string(h.storeBytes()), h.archiveBytes()

	preview := h.importPreview(source, nil)
	assertStatus(t, preview, 200)
	token, _ := preview.dig("data", "token").(string)
	if !strings.HasPrefix(token, "i3.") || preview.dig("data", "format") != "json" || preview.dig("data", "format_detected") != true ||
		preview.dig("data", "counts", "items") != float64(11) || preview.dig("data", "counts", "will_create") != float64(11) ||
		preview.dig("data", "destination", "tasks", "id") != fixInbox || preview.dig("data", "destination", "projects", "exists") != false ||
		preview.dig("meta", "store_revision") != h.storeRevision() || preview.etag() != `"`+h.storeRevision()+`"` {
		t.Fatalf("preview: %s", preview.Body[:600])
	}
	items := preview.dig("data", "items").([]any)
	stretch := items[4].(map[string]any)
	if stretch["title"] != "Stretch" || stretch["recurrence"].(map[string]any)["rule"] != "2w:mon,thu" ||
		len(stretch["recurrence"].(map[string]any)["next"].([]any)) != 3 || len(stretch["losses"].([]any)) != 1 {
		t.Fatalf("item: %v", stretch)
	}

	// A write elsewhere makes the proposal stale; nothing is imported.
	h.patchPriority(fixEval, "C")
	changed := string(h.storeBytes())
	assertError(t, h.json("POST", importApplyPath, importBody(source, map[string]any{"token": token}), nil), 412, "stale_revision")
	if changed != string(h.storeBytes()) {
		t.Fatal("a stale import wrote")
	}

	preview = h.importPreview(source, nil)
	token = preview.dig("data", "token").(string)
	applied := h.json("POST", importApplyPath, importBody(source, map[string]any{
		"token": token, "select": map[string]any{"completed": "exclude"},
	}), nil)
	assertStatus(t, applied, 200)
	if applied.dig("data", "counts", "created") != float64(10) || applied.dig("data", "counts", "created_projects") != float64(3) ||
		applied.dig("data", "counts", "skipped") != float64(1) || applied.dig("meta", "changed") != true ||
		applied.dig("meta", "store_revision") != h.storeRevision() || applied.etag() != `"`+h.storeRevision()+`"` {
		t.Fatalf("apply: %s", applied.Body)
	}
	ids := stringsOf(applied.dig("data", "created_ids"))
	if len(ids) != 10 {
		t.Fatalf("created ids: %v", ids)
	}
	headings := applied.dig("data", "created_headings").([]any)
	if len(headings) != 1 || headings[0].(map[string]any)["title"] != "Projects" {
		t.Fatalf("headings: %v", headings)
	}
	// The imported task is an ordinary resource every other route can read.
	for _, entry := range applied.dig("data", "created").([]any) {
		created := entry.(map[string]any)
		if created["ref"] != "2" {
			continue
		}
		task := h.get("/api/v1/tasks/" + created["id"].(string))
		assertStatus(t, task, 200)
		if task.dig("data", "title") != "Renew the library card" || task.dig("data", "priority") != "A" || task.dig("data", "deadline") != "2027-01-12" {
			t.Fatalf("imported task: %s", task.Body)
		}
	}

	// The same token is spent: the library moved when the import landed.
	assertError(t, h.json("POST", importApplyPath, importBody(source, map[string]any{"token": token}), nil), 412, "stale_revision")

	// One undo removes the whole import and restores both files exactly.
	undo := h.json("POST", "/api/v1/history/undo", `{"store_revision":`+jsonString(h.storeRevision())+`}`, nil)
	assertStatus(t, undo, 200)
	if !strings.Contains(undo.Body, "import: 7 tasks, 3 projects from interchange JSON") || changed != string(h.storeBytes()) || archive != h.archiveBytes() {
		t.Fatalf("undo: %s", undo.Body)
	}
	_ = before

	// Importing again after a real apply finds every task by its source id.
	preview = h.importPreview(source, nil)
	assertStatus(t, h.json("POST", importApplyPath, importBody(source, map[string]any{"token": preview.dig("data", "token")}), nil), 200)
	again := h.importPreview(source, nil)
	if again.dig("data", "counts", "duplicates") != float64(11) || again.dig("data", "counts", "will_create") != float64(0) {
		t.Fatalf("second preview: %v", again.dig("data", "counts"))
	}
	nothing := h.json("POST", importApplyPath, importBody(source, map[string]any{"token": again.dig("data", "token")}), nil)
	assertStatus(t, nothing, 200)
	if nothing.dig("meta", "changed") != false || nothing.dig("data", "counts", "created") != float64(0) {
		t.Fatalf("second apply: %s", nothing.Body)
	}
}

func TestImportAPIOptionsAndSelection(t *testing.T) {
	h := newHarness(t)
	source := "What;When;Who\nPaint the fence;03/04/2027;Sam\nOil the gate;;\n"
	members := map[string]any{
		"format": "csv", "into": fixHome, "date_order": "dmy",
		"columns": map[string]string{"title": "What", "due": "When"},
	}
	preview := h.importPreview(source, members)
	assertStatus(t, preview, 200)
	items := preview.dig("data", "items").([]any)
	first := items[0].(map[string]any)
	if first["deadline"].(map[string]any)["date"] != "2027-04-03" || first["state"] != "TODO" ||
		preview.dig("data", "destination", "default") != false || preview.dig("data", "destination", "tasks", "title") != "Home" {
		t.Fatalf("preview: %s", preview.Body)
	}
	columns := preview.dig("data", "columns").([]any)
	if len(columns) != 3 || columns[2].(map[string]any)["field"] != nil {
		t.Fatalf("columns: %v", columns)
	}
	members["token"] = preview.dig("data", "token")
	members["select"] = map[string]any{"refs": []string{"2"}, "duplicates": "keep"}
	applied := h.json("POST", importApplyPath, importBody(source, members), nil)
	assertStatus(t, applied, 200)
	created := applied.dig("data", "created").([]any)
	if len(created) != 1 || created[0].(map[string]any)["parent_id"] != fixHome || applied.dig("data", "skipped").([]any)[0].(map[string]any)["reason"] != "not_selected" {
		t.Fatalf("apply: %s", applied.Body)
	}
}

func TestImportAPIRefusals(t *testing.T) {
	h := newHarness(t)
	checklist := "- [ ] one\n"
	token := h.importPreview(checklist, nil).dig("data", "token").(string)
	before := string(h.storeBytes())
	body := func(members map[string]any) string { return importBody(checklist, members) }

	validation := []struct{ name, path, body string }{
		{"no source", importPreviewPath, `{}`},
		{"source of the wrong type", importPreviewPath, `{"source":7}`},
		{"unknown member", importPreviewPath, body(map[string]any{"colour": "red"})},
		{"token on a preview", importPreviewPath, body(map[string]any{"token": token})},
		{"format of the wrong type", importPreviewPath, body(map[string]any{"format": 1})},
		{"columns of the wrong type", importPreviewPath, body(map[string]any{"columns": []string{"a"}})},
		{"apply without a token", importApplyPath, body(nil)},
		{"apply with an empty token", importApplyPath, body(map[string]any{"token": " "})},
		{"select of the wrong type", importApplyPath, body(map[string]any{"token": token, "select": "all"})},
		{"select with an unknown member", importApplyPath, body(map[string]any{"token": token, "select": map[string]any{"all": true}})},
		{"refs of the wrong type", importApplyPath, body(map[string]any{"token": token, "select": map[string]any{"refs": "1"}})},
	}
	for _, test := range validation {
		t.Run(test.name, func(t *testing.T) {
			assertError(t, h.json("POST", test.path, test.body, nil), 422, "validation_failed")
		})
	}

	refusals := []struct {
		name    string
		source  string
		members map[string]any
		status  int
		code    string
		reason  string
	}{
		{"undetectable", "prose only", nil, 422, "import_refused", "unsupported_format"},
		{"unknown format", checklist, map[string]any{"format": "things"}, 422, "import_refused", "unsupported_format"},
		{"malformed", `{"format":"tasks-import/1","items":[{}]}`, nil, 422, "import_refused", "malformed_source"},
		{"bad options", checklist, map[string]any{"date_order": "ymd"}, 422, "import_refused", "invalid_options"},
		{"too many", strings.Repeat("- [ ] t\n", importer.MaxItems+1), nil, 422, "import_refused", "too_many_items"},
		{"too deep", "- a\n  - b\n    - c\n      - d\n        - e\n", nil, 409, "too_deep", "too_deep"},
		{"unknown destination", checklist, map[string]any{"into": "deadbeef"}, 404, "not_found", "unknown_destination"},
		{"destination that is a task", checklist, map[string]any{"into": fixEval}, 404, "not_found", "unknown_destination"},
		{"too large", strings.Repeat("- [ ] padding padding padding\n", importer.MaxSourceBytes/30+1), nil, 413, "payload_too_large", "too_large"},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			answered := h.importPreview(test.source, test.members)
			assertError(t, answered, test.status, test.code)
			if answered.dig("error", "details", "reason") != test.reason || answered.message() == "" {
				t.Fatalf("details: %s", answered.Body)
			}
		})
	}
	if deep := h.importPreview("- a\n  - b\n    - c\n      - d\n        - e\n", nil); deep.dig("error", "details", "line") != float64(5) || deep.dig("error", "details", "max_depth") != float64(4) {
		t.Fatalf("too deep details: %s", deep.Body)
	}

	// A bad selection is refused by the core with the proposal still valid.
	bad := h.json("POST", importApplyPath, body(map[string]any{"token": token, "select": map[string]any{"refs": []string{"99"}}}), nil)
	assertError(t, bad, 422, "import_refused")
	if bad.dig("error", "details", "reason") != "invalid_options" {
		t.Fatalf("selection refusal: %s", bad.Body)
	}

	// Transport refusals: media type, an oversized body, a query, the method.
	assertError(t, h.do(request{method: "POST", path: importPreviewPath, body: body(nil), contentType: "text/plain"}), 415, "unsupported_media_type")
	assertError(t, h.json("POST", importPreviewPath, `{"source":"`+strings.Repeat("x", importBodyLimit)+`"}`, nil), 413, "payload_too_large")
	assertError(t, h.json("POST", importPreviewPath+"?format=text", body(nil), nil), 422, "validation_failed")
	assertError(t, h.get(importPreviewPath), 404, "not_found")
	assertError(t, h.json("POST", importPreviewPath, `[]`, nil), 400, "malformed_request")
	if before != string(h.storeBytes()) {
		t.Fatal("a refused import wrote")
	}
	// The ordinary 64 KiB limit still guards every other route.
	assertError(t, h.json("POST", "/api/v1/tasks", `{"title":"`+strings.Repeat("x", bodyLimit)+`"}`, nil), 413, "payload_too_large")
	if !ImportPath(importPreviewPath) || !ImportPath(importApplyPath+"?x=1") || ImportPath("/api/v1/tasks") {
		t.Fatal("ImportPath misclassified a route")
	}
}

// The documented schemas are closed (`additionalProperties: false`), so this
// holds every member of a real proposal and a real result to the contract: a
// field added to the Go types without a schema entry fails here.
func TestImportResponsesMatchTheOpenAPISchemas(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(openAPIResource, loadOpenAPI(t)); err != nil {
		t.Fatal(err)
	}
	compile := func(name string) *jsonschema.Schema {
		schema, err := compiler.Compile(openAPIResource + "#/components/schemas/" + name)
		if err != nil {
			t.Fatalf("compile %s: %v", name, err)
		}
		return schema
	}
	proposal, result, envelope := compile("ImportProposal"), compile("ImportResult"), compile("ErrorEnvelope")
	for _, test := range []struct {
		file    string
		members map[string]any
	}{
		{"todoist-project.csv", nil}, {"reminders.json", nil}, {"untitled.json", nil}, {"todos.ics", nil}, {"generic.csv", nil},
		{"checklist.md", nil}, {"outline.taskpaper", nil}, {"plain.txt", map[string]any{"format": "text"}},
	} {
		t.Run(test.file, func(t *testing.T) {
			h := newHarness(t)
			source := importSource(t, test.file)
			preview := h.importPreview(source, test.members)
			assertStatus(t, preview, 200)
			if err := proposal.Validate(preview.Decoded["data"]); err != nil {
				t.Fatalf("proposal does not match its schema:\n%v", err)
			}
			members := map[string]any{"token": preview.dig("data", "token")}
			for key, value := range test.members {
				members[key] = value
			}
			applied := h.json("POST", importApplyPath, importBody(source, members), nil)
			assertStatus(t, applied, 200)
			if err := result.Validate(applied.Decoded["data"]); err != nil {
				t.Fatalf("result does not match its schema:\n%v", err)
			}
		})
	}
	h := newHarness(t)
	for _, source := range []string{"prose", "- a\n  - b\n    - c\n      - d\n        - e\n"} {
		if err := envelope.Validate(h.importPreview(source, nil).Decoded); err != nil {
			t.Errorf("refusal does not match the error envelope:\n%v", err)
		}
	}
}

// An import request may carry sixteen megabytes and is held whole while it is
// read and parsed. Only two are read at once. A third is refused before any
// of its body is read, with the API's retryable 503 and a reason a client
// can branch on, and a slot frees as soon as a request finishes. Every other
// route is untouched while the slots are full.
func TestImportAPIReadsAtMostTwoBodiesAtOnce(t *testing.T) {
	h := newHarness(t)
	source := "- [ ] Post the parcel\n"
	body := importBody(source, nil)

	// Two requests whose bodies have started and not finished hold a slot each.
	type held struct {
		body     *io.PipeWriter
		answered chan *httptest.ResponseRecorder
	}
	hold := func(path string) held {
		reader, writer := io.Pipe()
		request := httptest.NewRequest("POST", path, reader)
		request.Host = "127.0.0.1:4747"
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			h.server.ServeHTTP(recorder, request)
			answered <- recorder
		}()
		// The first bytes arriving means the handler is past the slot and
		// reading the body.
		if _, err := writer.Write([]byte(body[:8])); err != nil {
			t.Fatal(err)
		}
		return held{body: writer, answered: answered}
	}
	finish := func(request held) *httptest.ResponseRecorder {
		if _, err := request.body.Write([]byte(body[8:])); err != nil {
			t.Fatal(err)
		}
		request.body.Close()
		select {
		case recorder := <-request.answered:
			return recorder
		case <-time.After(10 * time.Second):
			t.Fatal("a held import never answered")
			return nil
		}
	}
	first, second := hold(importPreviewPath), hold(importApplyPath)

	for _, path := range []string{importPreviewPath, importApplyPath} {
		refused := h.json("POST", path, body, nil)
		assertError(t, refused, 503, "unavailable")
		if refused.dig("error", "details", "reason") != "import_limit" || refused.dig("error", "details", "limit") != float64(2) ||
			refused.Header.Get("retry-after") != "1" || !strings.Contains(refused.message(), "Too many imports") {
			t.Fatalf("refusal: %s %v", refused.Body, refused.Header)
		}
	}
	// A request that is not an import is not counted and not refused.
	assertStatus(t, h.get("/api/v1/meta"), 200)
	assertStatus(t, h.json("POST", "/api/v1/tasks", `{"title":"Written while imports are being read"}`, nil), 201)

	// Finishing one frees its slot at once.
	if recorder := finish(first); recorder.Code != 200 {
		t.Fatalf("the first held preview: %d %s", recorder.Code, recorder.Body.String())
	}
	assertStatus(t, h.importPreview(source, nil), 200)
	// The second was an apply with no token: it is answered for what it is,
	// and its slot is freed the same way.
	if recorder := finish(second); recorder.Code != 422 {
		t.Fatalf("the held apply: %d %s", recorder.Code, recorder.Body.String())
	}
	assertStatus(t, h.importPreview(source, nil), 200)
	assertStatus(t, h.importPreview(source, nil), 200)

	// A request refused for its own sake gives its slot back too.
	for round := 0; round < 5; round++ {
		assertError(t, h.json("POST", importPreviewPath, `{"source":7}`, nil), 422, "validation_failed")
	}
	assertStatus(t, h.importPreview(source, nil), 200)
}

// A preview takes the selection an apply takes and says what that selection
// would do with every item, so a subtask chosen without its parent is seen
// to bring the parent, or to land flat, before anything is written. The
// apply then reports the same placement. The token is the same for every
// selection.
func TestImportAPIStatesWhereAChosenSubtaskLands(t *testing.T) {
	h := newHarness(t)
	source := "- Plan the trip\n  - Pack the bags\n  - Feed the cat\n"
	whole := h.importPreview(source, nil)
	assertStatus(t, whole, 200)
	outcome := func(preview answer, index int) map[string]any {
		return preview.dig("data", "items").([]any)[index].(map[string]any)["outcome"].(map[string]any)
	}

	chosen := map[string]any{"select": map[string]any{"refs": []string{"2"}}}
	carry := h.importPreview(source, chosen)
	assertStatus(t, carry, 200)
	if carry.dig("data", "token") != whole.dig("data", "token") {
		t.Fatal("the token depends on the selection")
	}
	parent, child, other := outcome(carry, 0), outcome(carry, 1), outcome(carry, 2)
	if parent["action"] != "carry" || parent["reason"] != "not_selected" || parent["under"].(map[string]any)["id"] != fixInbox ||
		child["action"] != "create" || child["under"].(map[string]any)["ref"] != "1" || child["detached"] != false ||
		other["action"] != "skip" || other["reason"] != "not_selected" || other["under"] != nil {
		t.Fatalf("carry outcomes: %v %v %v", parent, child, other)
	}
	if carry.dig("data", "counts", "will_create") != float64(2) || carry.dig("data", "counts", "will_carry") != float64(1) ||
		carry.dig("data", "selection", "ancestors") != "carry" || len(carry.dig("data", "selection", "refs").([]any)) != 1 {
		t.Fatalf("carry counts: %v %v", carry.dig("data", "counts"), carry.dig("data", "selection"))
	}

	flat := h.importPreview(source, map[string]any{"select": map[string]any{"refs": []string{"2"}, "ancestors": "flat"}})
	assertStatus(t, flat, 200)
	if child := outcome(flat, 1); child["detached"] != true || child["under"].(map[string]any)["kind"] != "existing" ||
		child["under"].(map[string]any)["title"] != "Inbox" || outcome(flat, 0)["action"] != "skip" ||
		flat.dig("data", "counts", "will_detach") != float64(1) || flat.dig("data", "counts", "will_create") != float64(1) {
		t.Fatalf("flat outcomes: %s", flat.Body)
	}

	assertError(t, h.json("POST", importPreviewPath, importBody(source, map[string]any{"select": map[string]any{"ancestors": "some"}}), nil), 422, "import_refused")
	assertError(t, h.json("POST", importPreviewPath, importBody(source, map[string]any{"select": map[string]any{"refs": []string{"9"}}}), nil), 422, "import_refused")
	assertError(t, h.json("POST", importPreviewPath, importBody(source, map[string]any{"select": map[string]any{"depth": 1}}), nil), 422, "validation_failed")

	chosen["token"] = carry.dig("data", "token")
	applied := h.json("POST", importApplyPath, importBody(source, chosen), nil)
	assertStatus(t, applied, 200)
	created := applied.dig("data", "created").([]any)
	first, second := created[0].(map[string]any), created[1].(map[string]any)
	if len(created) != 2 || first["ref"] != "1" || first["carried"] != true || first["carried_for"] != "not_selected" || first["parent_id"] != fixInbox ||
		second["ref"] != "2" || second["carried"] != false || second["parent_ref"] != "1" || second["parent_id"] != first["id"] || second["detached"] != false ||
		applied.dig("data", "counts", "carried") != float64(1) || applied.dig("data", "counts", "detached") != float64(0) ||
		applied.dig("data", "selection", "ancestors") != "carry" {
		t.Fatalf("applied: %s", applied.Body)
	}
	// The carried parent is an open task with the title only.
	task := h.get("/api/v1/tasks/" + first["id"].(string))
	assertStatus(t, task, 200)
	if task.dig("data", "title") != "Plan the trip" || task.dig("data", "state") != "INBOX" {
		t.Fatalf("carried parent: %s", task.Body)
	}
}

// Part of a file over HTTP, then all of it. The parent that came along as a
// container is filled in by the second import: the proposal names it, the
// fields set and the field kept because the person changed it in between,
// the applied result lists it apart from what was created, both documents
// match their schemas, and one undo puts the container back.
func TestImportAPIFillsInAContainerAnEarlierImportBroughtAlong(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(openAPIResource, loadOpenAPI(t)); err != nil {
		t.Fatal(err)
	}
	valid := func(name string, document any) {
		t.Helper()
		schema, err := compiler.Compile(openAPIResource + "#/components/schemas/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(document); err != nil {
			t.Fatalf("%s does not match its schema:\n%v", name, err)
		}
	}
	h := newHarness(t)
	source := importSource(t, "todoist-project.csv")
	item := func(preview answer, index int) map[string]any {
		return preview.dig("data", "items").([]any)[index].(map[string]any)
	}

	chosen := map[string]any{"select": map[string]any{"refs": []string{"2", "5"}}}
	part := h.importPreview(source, chosen)
	assertStatus(t, part, 200)
	valid("ImportProposal", part.Decoded["data"])
	if outcome := item(part, 0)["outcome"].(map[string]any); outcome["action"] != "carry" || outcome["state"] != "INBOX" || item(part, 0)["fills"] != nil {
		t.Fatalf("carried parent: %v", outcome)
	}
	chosen["token"] = part.dig("data", "token")
	first := h.json("POST", importApplyPath, importBody(source, chosen), nil)
	assertStatus(t, first, 200)
	valid("ImportResult", first.Decoded["data"])
	container := first.dig("data", "created").([]any)[0].(map[string]any)["id"].(string)
	if len(first.dig("data", "filled").([]any)) != 0 || first.dig("data", "counts", "filled") != float64(0) {
		t.Fatalf("first apply: %s", first.Body)
	}
	h.patchPriority(container, "C")
	partly := h.storeRevision()

	whole := h.importPreview(source, nil)
	assertStatus(t, whole, 200)
	valid("ImportProposal", whole.Decoded["data"])
	parent := item(whole, 0)
	fills, outcome := parent["fills"].(map[string]any), parent["outcome"].(map[string]any)
	losses := parent["losses"].([]any)
	last := losses[len(losses)-1].(map[string]any)
	if fills["id"] != container || fmt.Sprint(fills["sets"]) != "[state tags deadline notes]" || fmt.Sprint(fills["kept"]) != "[priority]" ||
		outcome["action"] != "fill" || outcome["state"] != "TODO" || outcome["under"] != nil || parent["duplicate"] != nil ||
		last["field"] != "priority" || last["value"] != "A" || last["kind"] != "dropped" ||
		whole.dig("data", "counts", "will_fill") != float64(2) || whole.dig("data", "counts", "will_create") != float64(7) {
		t.Fatalf("the proposal does not say the container is filled in: %v %v %v", fills, outcome, last)
	}

	applied := h.json("POST", importApplyPath, importBody(source, map[string]any{"token": whole.dig("data", "token")}), nil)
	assertStatus(t, applied, 200)
	valid("ImportResult", applied.Decoded["data"])
	filled := applied.dig("data", "filled").([]any)
	if len(filled) != 2 || filled[0].(map[string]any)["id"] != container || filled[0].(map[string]any)["kind"] != "task" ||
		fmt.Sprint(filled[0].(map[string]any)["kept"]) != "[priority]" || filled[1].(map[string]any)["kind"] != "project" ||
		applied.dig("data", "counts", "filled") != float64(2) || applied.dig("data", "counts", "created") != float64(7) ||
		applied.dig("meta", "changed") != true {
		t.Fatalf("applied: %s", applied.Body)
	}
	task := h.get("/api/v1/tasks/" + container)
	assertStatus(t, task, 200)
	if task.dig("data", "priority") != "C" || task.dig("data", "deadline") != "2027-03-14" || task.dig("data", "state") != "TODO" {
		t.Fatalf("the filled container: %s", task.Body)
	}
	undo := h.json("POST", "/api/v1/history/undo", `{"store_revision":`+jsonString(h.storeRevision())+`}`, nil)
	assertStatus(t, undo, 200)
	if h.storeRevision() != partly {
		t.Fatal("one undo did not put back what the first import left")
	}

	// Closed by the person, the container is theirs: a duplicate that says so.
	done := h.json("PATCH", "/api/v1/tasks/"+container, `{"state":"DONE"}`, h.withIfMatch(h.etagOf(container)))
	assertStatus(t, done, 200)
	closed := h.importPreview(source, map[string]any{"select": map[string]any{"refs": []string{"1"}}})
	assertStatus(t, closed, 200)
	valid("ImportProposal", closed.Decoded["data"])
	if duplicate, isDuplicate := item(closed, 0)["duplicate"].(map[string]any); !isDuplicate || duplicate["container"] != "closed" ||
		duplicate["matched_id"] != container || item(closed, 0)["fills"] != nil || item(closed, 0)["outcome"].(map[string]any)["action"] != "skip" {
		t.Fatalf("a closed container: %v", item(closed, 0))
	}
}

// What an app needs to show a proposal without parsing sentences, over HTTP:
// a code on every loss and warning, sentences that name no application,
// duplicates counted by kind, the items left out for having no title, and
// where the written tasks will be found. The document matches its schema.
func TestImportAPIProposalCarriesCodesKindsAndWhereTasksShow(t *testing.T) {
	h := newHarness(t)
	source := `{"format":"tasks-import/1","items":[
		{"kind":"project","title":"New list","children":[{"title":"Paint the door","alarms":[{"offset_seconds":-600}]}]},
		{"title":""},
		{"title":"Call the bank","due":{"date":"2027-01-15"}},
		{"title":"Read the manual"}]}`
	preview := h.importPreview(source, nil)
	assertStatus(t, preview, 200)
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(openAPIResource, loadOpenAPI(t)); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(openAPIResource + "#/components/schemas/ImportProposal")
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(preview.Decoded["data"]); err != nil {
		t.Fatalf("the proposal does not match its schema:\n%v", err)
	}
	for name, want := range map[string]float64{"items": 4, "duplicates": 0, "duplicate_tasks": 0, "duplicate_projects": 0,
		"untitled_skipped": 1, "will_create": 4, "will_show_in_inbox": 1, "will_show_by_date": 1} {
		if got := preview.dig("data", "counts", name); got != want {
			t.Errorf("counts.%s = %v, want %v", name, got, want)
		}
	}
	items := preview.dig("data", "items").([]any)
	loss := items[1].(map[string]any)["losses"].([]any)[0].(map[string]any)
	if loss["code"] != "alarm" || loss["reason"] != "alarms are not imported; set a reminder after importing" ||
		preview.dig("data", "losses").([]any)[0].(map[string]any)["reasons"].([]any)[0].(map[string]any)["code"] != "alarm" {
		t.Fatalf("the alarm loss: %v", loss)
	}
	bank, manual := items[2].(map[string]any)["outcome"].(map[string]any), items[3].(map[string]any)["outcome"].(map[string]any)
	if bank["state"] != "TODO" || bank["dated"] != true || manual["state"] != "INBOX" || manual["dated"] != false {
		t.Fatalf("where the tasks show: %v %v", bank, manual)
	}
	warning := preview.dig("data", "warnings").([]any)[0].(map[string]any)
	if warning["code"] != "empty_item_skipped" || warning["value"] != "1" || warning["message"] != "1 item has nothing in it and is not imported: items[1]" {
		t.Fatalf("the empty item: %v", warning)
	}
	if strings.Contains(preview.Body, "Tasks") {
		t.Fatalf("the proposal names the engine: %s", preview.Body)
	}
	// A document in which nothing has a title is still refused.
	assertError(t, h.importPreview(`{"format":"tasks-import/1","items":[{"title":" "}]}`, nil), 422, "import_refused")
}

// A reminder with no title is a task like any other, over HTTP as on the
// command line: it is imported as "Untitled" with that warning on the item,
// and keeps its date, its notes and what is under it. Only the one with
// nothing in it is left out, and the file says so once under its own code.
func TestImportAPIKeepsAnUntitledItemAndSkipsAnEmptyOne(t *testing.T) {
	h := newHarness(t)
	source := importSource(t, "untitled.json")
	preview := h.importPreview(source, nil)
	assertStatus(t, preview, 200)
	items := preview.dig("data", "items").([]any)
	titles := []string{}
	for index, raw := range items {
		item := raw.(map[string]any)
		titles = append(titles, item["title"].(string))
		warnings := item["warnings"].([]any)
		named := false
		if len(warnings) == 1 {
			warning := warnings[0].(map[string]any)
			named = warning["code"] == "untitled" && warning["field"] == "title" &&
				warning["message"] == `the source has no title for this item; it is imported as "Untitled"`
		}
		if untitled := item["title"] == "Untitled"; untitled != named || (!untitled && len(warnings) != 0) {
			t.Errorf("item %d (%v): warnings %v", index, item["title"], warnings)
		}
	}
	if got := strings.Join(titles, "|"); got != "Untitled|Untitled|Order the frames|Hang the pictures|Untitled|Water the plants" {
		t.Fatalf("items: %s", got)
	}
	item := func(index int) map[string]any { return items[index].(map[string]any) }
	if deadline, _ := item(0)["deadline"].(map[string]any); deadline["date"] != "2027-02-10" ||
		!strings.Contains(item(4)["notes"].(string), "Gate code 4471, ask for Dana") ||
		item(2)["parent_ref"] != item(1)["ref"] || item(3)["parent_ref"] != item(1)["ref"] {
		t.Fatalf("what the untitled items keep: %v", items)
	}
	for name, want := range map[string]float64{"items": 6, "untitled_skipped": 1, "will_create": 6, "warnings": 4, "duplicates": 0} {
		if got := preview.dig("data", "counts", name); got != want {
			t.Errorf("counts.%s = %v, want %v", name, got, want)
		}
	}
	warnings := preview.dig("data", "warnings").([]any)
	if warning := warnings[0].(map[string]any); len(warnings) != 1 || warning["code"] != "empty_item_skipped" || warning["value"] != "1" ||
		warning["field"] != nil || warning["message"] != "1 item has nothing in it and is not imported: items[3]" {
		t.Fatalf("the empty item: %v", warnings)
	}

	applied := h.json("POST", importApplyPath, importBody(source, map[string]any{"token": preview.dig("data", "token")}), nil)
	assertStatus(t, applied, 200)
	if got := applied.dig("data", "counts", "created_tasks"); got != float64(6) {
		t.Fatalf("created_tasks = %v: %s", got, applied.Body)
	}
	untitled, parent, under := 0, "", 0
	rows := []map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(h.storeBytes())), "\n") {
		row := map[string]any{}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	for index, row := range rows {
		if row["title"] != "Untitled" {
			continue
		}
		untitled++
		if index+1 < len(rows) && rows[index+1]["title"] == "Order the frames" {
			parent, _ = row["id"].(string)
		}
	}
	for _, row := range rows {
		if parent != "" && row["parent"] == parent {
			under++
		}
	}
	if untitled != 3 || under != 2 {
		t.Fatalf("%d untitled tasks and %d under the one with children:\n%s", untitled, under, h.storeBytes())
	}
}
