package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/importer"
	"github.com/marcus/tasks/internal/temporal"
)

var importDay = temporal.Date{Year: 2026, Month: 12, Day: 12}

func importFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "import", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func importRequest(source []byte, options importer.Options) ImportRequest {
	return ImportRequest{Source: source, Options: options, Today: importDay, Timezone: "Europe/London"}
}

// importPreview previews and asserts the one property every preview has: it
// leaves both files, and the journal, exactly as they were.
func importPreview(t *testing.T, s *Store, request ImportRequest) ImportResult {
	t.Helper()
	before := s.FileSnapshot()
	history := historyKey(s)
	request.Apply = false
	preview := s.Import(request)
	if !sameSnapshot(before, s.FileSnapshot()) || historyKey(s) != history {
		t.Fatal("a preview wrote")
	}
	return preview
}

// historyKey is the journal's next undo and redo labels, so a test can tell
// whether a call recorded a step.
func historyKey(s *Store) string {
	peek := s.PeekHistory()
	label := func(value *string) string {
		if value == nil {
			return "-"
		}
		return *value
	}
	return label(peek.Undo) + "|" + label(peek.Redo)
}

func importApply(t *testing.T, s *Store, request ImportRequest) ImportResult {
	t.Helper()
	preview := importPreview(t, s, request)
	if !preview.OK() || preview.Proposal == nil {
		t.Fatalf("preview: %+v %+v", preview.MutationResult, preview.Refusal)
	}
	request.Apply, request.Token = true, preview.Proposal.Token
	return s.Import(request)
}

func TestImportLandsInOneWriteAndOneUndo(t *testing.T) {
	s, _ := writerFixture(t, fixtureStore)
	source := []byte("# Errands\n- [ ] Post the parcel @due(2027-01-15 5pm)\n    - [x] Weigh it @done(2026-12-01)\n- [ ] Buy stamps\n")
	before := s.FileSnapshot()
	done := importApply(t, s, importRequest(source, importer.Options{}))
	if done.Status != MutationOK || len(done.Created) != 4 || len(done.Headings) != 1 {
		t.Fatalf("apply: %+v created %+v", done.MutationResult, done.Created)
	}
	// The exact bytes: existing lines untouched, the new heading and its
	// subtree appended in file order, every new task stamped once.
	want := fixtureStore + `{"type":"section","id":"bbbb0001","title":"Projects"}
{"type":"section","id":"bbbb0002","parent":"bbbb0001","title":"Errands"}
{"type":"task","id":"bbbb0003","parent":"bbbb0002","state":"TODO","title":"Post the parcel","deadline":"2027-01-15","deadline_time":{"local":"17:00"},"body":"Imported [2026-12-12] from text (source ccbdc661145dee58).","updated":"2026-03-14T15:09:26Z#fixture"}
{"type":"task","id":"bbbb0004","parent":"bbbb0003","state":"DONE","title":"Weigh it","closed":"2026-12-01","body":"Imported [2026-12-12] from text (source 4118ff036a2fc727).","updated":"2026-03-14T15:09:26Z#fixture"}
{"type":"task","id":"bbbb0005","parent":"bbbb0002","state":"TODO","title":"Buy stamps","body":"Imported [2026-12-12] from text (source 38678154b2648ded).","updated":"2026-03-14T15:09:26Z#fixture"}
`
	if got := readStore(t, s); got != want {
		t.Fatalf("store bytes:\n%s\nwant:\n%s", got, want)
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("the imported store fails check")
	}
	if done.StoreRevision != revisionOfSnapshot(s.FileSnapshot()) || len(done.TouchedIDs) != 4 {
		t.Fatalf("result: revision %q touched %v", done.StoreRevision, done.TouchedIDs)
	}
	after := s.FileSnapshot()
	peek := s.PeekHistory()
	if peek.Undo == nil || *peek.Undo != "import: 3 tasks, 1 project from text checklist" {
		t.Fatalf("history label %v", peek.Undo)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
		t.Fatal("one undo did not restore the files byte for byte")
	}
	if status, _ := s.HistoryStep(-1); status == HistoryOK {
		t.Fatal("the import took more than one undo step")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || !sameSnapshot(after, s.FileSnapshot()) {
		t.Fatal("redo did not restore the imported bytes")
	}
}

// With an archive beside the live file, undo and redo restore both exactly.
func TestImportUndoRestoresBothFiles(t *testing.T) {
	s, _ := writerFixture(t, archiveTreeFixture)
	if sweep := s.ArchiveSweep(sweepDay, nil); !sweep.OK() {
		t.Fatalf("sweep: %+v", sweep)
	}
	before := s.FileSnapshot()
	if before.Archive == nil {
		t.Fatal("the fixture has no archive")
	}
	done := importApply(t, s, importRequest(importFixture(t, "reminders.json"), importer.Options{}))
	if done.Status != MutationOK {
		t.Fatalf("apply: %+v", done.MutationResult)
	}
	after := s.FileSnapshot()
	if *after.Archive != *before.Archive {
		t.Fatal("an import changed the archive")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
		t.Fatal("undo did not restore both files")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || !sameSnapshot(after, s.FileSnapshot()) {
		t.Fatal("redo did not restore both files")
	}
}

func TestEveryFixtureImportsIntoAValidStore(t *testing.T) {
	for _, test := range []struct{ file, format string }{
		{"todoist-project.csv", ""}, {"reminders.json", ""}, {"untitled.json", ""}, {"todos.ics", ""}, {"generic.csv", ""},
		{"checklist.md", ""}, {"outline.taskpaper", ""}, {"plain.txt", "text"},
	} {
		t.Run(test.file, func(t *testing.T) {
			s, _ := writerFixture(t, fixtureStore)
			before := s.FileSnapshot()
			request := importRequest(importFixture(t, test.file), importer.Options{Format: test.format})
			done := importApply(t, s, request)
			if done.Status != MutationOK || len(done.Created) != done.Proposal.Counts.WillCreate {
				t.Fatalf("apply: %+v", done.MutationResult)
			}
			if result := check.CheckStore(s.org, s.archive); !result.OK() {
				t.Fatalf("check: %+v", result.Errors)
			}
			// The same file again: every task is found by its source
			// identifier and nothing is written.
			after := s.FileSnapshot()
			again := importApply(t, s, request)
			if again.Status != MutationNoChange || len(again.Created) != 0 || !sameSnapshot(after, s.FileSnapshot()) {
				t.Fatalf("second import: %+v created %d", again.MutationResult, len(again.Created))
			}
			tasks := 0
			for _, item := range again.Proposal.Items {
				if item.Kind != "task" {
					continue
				}
				tasks++
				if item.Duplicate == nil || item.Duplicate.Of != "library" || item.Duplicate.MatchedID == nil {
					t.Errorf("%q was not found again: %+v", item.Title, item.Duplicate)
				}
			}
			if tasks == 0 || again.Proposal.Counts.Duplicates != again.Proposal.Counts.Items {
				t.Fatalf("counts %+v", again.Proposal.Counts)
			}
			if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
				t.Fatal("undo did not restore the original bytes")
			}
		})
	}
}

// The source identifier survives what a person does to the task afterwards:
// renaming it, moving it, completing it and sweeping it to the archive.
func TestSecondImportFindsRenamedMovedAndArchivedTasks(t *testing.T) {
	s, _ := writerFixture(t, fixtureStore)
	source := []byte("- [ ] Alpha\n- [ ] Beta\n- [ ] Gamma\n")
	request := importRequest(source, importer.Options{})
	first := importApply(t, s, request)
	if first.Status != MutationOK || len(first.Created) != 3 {
		t.Fatalf("first: %+v", first.MutationResult)
	}
	alpha, beta, gamma := first.Created[0].ID, first.Created[1].ID, first.Created[2].ID
	expected, _ := s.ExpectedFor(alpha, FieldTitle)
	if result := s.PatchTask(alpha, FieldTitle, "Alpha, renamed", expected, "", "2026-12-12"); !result.OK() {
		t.Fatalf("retitle: %+v", result)
	}
	project := s.CreateProject("Elsewhere")
	expected, _ = s.ExpectedFor(beta, FieldLocation)
	if moved := s.Patch(PatchRequest{ID: beta, Field: FieldLocation, Value: PlacementValue(project.Summary.CreatedID, ""), Expected: expected, Today: "2026-12-12"}); !moved.OK() {
		t.Fatalf("move: %+v", moved)
	}
	expected, _ = s.ExpectedFor(gamma, FieldState)
	if result := s.PatchTask(gamma, FieldState, "DONE", expected, "", "2026-12-12"); !result.OK() {
		t.Fatalf("done: %+v", result)
	}
	if sweep := s.ArchiveSweep("2026-12-12", nil); !sweep.OK() || sweep.Roots != 1 {
		t.Fatalf("sweep: %+v", sweep)
	}

	// A fourth line is new; the three above are found wherever they went.
	request.Source = append(source, []byte("- [ ] Delta\n")...)
	preview := importPreview(t, s, request)
	got := []string{}
	for _, item := range preview.Proposal.Items {
		if item.Duplicate == nil {
			got = append(got, item.Title+":new")
			continue
		}
		got = append(got, item.Title+":"+item.Duplicate.Reason+"/"+*item.Duplicate.MatchedIn+"="+*item.Duplicate.MatchedID)
	}
	want := "Alpha:source_id/live=" + alpha + " Beta:source_id/live=" + beta + " Gamma:source_id/archive=" + gamma + " Delta:new"
	if strings.Join(got, " ") != want {
		t.Fatalf("duplicates %v\nwant %s", got, want)
	}
	second := importApply(t, s, request)
	if second.Status != MutationOK || len(second.Created) != 1 || len(second.Skipped) != 3 {
		t.Fatalf("second: %+v created %+v", second.MutationResult, second.Created)
	}
	if row, found := recordFor(t, s.org, "Delta"); !found || row.String("parent") != "1a2b3c01" {
		t.Fatal("the new task is not in the Inbox")
	}
}

func TestImportRefusesAStaleToken(t *testing.T) {
	source := []byte("- [ ] Alpha\n")
	base := importRequest(source, importer.Options{})
	cases := []struct {
		name   string
		change func(s *Store, request *ImportRequest)
	}{
		{"the library changed", func(s *Store, _ *ImportRequest) {
			if result := s.CreateTask(CreateCommand{Title: "Slipped in"}, "2026-12-12"); !result.OK() {
				t.Fatalf("capture: %+v", result)
			}
		}},
		{"the archive changed", func(s *Store, _ *ImportRequest) {
			if err := os.WriteFile(s.archive, []byte(`{"type":"meta","version":2}`+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"the file changed", func(_ *Store, request *ImportRequest) { request.Source = []byte("- [ ] Alpha\n- [ ] Beta\n") }},
		{"the options changed", func(_ *Store, request *ImportRequest) { request.Options.Into = "1a2b3c01" }},
		{"the day changed", func(_ *Store, request *ImportRequest) { request.Today = importDay.AddDays(1) }},
		{"the token is not this proposal's", func(_ *Store, request *ImportRequest) { request.Token = "i3." + strings.Repeat("0", 64) }},
		{"no token", func(_ *Store, request *ImportRequest) { request.Token = "" }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			s, _ := writerFixture(t, fixtureStore)
			request := base
			preview := importPreview(t, s, request)
			request.Apply, request.Token = true, preview.Proposal.Token
			test.change(s, &request)
			before := s.FileSnapshot()
			history := historyKey(s)
			refused := s.Import(request)
			if refused.Status != MutationStale || len(refused.Created) != 0 {
				t.Fatalf("status %q", refused.Status)
			}
			if !sameSnapshot(before, s.FileSnapshot()) || historyKey(s) != history {
				t.Fatal("a stale apply wrote")
			}
		})
	}
	// Previewing again against the changed library yields a token that works.
	s, _ := writerFixture(t, fixtureStore)
	stale := importPreview(t, s, base).Proposal.Token
	s.CreateTask(CreateCommand{Title: "Slipped in"}, "2026-12-12")
	if fresh := importPreview(t, s, base).Proposal.Token; fresh == stale {
		t.Fatal("the token did not change with the library")
	}
	if done := importApply(t, s, base); done.Status != MutationOK {
		t.Fatalf("fresh apply: %+v", done.MutationResult)
	}
}

func TestImportRefusalsWriteNothing(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		options importer.Options
		status  MutationStatus
		code    string
	}{
		{"malformed", `{"format":"tasks-import/1","items":[{"title":"A","kind":"folder"}]}`, importer.Options{}, MutationInvalid, importer.RefusalMalformed},
		{"nothing but empty items", `{"format":"tasks-import/1","items":[{"title":" "},{"completed":true}]}`, importer.Options{}, MutationInvalid, importer.RefusalMalformed},
		{"undetectable", "prose", importer.Options{}, MutationInvalid, importer.RefusalUnsupportedFormat},
		{"too deep", "- a\n  - b\n    - c\n      - d\n        - e\n", importer.Options{}, MutationTooDeep, importer.RefusalTooDeep},
		{"too many", strings.Repeat("- [ ] t\n", importer.MaxItems+1), importer.Options{}, MutationInvalid, importer.RefusalTooManyItems},
		{"too large", strings.Repeat("- [ ] padding padding padding\n", importer.MaxSourceBytes/30+1), importer.Options{}, MutationInvalid, importer.RefusalTooLarge},
		{"unknown destination", "- [ ] a\n", importer.Options{Into: "deadbeef"}, MutationInvalid, importer.RefusalUnknownDestination},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			s, _ := writerFixture(t, fixtureStore)
			request := importRequest([]byte(test.source), test.options)
			preview := importPreview(t, s, request)
			if preview.Status != test.status || preview.Refusal == nil || preview.Refusal.Code != test.code || preview.Proposal != nil || preview.FirstError() == "" {
				t.Fatalf("preview: %+v %+v", preview.MutationResult, preview.Refusal)
			}
			// An apply cannot get past the token check without a proposal;
			// even with the right token the same refusal stands.
			before := s.FileSnapshot()
			request.Apply = true
			revision, _ := s.StoreRevision()
			request.Token = importer.Token(request.Source, request.Options,
				importer.Environment{Today: importDay, Timezone: "Europe/London", MaxDepth: 4}, revision)
			applied := s.Import(request)
			if applied.Status != test.status || applied.Refusal == nil || !sameSnapshot(before, s.FileSnapshot()) {
				t.Fatalf("apply: %+v", applied.MutationResult)
			}
		})
	}
}

func TestImportIntoAnEmptyLibrary(t *testing.T) {
	root := t.TempDir()
	s := writerAt(t, root)
	request := importRequest([]byte("- [ ] First\n"), importer.Options{})
	preview := importPreview(t, s, request)
	if !preview.OK() || preview.Proposal.Destination.Tasks.Exists {
		t.Fatalf("preview: %+v", preview.MutationResult)
	}
	if _, err := os.Stat(s.org); !os.IsNotExist(err) {
		t.Fatal("a preview created the library file")
	}
	done := importApply(t, s, request)
	if done.Status != MutationOK || len(done.Headings) != 1 || done.Headings[0].Title != "Inbox" {
		t.Fatalf("apply: %+v headings %+v", done.MutationResult, done.Headings)
	}
	if row, found := recordFor(t, s.org, "First"); !found || row.String("state") != "INBOX" || row.String("parent") != done.Headings[0].ID {
		t.Fatal("the first task is not in the new Inbox")
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("check failed")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK {
		t.Fatalf("undo: %s", status)
	}
	if _, err := os.Stat(s.org); !os.IsNotExist(err) {
		t.Fatal("undo did not remove the file the import created")
	}
}

func TestImportRefusesAnInvalidOrUnsupportedStore(t *testing.T) {
	invalid, _ := writerFixture(t, `{"type":"meta","version":2}`+"\n"+`{"type":"task","id":"1a2b3c02","parent":"missing0","state":"TODO","title":"Orphan"}`+"\n")
	if result := invalid.Import(importRequest([]byte("- [ ] a\n"), importer.Options{})); result.Status != MutationStoreInvalid {
		t.Fatalf("invalid store: %q", result.Status)
	}
	future, _ := writerFixture(t, `{"type":"meta","version":3}`+"\n")
	if result := future.Import(importRequest([]byte("- [ ] a\n"), importer.Options{})); result.Status != MutationUnsupportedSchema {
		t.Fatalf("future schema: %q", result.Status)
	}
}

// todoistExport builds a synthetic Todoist CSV of `count` tasks in sections
// of one hundred, with subtasks, dates, repeats, labels and comments.
func todoistExport(count int) []byte {
	var out strings.Builder
	out.WriteString("TYPE,CONTENT,DESCRIPTION,PRIORITY,INDENT,AUTHOR,RESPONSIBLE,DATE,DATE_LANG,TIMEZONE,DURATION,DURATION_UNIT,DEADLINE,DEADLINE_LANG\n")
	dates := []string{"", "2027-03-14", "14 Mar 2027 09:30", "every monday", "every 2 weeks", "every! 3 days"}
	for index := 0; index < count; index++ {
		if index%100 == 0 {
			fmt.Fprintf(&out, "section,Area %d,,,,,,,,,,,,\n", index/100+1)
		}
		fmt.Fprintf(&out, "task,Task number %d @label%d,Notes for task %d.,%d,%d,Sample User (1000001),,%s,en,Europe/London,,None,,\n",
			index+1, index%7, index+1, index%4+1, index%3+1, dates[index%len(dates)])
		if index%10 == 0 {
			fmt.Fprintf(&out, "note,A comment on task %d.,,,,Sample User (1000001),,,,,,,,\n", index+1)
		}
	}
	return []byte(out.String())
}

// Five thousand tasks is a long-time user's whole Todoist. The bounds are
// loose on purpose (they catch an accidental quadratic, not a slow machine),
// and the measured times are logged for the record.
func TestImportFiveThousandTasks(t *testing.T) {
	s, _ := writerFixture(t, fixtureStore)
	source := todoistExport(5000)
	request := importRequest(source, importer.Options{})
	before := s.FileSnapshot()

	started := time.Now()
	preview := importPreview(t, s, request)
	previewed := time.Since(started)
	if !preview.OK() || preview.Proposal.Counts.Tasks != 5000 || preview.Proposal.Counts.Projects != 50 {
		t.Fatalf("preview: %+v %+v", preview.MutationResult, preview.Refusal)
	}
	request.Apply, request.Token = true, preview.Proposal.Token
	started = time.Now()
	done := s.Import(request)
	applied := time.Since(started)
	if done.Status != MutationOK || len(done.Created) != 5050 {
		t.Fatalf("apply: %+v", done.MutationResult)
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("check failed")
	}
	after := s.FileSnapshot()

	request.Apply, request.Token = false, ""
	started = time.Now()
	again := s.Import(request)
	repeated := time.Since(started)
	if !again.OK() || again.Proposal.Counts.Duplicates != 5050 || again.Proposal.Counts.WillCreate != 0 {
		t.Fatalf("second preview: %+v", again.Proposal.Counts)
	}

	started = time.Now()
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
		t.Fatal("undo did not restore the original bytes")
	}
	undone := time.Since(started)
	if status, _ := s.HistoryStep(1); status != HistoryOK || !sameSnapshot(after, s.FileSnapshot()) {
		t.Fatal("redo did not restore the imported bytes")
	}
	t.Logf("5,000 tasks (%d source bytes, %d library bytes after): preview %s, apply %s, preview against the imported library %s, undo %s",
		len(source), len(*after.Org), previewed.Round(time.Millisecond), applied.Round(time.Millisecond),
		repeated.Round(time.Millisecond), undone.Round(time.Millisecond))
	for name, took := range map[string]time.Duration{"preview": previewed, "apply": applied, "second preview": repeated} {
		if took > 20*time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
}

// The file is read before any lock is taken. Reading is the slow part of an
// import, and for a large or hostile file it can be very slow; it needs
// nothing from the library. So while a read is in progress a writer must go
// straight through, for a preview (which would otherwise hold the shared
// lock) and for an apply (which would hold the exclusive one). The import
// then meets the library as the writer left it: a preview describes the new
// revision, and an apply made for the old one is stale.
func TestAWriterIsNotBlockedWhileAnImportReadsItsFile(t *testing.T) {
	for _, apply := range []bool{false, true} {
		name := "preview"
		if apply {
			name = "apply"
		}
		t.Run(name, func(t *testing.T) {
			s, _ := writerFixture(t, fixtureStore)
			request := importRequest([]byte("- [ ] Alpha\n"), importer.Options{})
			token := importPreview(t, s, request).Proposal.Token

			reading, release := make(chan struct{}), make(chan struct{})
			original := readImport
			readImport = func(source []byte, options importer.Options, environment importer.Environment) (*importer.Source, *importer.Refusal) {
				close(reading)
				<-release
				return original(source, options, environment)
			}
			defer func() { readImport = original }()

			if apply {
				request.Apply, request.Token = true, token
			}
			imported := make(chan ImportResult, 1)
			go func() { imported <- s.Import(request) }()
			<-reading

			wrote := make(chan bool, 1)
			go func() { wrote <- s.CreateTask(CreateCommand{Title: "Written during the read"}, "2026-12-12").OK() }()
			select {
			case ok := <-wrote:
				if !ok {
					close(release)
					t.Fatal("the write failed")
				}
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("a writer waited on an import that was only reading its file")
			}
			close(release)
			result := <-imported

			readImport = original
			fresh := importPreview(t, s, importRequest(request.Source, request.Options))
			if fresh.Proposal.Token == token {
				t.Fatal("the write did not change the revision")
			}
			if apply {
				if result.Status != MutationStale || len(result.Created) != 0 {
					t.Fatalf("an apply made before the write: %+v", result.MutationResult)
				}
				return
			}
			if !result.OK() || result.Proposal == nil || result.Proposal.Token != fresh.Proposal.Token || result.StoreRevision != fresh.StoreRevision {
				t.Fatalf("the preview does not describe the library the writer left: %+v", result.MutationResult)
			}
		})
	}
}

// Undo puts both files back byte for byte, which is the revision the token
// was made for. The token therefore applies again: a person who undoes an
// import may apply it again, and gets exactly the proposal they saw. This is
// intended and documented; the token is not single-use.
func TestTheSameTokenAppliesAgainAfterUndo(t *testing.T) {
	s, _ := writerFixture(t, fixtureStore)
	request := importRequest(importFixture(t, "checklist.md"), importer.Options{})
	before := s.FileSnapshot()
	first := importApply(t, s, request)
	if first.Status != MutationOK {
		t.Fatalf("apply: %+v", first.MutationResult)
	}
	imported := s.FileSnapshot()
	request.Apply, request.Token = true, first.Proposal.Token
	if again := s.Import(request); again.Status != MutationStale {
		t.Fatalf("the token applied twice without an undo: %q", again.Status)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
		t.Fatal("undo did not restore the original bytes")
	}
	again := s.Import(request)
	if again.Status != MutationOK || len(again.Created) != len(first.Created) {
		t.Fatalf("the token did not apply again after undo: %+v", again.MutationResult)
	}
	// The second apply writes the same tasks under new ids.
	if len(*s.FileSnapshot().Org) != len(*imported.Org) {
		t.Fatal("the second apply wrote something else")
	}
}

// Part of a file, then all of it. The parent that came along as a container
// is filled in by the second import, in the same single write and journal
// step as everything that import creates: one Undo puts back the bytes the
// first import left, container and all.
func TestALaterImportFillsInAContainerInOneUndoStep(t *testing.T) {
	s, _ := writerFixture(t, fixtureStore)
	source := importFixture(t, "todoist-project.csv")
	request := importRequest(source, importer.Options{})
	request.Selection = importer.Selection{Refs: []string{"2", "5"}}
	first := importApply(t, s, request)
	if first.Status != MutationOK || len(first.Created) != 4 {
		t.Fatalf("first: %+v created %+v", first.MutationResult, first.Created)
	}
	beds, _ := recordFor(t, s.org, "Plan the garden beds")
	if beds.Has("priority") || beds.Has("deadline") || !strings.HasSuffix(beds.String("body"), "as a container, with its title only.") {
		t.Fatalf("the carried parent: %+v", beds)
	}
	partly := s.FileSnapshot()

	// The preview says it before anything is written.
	request.Selection = importer.Selection{}
	preview := importPreview(t, s, request)
	if item := preview.Proposal.Items[0]; item.Outcome.Action != importer.ActionFill || item.Duplicate != nil ||
		item.Fills == nil || item.Fills.ID != beds.String("id") || strings.Join(item.Fills.Sets, ",") != "state,priority,tags,deadline,notes" {
		t.Fatalf("preview of the parent: %+v %+v", item.Outcome, item.Fills)
	}

	second := importApply(t, s, request)
	if second.Status != MutationOK || len(second.Filled) != 2 || len(second.Created) != preview.Proposal.Counts.WillCreate ||
		second.Filled[0].ID != beds.String("id") {
		t.Fatalf("second: %+v filled %+v", second.MutationResult, second.Filled)
	}
	beds, _ = recordFor(t, s.org, "Plan the garden beds")
	if beds.String("priority") != "A" || beds.String("deadline") != "2027-03-14" || beds.String("state") != "TODO" ||
		beds.String("updated") == "" || strings.Contains(beds.String("body"), "as a container") ||
		!strings.Contains(beds.String("body"), "\nSketch the layout first.") {
		t.Fatalf("the parent was not filled in: %+v", beds)
	}
	if chores, _ := recordFor(t, s.org, "Weekly chores"); chores.String("body") != "Things that repeat." {
		t.Fatalf("the project was not filled in: %q", chores.String("body"))
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("the store fails check")
	}
	touched := strings.Join(second.TouchedIDs, " ")
	if !strings.Contains(touched, second.Filled[0].ID) || !strings.Contains(touched, second.Filled[1].ID) {
		t.Fatalf("the filled records are not reported as touched: %s", touched)
	}
	if peek := s.PeekHistory(); peek.Undo == nil || *peek.Undo != fmt.Sprintf("import: %d tasks, 2 filled in from Todoist CSV", len(second.Created)) {
		t.Fatalf("history label %v", *peek.Undo)
	}
	whole := s.FileSnapshot()
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(partly, s.FileSnapshot()) {
		t.Fatal("one undo did not restore the bytes the first import left")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || !sameSnapshot(whole, s.FileSnapshot()) {
		t.Fatal("redo did not restore the filled bytes")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(partly, s.FileSnapshot()) {
		t.Fatal("undo after redo")
	}

	// Filling in is a write even when nothing is created, and a value the
	// person set on the container in between is kept and reported.
	expected, _ := s.ExpectedFor(beds.String("id"), FieldPriority)
	if result := s.PatchTask(beds.String("id"), FieldPriority, "C", expected, "", "2026-12-12"); !result.OK() {
		t.Fatalf("priority: %+v", result)
	}
	request.Selection = importer.Selection{Refs: []string{"1"}}
	only := importApply(t, s, request)
	if only.Status != MutationOK || !only.Changed() || len(only.Created) != 0 || len(only.Filled) != 1 ||
		strings.Join(only.Filled[0].Kept, ",") != "priority" {
		t.Fatalf("filling alone: %+v filled %+v", only.MutationResult, only.Filled)
	}
	if peek := s.PeekHistory(); peek.Undo == nil || *peek.Undo != "import: 1 filled in from Todoist CSV" {
		t.Fatalf("history label %v", *peek.Undo)
	}
	beds, _ = recordFor(t, s.org, "Plan the garden beds")
	if beds.String("priority") != "C" || beds.String("deadline") != "2027-03-14" {
		t.Fatalf("the person's priority was written over: %+v", beds)
	}
	lost := false
	for _, loss := range only.Proposal.Items[0].Losses {
		lost = lost || (loss.Field == "priority" && loss.Value == "A" && strings.Contains(loss.Reason, "priority C"))
	}
	if !lost {
		t.Fatalf("the file's priority is not reported as not applied: %+v", only.Proposal.Items[0].Losses)
	}
}
