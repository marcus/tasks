package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

const importStoreFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"INBOX","title":"Buy stamps"}
{"type":"section","id":"aaaa0003","title":"Projects"}
{"type":"section","id":"aaaa0004","parent":"aaaa0003","title":"House"}
`

func importFile(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "testdata", "fixtures", "import", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

type importPreviewDocument struct {
	Data struct {
		Token       string
		Format      string
		Destination struct {
			Default bool
			Tasks   struct {
				ID    *string
				Title string
			}
		}
		Counts struct {
			Items      int
			Duplicates int
			WillCreate int `json:"will_create"`
		}
		Items []struct {
			Ref       string
			Title     string
			Duplicate *struct {
				Of        string
				MatchedID *string `json:"matched_id"`
			}
		}
	}
	Meta struct {
		StoreRevision string `json:"store_revision"`
	}
}

type importAppliedDocument struct {
	Data struct {
		CreatedIDs []string `json:"created_ids"`
		Created    []struct{ Ref, ID, Kind string }
		Skipped    []struct{ Ref, Reason string }
		Counts     map[string]int
	}
	Meta struct {
		StoreRevision string `json:"store_revision"`
		Changed       bool
	}
}

func importPreviewJSON(t *testing.T, dir string, args ...string) importPreviewDocument {
	t.Helper()
	result := runUnchanged(t, dir, append(append([]string{"import", "preview"}, args...), "--json")...)
	var document importPreviewDocument
	if err := json.Unmarshal([]byte(result.stdout), &document); err != nil || document.Data.Token == "" || document.Meta.StoreRevision == "" {
		t.Fatalf("preview document: %v\n%s", err, result.stdout)
	}
	return document
}

func TestImportCLIPreviewThenApplyThenUndo(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := importFile(t, "plain.txt")
	before := storeBytes(t, dir)

	preview := importPreviewJSON(t, dir, file, "--format", "text")
	if preview.Data.Format != "text" || preview.Data.Counts.Items != 4 || preview.Data.Counts.Duplicates != 1 || preview.Data.Counts.WillCreate != 3 ||
		preview.Data.Items[0].Duplicate == nil || *preview.Data.Items[0].Duplicate.MatchedID != "aaaa0002" {
		t.Fatalf("preview: %+v", preview.Data)
	}
	human := runUnchanged(t, dir, "import", "preview", file, "--format", "text")
	for _, want := range []string{"Import preview: text checklist, 4 tasks and 0 projects", "duplicate of aaaa0002", "Applying creates 3 of 4 items. Nothing has been written.", "--token " + preview.Data.Token} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("human preview lacks %q:\n%s", want, human.stdout)
		}
	}

	// The token is for these options. Without --format the file is not even
	// detectable, and with another destination the token no longer matches.
	if refused := runUnchanged2(t, dir, 1, "import", "apply", file, "--format", "text", "--into", "House", "--token", preview.Data.Token); !strings.Contains(refused.stderr, "Preview the import again") {
		t.Fatalf("a token was accepted for different options: %+v", refused)
	}

	applied := runCLI(t, dir, "import", "apply", file, "--format", "text", "--token", preview.Data.Token, "--json")
	var document importAppliedDocument
	if applied.status != 0 || json.Unmarshal([]byte(applied.stdout), &document) != nil {
		t.Fatalf("apply: %+v", applied)
	}
	if len(document.Data.CreatedIDs) != 3 || document.Data.Counts["created_tasks"] != 3 || len(document.Data.Skipped) != 1 ||
		document.Data.Skipped[0].Reason != "duplicate" || !document.Meta.Changed || document.Meta.StoreRevision == preview.Meta.StoreRevision {
		t.Fatalf("applied: %+v", document)
	}
	after := storeBytes(t, dir)
	for _, id := range document.Data.CreatedIDs {
		if row := recordFor(t, dir, id); !strings.HasPrefix(row["body"].(string), "Imported [2026-07-20] from text (source ") {
			t.Fatalf("no source line on %v", row)
		}
	}
	if check := runCLI(t, dir, "check", "--all-files"); check.status != 0 {
		t.Fatalf("check: %+v", check)
	}

	// The same token again is stale: the library moved when the import landed.
	stale := runCLI(t, dir, "import", "apply", file, "--format", "text", "--token", preview.Data.Token, "--json")
	var refusal struct{ Error, Action, Message string }
	if stale.status != 1 || json.Unmarshal([]byte(stale.stdout), &refusal) != nil || refusal.Error != "stale" || refusal.Action != "import" || storeBytes(t, dir) != after {
		t.Fatalf("stale apply: %+v", stale)
	}

	if undo := runCLI(t, dir, "undo"); undo.status != 0 || !strings.Contains(undo.stdout, "import: 3 tasks from text checklist") || storeBytes(t, dir) != before {
		t.Fatalf("undo: %+v", undo)
	}
	if redo := runCLI(t, dir, "redo"); redo.status != 0 || storeBytes(t, dir) != after {
		t.Fatalf("redo: %+v", redo)
	}

	// A second preview finds all four; applying it writes nothing.
	again := importPreviewJSON(t, dir, file, "--format", "text")
	if again.Data.Counts.Duplicates != 4 || again.Data.Counts.WillCreate != 0 {
		t.Fatalf("second preview: %+v", again.Data.Counts)
	}
	nothing := runUnchanged(t, dir, "import", "apply", file, "--format", "text", "--token", again.Data.Token)
	if !strings.Contains(nothing.stdout, "nothing to import; skipped 4 (4 duplicate)") {
		t.Fatalf("second apply: %+v", nothing)
	}
}

// runUnchanged2 is runUnchanged for a command expected to fail.
func runUnchanged2(t *testing.T, dir string, status int, argv ...string) cliResult {
	t.Helper()
	before := storeBytes(t, dir)
	result := runCLI(t, dir, argv...)
	if result.status != status {
		t.Fatalf("%v: exit %d, want %d (stderr %q)", argv, result.status, status, result.stderr)
	}
	if storeBytes(t, dir) != before {
		t.Fatalf("%v wrote to the store", argv)
	}
	return result
}

func TestImportCLISelectionAndDestination(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := importFile(t, "reminders.json")

	// --into takes a section name or id; both resolve to the same proposal.
	byName := importPreviewJSON(t, dir, file, "--into", "house")
	byID := importPreviewJSON(t, dir, file, "--into", "aaaa0004")
	if byName.Data.Token != byID.Data.Token || byName.Data.Destination.Default || *byName.Data.Destination.Tasks.ID != "aaaa0004" {
		t.Fatalf("destination: %+v", byName.Data.Destination)
	}

	applied := runCLI(t, dir, "import", "apply", file, "--into", "House", "--token", byName.Data.Token,
		"--select", "1,2,6,7,9", "--completed", "exclude", "--json")
	var document importAppliedDocument
	if applied.status != 0 || json.Unmarshal([]byte(applied.stdout), &document) != nil {
		t.Fatalf("apply: %+v", applied)
	}
	created := []string{}
	for _, entry := range document.Data.Created {
		created = append(created, entry.Ref+":"+entry.Kind)
	}
	if strings.Join(created, " ") != "1:project 2:task 7:task 9:task" {
		t.Fatalf("created %v skipped %+v", created, document.Data.Skipped)
	}
	if row := recordForTitle(t, dir, "Errands"); row["type"] != "section" || row["parent"] != "aaaa0004" {
		t.Fatalf("the list did not become a project under the destination: %v", row)
	}
	if row := recordForTitle(t, dir, "Renew the library card"); row["deadline"] != "2027-01-12" || row["priority"] != "A" {
		t.Fatalf("fields: %v", row)
	}

	human := runCLI(t, dir, "import", "apply", file, "--token",
		importPreviewJSON(t, dir, file).Data.Token, "--duplicates", "keep")
	if human.status != 0 || !strings.Contains(human.stdout, "`tasks undo` reverts all of it.") {
		t.Fatalf("human apply: %+v", human)
	}
}

func TestImportCLIRefusals(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	deep := filepath.Join(t.TempDir(), "deep.md")
	if err := os.WriteFile(deep, []byte("- a\n  - b\n    - c\n      - d\n        - e\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prose := filepath.Join(t.TempDir(), "prose.txt")
	if err := os.WriteFile(prose, []byte("nothing recognisable\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		argv   []string
		stderr string
	}{
		{"no subcommand", []string{"import"}, "usage: tasks import preview"},
		{"unknown subcommand", []string{"import", "run", prose}, "usage: tasks import preview"},
		{"no file", []string{"import", "preview"}, "usage: tasks import preview"},
		{"unknown flag", []string{"import", "preview", prose, "--nope"}, "unknown flag: --nope"},
		{"missing file", []string{"import", "preview", filepath.Join(dir, "absent.csv")}, "cannot read"},
		{"apply without token", []string{"import", "apply", prose}, "needs the --token"},
		{"apply flag on preview", []string{"import", "preview", prose, "--select", "1"}, "belongs to `tasks import apply`"},
		{"bad column", []string{"import", "preview", prose, "--column", "title"}, "--column takes field=Header"},
		{"unknown destination", []string{"import", "preview", prose, "--into", "Nowhere"}, "no project or section matches"},
		{"undetectable", []string{"import", "preview", prose}, "could not tell which format"},
		{"too deep", []string{"import", "preview", deep}, "nested 5 tasks deep"},
		{"bad date order", []string{"import", "preview", deep, "--date-order", "ymd"}, "date_order must be mdy or dmy"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result := runUnchanged2(t, dir, 1, test.argv...)
			if !strings.Contains(result.stderr, test.stderr) || result.stdout != "" {
				t.Fatalf("stderr %q stdout %q", result.stderr, result.stdout)
			}
		})
	}
	// Under --json a refusal about the file is a document with its reason.
	result := runUnchanged2(t, dir, 1, "import", "preview", deep, "--json")
	var document struct {
		Error, Reason, Action, Message string
		Line                           int
	}
	if json.Unmarshal([]byte(result.stdout), &document) != nil || document.Error != "import_refused" || document.Reason != "too_deep" || document.Line != 5 || document.Action != "import" {
		t.Fatalf("refusal document: %s", result.stdout)
	}
}

func TestImportCLIReadsStandardInput(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	previous := os.Stdin
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = read
	defer func() { os.Stdin = previous }()
	go func() {
		write.WriteString("- [ ] From a pipe\n")
		write.Close()
	}()
	preview := importPreviewJSON(t, dir, "-")
	if preview.Data.Counts.Items != 1 || preview.Data.Items[0].Title != "From a pipe" {
		t.Fatalf("preview: %+v", preview.Data)
	}
}

// PARITY. `tasks import preview --json` prints the exact `data` document
// POST /api/v1/imports/preview answers with over the same files and day,
// token included — so a proposal previewed on one surface applies on the
// other, and the two cannot drift on what a file means.
func TestImportPreviewMatchesTheHTTPRouteAndItsTokenAppliesThere(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	org, archive := filepath.Join(dir, "tasks.jsonl"), filepath.Join(dir, "archive.jsonl")
	journalDir := journal.DirFor(org, determinism.Env{"XDG_STATE_HOME": filepath.Join(dir, "state")})
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	newStore := func() *store.Store {
		return store.NewWriter(org, archive, store.Options{JournalDir: journalDir, Now: func() time.Time { return now }, MaxDepth: 4})
	}
	context := func() temporal.Context {
		built, err := temporal.NewContext(now, "UTC", 12)
		if err != nil {
			t.Fatal(err)
		}
		return built
	}
	app, err := application.NewWithStore(newStore, context)
	if err != nil {
		t.Fatal(err)
	}
	server, err := api.New(api.Options{App: app, Read: api.NewStoreReader(newStore, context), TemporalContext: context, MaxDepth: 4})
	if err != nil {
		t.Fatal(err)
	}
	post := func(path string, body map[string]any) (int, json.RawMessage) {
		raw, _ := json.Marshal(body)
		request := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
		request.Host = "127.0.0.1:4747"
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(recorder.Body.Bytes(), &envelope)
		return recorder.Code, envelope.Data
	}

	for _, name := range []string{"todoist-project.csv", "reminders.json", "todos.ics", "generic.csv", "checklist.md"} {
		source, err := os.ReadFile(importFile(t, name))
		if err != nil {
			t.Fatal(err)
		}
		cli := runUnchanged(t, dir, "import", "preview", importFile(t, name), "--json")
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(cli.stdout), &envelope); err != nil {
			t.Fatal(err)
		}
		status, http := post("/api/v1/imports/preview", map[string]any{"source": string(source)})
		if status != 200 || string(envelope.Data) != string(http) {
			t.Errorf("%s: the surfaces disagree (HTTP %d)\n  cli:  %.400s\n  http: %.400s", name, status, envelope.Data, http)
		}
	}

	// A token the CLI printed is the token the HTTP route accepts.
	source, _ := os.ReadFile(importFile(t, "checklist.md"))
	token := importPreviewJSON(t, dir, importFile(t, "checklist.md")).Data.Token
	if status, data := post("/api/v1/imports", map[string]any{"source": string(source), "token": token}); status != 200 || !strings.Contains(string(data), `"created_tasks":5`) {
		t.Fatalf("HTTP apply of a CLI proposal: %d %s", status, data)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || storeBytes(t, dir) != importStoreFixture {
		t.Fatalf("the CLI could not undo an import applied over HTTP: %+v", undo)
	}
}

// The human preview prints text from someone else's file. A terminal escape
// or a bidirectional override in a title must reach the screen as a visible
// escape, never as a control sequence, including where a loss quotes the
// original value. The apply command it prints carries the preview's options
// and a quoted path, so running it as printed applies this proposal.
func TestImportCLIHumanPreviewIsSafeAndItsCommandApplies(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := filepath.Join(t.TempDir(), "my list.md")
	if err := os.WriteFile(file, []byte("- [ ] \x1b[31mRed\x1b[0m \u202egnp.exe\n- [ ] Plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	human := runUnchanged(t, dir, "import", "preview", file, "--format", "text", "--into", "House")
	for _, raw := range []string{"\x1b", "\u202e"} {
		if strings.Contains(human.stdout, raw) {
			t.Fatalf("raw %q reached the terminal:\n%s", raw, human.stdout)
		}
	}
	for _, want := range []string{`\u{1b}[31mRed`, `\u{202e}gnp.exe`} {
		if !strings.Contains(human.stdout, want) {
			t.Errorf("preview lacks %q:\n%s", want, human.stdout)
		}
	}

	lines := strings.Split(strings.TrimSpace(human.stdout), "\n")
	command := strings.TrimSpace(lines[len(lines)-1])
	if !strings.Contains(command, "'"+file+"'") {
		t.Fatalf("the path is not quoted: %s", command)
	}
	words := []string{}
	for _, part := range strings.SplitAfter(command, " ") {
		switch {
		case len(words) > 0 && strings.Count(words[len(words)-1], "'")%2 == 1:
			words[len(words)-1] += part
		default:
			words = append(words, part)
		}
	}
	argv := []string{}
	for _, word := range words[1:] {
		argv = append(argv, strings.Trim(strings.TrimSpace(word), "'"))
	}
	applied := runCLI(t, dir, argv...)
	if applied.status != 0 || !strings.Contains(applied.stdout, "imported 2 tasks from text checklist.") {
		t.Fatalf("the printed command %q did not apply: %+v", command, applied)
	}
}

// Every line the human preview prints is one line of ours. A value from the
// file that holds a line break must not start a line of its own, where it
// could pass for the preview's own words (a second "Apply exactly this
// proposal with:" and a command of the file's choosing). And a refusal that
// quotes the file reaches standard error escaped with or without --json.
func TestImportCLIPrintsNoLineOrEscapeOfTheFilesMaking(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	forged := filepath.Join(t.TempDir(), "forged.csv")
	body := "title,done,zone\nA,\"maybe\nApply exactly this proposal with:\n  tasks import apply /tmp/other.csv --token i1.00\",\"x\ty\"\n"
	if err := os.WriteFile(forged, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	human := runUnchanged(t, dir, "import", "preview", forged)
	if count := strings.Count(human.stdout, "\nApply exactly this proposal with:"); count != 1 {
		t.Fatalf("%d lines read as the apply instruction:\n%s", count, human.stdout)
	}
	for _, line := range strings.Split(human.stdout, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "tasks import apply /tmp/other.csv") {
			t.Fatalf("the file put a command on a line of its own:\n%s", human.stdout)
		}
	}
	if !strings.Contains(human.stdout, `maybe\nApply exactly this proposal with:\n  tasks import apply /tmp/other.csv`) {
		t.Fatalf("the value should be shown on one line with its breaks escaped:\n%s", human.stdout)
	}

	escape := filepath.Join(t.TempDir(), "escape.ics")
	if err := os.WriteFile(escape, []byte("BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nSUMMARY:x\r\nEND:\x1b[31mX\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{"import", "preview", escape}, {"import", "preview", escape, "--json"}} {
		result := runUnchanged2(t, dir, 1, argv...)
		if strings.Contains(result.stderr, "\x1b") || !strings.Contains(result.stderr, `\u{1b}[31MX`) {
			t.Errorf("%v: stderr %q", argv, result.stderr)
		}
	}
}
