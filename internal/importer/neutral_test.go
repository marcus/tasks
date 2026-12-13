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
// made from allow that. One such item used to refuse the whole document. It
// is now left out, with everything under it, reported with the warning code
// for an untitled item and counted, and a document that is wrong is still
// refused, on an untitled item as on any other.
func TestAnUntitledInterchangeItemIsSkippedAndCounted(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[
		{"title":"Kept"},
		{"title":"","notes":"a reminder with no title","due":{"date":"2027-01-05"}},
		{"notes":"no title member at all"},
		{"title":"  ","children":[{"title":"Under it"},{"title":"And this","checklist":[{"title":"x"}]}]},
		{"title":"Parent","children":[{"title":""},{"title":"Child"}],"checklist":[{"title":" "},{"title":"Step"}]}]}`)
	proposal := mustPreview(t, source, Options{}, Library{}).Proposal
	titles := []string{}
	for _, item := range proposal.Items {
		titles = append(titles, item.Title)
	}
	if got := strings.Join(titles, ","); got != "Kept,Parent,Step,Child" {
		t.Fatalf("items: %s", got)
	}
	want := []string{
		"items[1] has no title and is not imported",
		"items[2] has no title and is not imported",
		"items[3] has no title and is not imported, and neither are the 3 items under it",
		"items[4].children[0] has no title and is not imported",
		"items[4].checklist[0] has no title and is not imported",
	}
	got := map[string]bool{}
	for _, warning := range proposal.Warnings {
		if warning.Code != WarnUntitled || warning.Field != "title" || !strings.HasPrefix(warning.Message, warning.Value+" ") {
			t.Fatalf("warning: %+v", warning)
		}
		got[warning.Message] = true
	}
	for _, message := range want {
		if !got[message] {
			t.Errorf("no warning %q in %+v", message, proposal.Warnings)
		}
	}
	if counts := proposal.Counts; len(proposal.Warnings) != len(want) || counts.UntitledSkipped != 8 || counts.Items != 4 || counts.Warnings != len(want) {
		t.Fatalf("counts %+v", counts)
	}
	// A file that leaves nothing out says nothing was.
	if counts := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"A"}]}`), Options{}, Library{}).Proposal.Counts; counts.UntitledSkipped != 0 {
		t.Fatalf("counts %+v", counts)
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
