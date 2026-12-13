package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if !strings.HasPrefix(token, "i1.") || preview.dig("data", "format") != "json" || preview.dig("data", "format_detected") != true ||
		preview.dig("data", "counts", "items") != float64(13) || preview.dig("data", "counts", "will_create") != float64(13) ||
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
	if applied.dig("data", "counts", "created") != float64(11) || applied.dig("data", "counts", "created_projects") != float64(3) ||
		applied.dig("data", "counts", "skipped") != float64(2) || applied.dig("meta", "changed") != true ||
		applied.dig("meta", "store_revision") != h.storeRevision() || applied.etag() != `"`+h.storeRevision()+`"` {
		t.Fatalf("apply: %s", applied.Body)
	}
	ids := stringsOf(applied.dig("data", "created_ids"))
	if len(ids) != 11 {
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
	if !strings.Contains(undo.Body, "import: 8 tasks, 3 projects from Tasks interchange JSON") || changed != string(h.storeBytes()) || archive != h.archiveBytes() {
		t.Fatalf("undo: %s", undo.Body)
	}
	_ = before

	// Importing again after a real apply finds every task by its source id.
	preview = h.importPreview(source, nil)
	assertStatus(t, h.json("POST", importApplyPath, importBody(source, map[string]any{"token": preview.dig("data", "token")}), nil), 200)
	again := h.importPreview(source, nil)
	if again.dig("data", "counts", "duplicates") != float64(13) || again.dig("data", "counts", "will_create") != float64(0) {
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
		{"todoist-project.csv", nil}, {"reminders.json", nil}, {"todos.ics", nil}, {"generic.csv", nil},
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
