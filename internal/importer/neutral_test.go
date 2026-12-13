package importer

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A host application shows a loss or a warning as the engine worded it, on a
// phone, a tablet, a desktop and the web. So the sentence is about the file
// and what the import does with it: it names no application ("Tasks has no
// duration field") and promises nothing about the one showing it ("Tasks does
// not send reminders", which is untrue of an app that does). And every loss
// and warning has a code that stays put when the sentence changes, so a host
// can say it in its own words. This reads every sentence the fixtures and the
// hostile inputs produce, and every string the package holds.
func TestLossesAndWarningsHaveCodesAndNameNoApplication(t *testing.T) {
	lossCodes, warningCodes := map[string]bool{}, map[string]bool{}
	for _, code := range LossCodes {
		lossCodes[code] = true
	}
	for _, code := range WarningCodes {
		warningCodes[code] = true
	}
	neutral := func(where, sentence string) {
		t.Helper()
		for _, word := range []string{"Tasks", "this app", "the app "} {
			if strings.Contains(sentence, word) {
				t.Errorf("%s names an application (%q): %s", where, word, sentence)
			}
		}
	}
	seenLoss, seenWarning := map[string]bool{}, map[string]bool{}
	check := func(where string, proposal Proposal) {
		t.Helper()
		losses, warnings := append([]Loss{}, proposal.FileLosses...), append([]Warning{}, proposal.Warnings...)
		for _, item := range proposal.Items {
			losses, warnings = append(losses, item.Losses...), append(warnings, item.Warnings...)
		}
		for _, loss := range losses {
			if !lossCodes[loss.Code] {
				t.Errorf("%s: a loss with the code %q, which is not a loss code: %+v", where, loss.Code, loss)
			}
			seenLoss[loss.Code] = true
			neutral(where, loss.Reason)
		}
		for _, warning := range warnings {
			if !warningCodes[warning.Code] {
				t.Errorf("%s: a warning with the code %q, which is not a warning code: %+v", where, warning.Code, warning)
			}
			seenWarning[warning.Code] = true
			neutral(where, warning.Message)
		}
		for _, summary := range proposal.Losses {
			for _, reason := range summary.Reasons {
				if !lossCodes[reason.Code] {
					t.Errorf("%s: the summary of %s has a reason with no code: %+v", where, summary.Field, reason)
				}
			}
		}
		for _, note := range proposal.Mapping {
			neutral(where+" mapping", note.Rule)
		}
	}
	names, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "import", "*"))
	for _, name := range names {
		if strings.HasSuffix(name, ".md") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		options := Options{}
		if strings.HasSuffix(name, ".txt") {
			options.Format = FormatText
		}
		check(filepath.Base(name), mustPreview(t, raw, options, Library{}).Proposal)
	}
	for index, test := range hostileSources {
		if plan, refusal := Preview([]byte(test.source), Options{Format: test.format}, testEnv, Library{}); refusal == nil {
			check("hostile source "+strconv.Itoa(index), plan.Proposal)
		} else {
			neutral("refusal", refusal.Message)
		}
	}
	// The two sentences the screens' builder reported, by code.
	alarm := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"A","alarms":[{"offset_seconds":-600}]}]}`), Options{}, Library{}).Proposal.Items[0].Losses[0]
	if alarm.Code != LostAlarm || alarm.Reason != "alarms are not imported; set a reminder after importing" {
		t.Fatalf("alarm: %+v", alarm)
	}
	duration := mustPreview(t, []byte("- A @estimate(2h)\n"), Options{}, Library{}).Proposal
	if loss := duration.Items[0].Losses[0]; loss.Code != LostDuration || loss.Reason != "duration is not imported" ||
		duration.Losses[0].Reasons[0].Code != LostDuration {
		t.Fatalf("duration: %+v", loss)
	}
	if len(seenLoss) < 15 || len(seenWarning) < 8 {
		t.Fatalf("the inputs reached only %d loss codes and %d warning codes", len(seenLoss), len(seenWarning))
	}

	// No string of the package names the engine, whether or not an input
	// here reaches it. That includes the label of a format, which a host
	// shows in its undo history ("import: 3 tasks from interchange JSON").
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := goparser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(found ast.Node) bool {
			if _, tag := found.(*ast.Field); tag {
				return true
			}
			if literal, isText := found.(*ast.BasicLit); isText && literal.Kind == token.STRING &&
				strings.Contains(literal.Value, "Tasks") {
				t.Errorf("%s holds a sentence that names the engine: %s", name, literal.Value)
			}
			return true
		})
	}

	// The codes are a contract, so each is in the format document and in
	// the OpenAPI schema clients are generated from.
	for file, wanted := range map[string]func(code string) string{
		filepath.Join("..", "..", "docs", "import-format.md"):    func(code string) string { return "| `" + code + "` |" },
		filepath.Join("..", "..", "docs", "api", "openapi.yaml"): func(code string) string { return "- " + code + "\n" },
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range append(append([]string{}, LossCodes...), WarningCodes...) {
			if !strings.Contains(string(raw), wanted(code)) {
				t.Errorf("%s does not list the code %s", file, code)
			}
		}
	}
}

// A reminder may have no title, and the stores an interchange document is
// made from allow that. Such an item is imported as "Untitled" with the
// warning every other format gives one, and what is under it stays under it.
// Only an item with nothing in it at all is left out, counted and reported
// once for the file under its own code, so "untitled" means one thing.
func TestAnUntitledInterchangeItemIsImportedAndAnEmptyOneIsSkipped(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[
		{"title":"Kept"},
		{"title":"","due":{"date":"2027-01-05"}},
		{"title":"  ","children":[{"title":"Under it"},{"title":"And this","checklist":[{"title":"x"}]}]},
		{"notes":"only notes, and no title member at all"},
		{},
		{"title":" ","id":"r-9","kind":"task","list":"Errands","completed":true,"completed_at":"2026-11-02","created_at":"2026-11-01T08:00:00Z","modified_at":"2026-11-02T08:00:00Z","priority":0,"flagged":false,"tags":[],"notes":" "},
		{"title":"Parent","children":[{"title":""},{"title":"Child"}],"checklist":[{"title":" "},{"title":"Step"}]},
		{"children":[{},{"checklist":[{"title":""}]}]},
		{"checklist":[{"title":"Only a step"}]},
		{"kind":"project","title":"","children":[{"title":"Filed"}]}]}`)
	proposal := mustPreview(t, source, Options{}, Library{}).Proposal
	type row struct {
		title    string
		depth    int
		untitled bool
	}
	got := []row{}
	for _, item := range proposal.Items {
		named := false
		for _, warning := range item.Warnings {
			if warning.Code == WarnEmptyItemSkipped {
				t.Fatalf("%s carries the file's warning: %+v", item.Ref, warning)
			}
			if warning.Code == WarnUntitled {
				if named || warning.Field != "title" || warning.Message != `the source has no title for this item; it is imported as "Untitled"` {
					t.Fatalf("%s: %+v", item.Ref, item.Warnings)
				}
				named = true
			}
		}
		got = append(got, row{item.Title, item.Depth, named})
	}
	want := []row{
		{"Kept", 1, false},
		{"Untitled", 1, true},
		// Checklist entries are the task's own checklist now (ADR 0018), not items.
		{"Untitled", 1, true}, {"Under it", 2, false}, {"And this", 2, false},
		{"Untitled", 1, true},
		{"Parent", 1, false}, {"Child", 2, false},
		{"Untitled", 1, true},
		{"Untitled", 0, true}, {"Filed", 1, false}, // a project is at depth 0
	}
	if len(got) != len(want) {
		t.Fatalf("items: %+v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("item %d is %+v, want %+v", index, got[index], want[index])
		}
	}
	dated, noted, project := proposal.Items[1], proposal.Items[5], proposal.Items[9]
	if when(dated.Deadline) != "2027-01-05" || noted.Notes != "only notes, and no title member at all" || project.Kind != "project" {
		t.Fatalf("what the untitled items keep: %+v %+v %+v", dated.Deadline, noted.Notes, project.Kind)
	}
	// Two untitled items are two tasks: neither is the other's duplicate.
	for _, item := range proposal.Items {
		if item.Duplicate != nil {
			t.Errorf("%s (%s) is called a duplicate: %+v", item.Ref, item.Title, item.Duplicate)
		}
	}
	// The empty ones: a bare object, one that carries only what describes an
	// item, a blank child, a blank checklist entry, and an item that holds
	// nothing but those. They are named once, the first five by path.
	if len(proposal.Warnings) != 1 {
		t.Fatalf("warnings: %+v", proposal.Warnings)
	}
	warning := proposal.Warnings[0]
	if warning.Code != WarnEmptyItemSkipped || warning.Value != "8" || warning.Field != "" ||
		warning.Message != "8 items have nothing in them and are not imported: items[4], items[5], items[6].children[0], items[6].checklist[0], items[7].children[0] and 3 more" {
		t.Fatalf("warning: %+v", warning)
	}
	if counts := proposal.Counts; counts.UntitledSkipped != 8 || counts.Items != len(want) || counts.Warnings != 1+5 {
		t.Fatalf("counts %+v", counts)
	}
	one := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"A"},{"id":"x"}]}`), Options{}, Library{}).Proposal
	if len(one.Warnings) != 1 || one.Warnings[0].Message != "1 item has nothing in it and is not imported: items[1]" || one.Counts.UntitledSkipped != 1 {
		t.Fatalf("one empty item: %+v %+v", one.Warnings, one.Counts)
	}
	// A file that leaves nothing out says nothing was.
	if kept := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"","flagged":true}]}`), Options{}, Library{}).Proposal; kept.Counts.UntitledSkipped != 0 || len(kept.Warnings) != 0 {
		t.Fatalf("counts %+v, warnings %+v", kept.Counts, kept.Warnings)
	}
	// Each thing an item can hold keeps it, on its own.
	for _, member := range []string{`"notes":"n"`, `"url":"https://example.com/"`, `"links":[{"url":"https://example.com/"}]`, `"priority":5`, `"flagged":true`,
		`"tags":["home"]`, `"start":{"date":"2027-01-05"}`, `"due":{"date":"2027-01-05"}`, `"location":"Shed"`,
		`"recurrence":[{"frequency":"daily"}]`, `"alarms":[{"offset_seconds":-600}]`, `"checklist":[{"title":"Step"}]`, `"children":[{"title":"Child"}]`} {
		only := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{`+member+`}]}`), Options{}, Library{}).Proposal
		if only.Items[0].Title != "Untitled" || only.Counts.UntitledSkipped != 0 || len(only.Warnings) != 0 {
			t.Errorf("an item with only %s: %+v, warnings %+v", member, only.Items[0], only.Warnings)
		}
	}
	sound(t, source, Options{})
}

// The proposal says tasks go to the Inbox, and a task with a date filed
// there is TODO, not an Inbox item: it shows by its date. So each outcome
// states the state the task ends in and whether it is dated, and the counts
// say how many of the tasks written show in the Inbox and how many by date,
// for the selection that was previewed.
func TestTheProposalSaysWhereEachTaskShows(t *testing.T) {
	source := []byte("- Undated\n- Dated @due(2027-01-15)\n- Started @defer(2027-01-10)\n- [x] Finished @due(2027-01-01) @done(2026-12-01)\n- Parent @due(2027-02-01)\n  - Child\n")
	lib := libraryOf(t, libraryFixture)
	shows := func(proposal Proposal) string {
		out := []string{}
		for _, item := range proposal.Items {
			out = append(out, item.Title+"="+text(item.Outcome.State)+map[bool]string{true: "+date", false: ""}[item.Outcome.Dated])
		}
		return strings.Join(out, " ")
	}
	whole := planned(t, source, Options{}, lib, Selection{}).Proposal
	if got := shows(whole); got != "Undated=INBOX Dated=TODO+date Started=TODO+date Finished=DONE Parent=TODO+date Child=TODO" {
		t.Fatalf("outcomes: %s", got)
	}
	if counts := whole.Counts; counts.WillShowInInbox != 1 || counts.WillShowByDate != 3 || counts.WillCreate != 6 {
		t.Fatalf("counts %+v", counts)
	}
	// A carried parent is written without its date, so it is an Inbox item.
	part := planned(t, source, Options{}, lib, Selection{Refs: []string{"6"}}).Proposal
	if got := shows(part); got != "Undated= Dated= Started= Finished= Parent=INBOX Child=TODO" ||
		part.Counts.WillShowInInbox != 1 || part.Counts.WillShowByDate != 0 {
		t.Fatalf("carried: %s %+v", got, part.Counts)
	}
	// Filling it in gives it the date, and it leaves the Inbox.
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"6"}})
	rest := planned(t, source, Options{}, libraryOf(t, partly), Selection{Refs: []string{"5"}}).Proposal
	if got := shows(rest); !strings.Contains(got, "Parent=TODO+date") || rest.Counts.WillShowInInbox != 0 || rest.Counts.WillShowByDate != 1 {
		t.Fatalf("filled: %s %+v", got, rest.Counts)
	}
}

// A project that matches an existing one is a likely duplicate too, so a
// file of ten tasks could report eleven duplicates. The total stays, and
// tasks and projects are counted apart.
func TestDuplicatesAreCountedByKind(t *testing.T) {
	source := []byte("Garden Shed:\n\t- Clear out the shed\n\t- Paint the door\nNew project:\n\t- One\n- Post the parcel\n- Something new\n")
	counts := mustPreview(t, source, Options{Format: FormatText}, libraryOf(t, libraryFixture)).Proposal.Counts
	if counts.Duplicates != 3 || counts.DuplicateTasks != 2 || counts.DuplicateProjects != 1 ||
		counts.DuplicatesInLibrary != 3 || counts.DuplicatesInFile != 0 || counts.Tasks != 5 || counts.Projects != 2 {
		t.Fatalf("counts %+v", counts)
	}
}

// The engine reads UTF-8 and converts nothing. A source in UTF-16 is refused
// with a sentence that says what it is, so the person, or the client that
// may convert it, knows what to do; any other bytes get the general one.
func TestAUTF16SourceIsToldWhatItIs(t *testing.T) {
	for _, mark := range []string{"\xff\xfe", "\xfe\xff"} {
		_, refusal := Preview([]byte(mark+"-\x00 \x00a\x00\n\x00"), Options{}, testEnv, Library{})
		if refusal == nil || refusal.Code != RefusalMalformed || !strings.Contains(refusal.Message, "UTF-16") || !strings.Contains(refusal.Message, "Convert it to UTF-8") {
			t.Fatalf("a UTF-16 source: %+v", refusal)
		}
	}
	if _, refusal := Preview([]byte("- a \xc3\x28\n"), Options{}, testEnv, Library{}); refusal == nil || strings.Contains(refusal.Message, "UTF-16") || !strings.Contains(refusal.Message, "not valid UTF-8") {
		t.Fatalf("other bytes: %+v", refusal)
	}
	// A UTF-8 byte order mark is not a fault and is not part of the text.
	if plan := mustPreview(t, []byte("\xef\xbb\xbf- a\n"), Options{}, Library{}); plan.Proposal.Items[0].Title != "a" {
		t.Fatalf("a UTF-8 mark: %+v", plan.Proposal.Items[0])
	}
}
