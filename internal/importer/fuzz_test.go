package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// sound is the property every input must satisfy: the source is refused with
// a reason, or it yields a plan whose every selection builds a store the
// checker accepts. There is no third outcome, and no panic.
func sound(t testing.TB, source []byte, options Options) {
	t.Helper()
	plan, refusal := Preview(source, options, testEnv, Library{})
	if refusal != nil {
		if refusal.Code == "" || refusal.Message == "" {
			t.Fatalf("a refusal without a reason: %+v", refusal)
		}
		return
	}
	if plan.Proposal.Counts.Items == 0 || plan.Proposal.Token == "" {
		t.Fatalf("an accepted file with nothing in it: %+v", plan.Proposal.Counts)
	}
	// Whatever the file, each loss and warning has a code a client knows.
	losses, warnings := append([]Loss{}, plan.Proposal.FileLosses...), append([]Warning{}, plan.Proposal.Warnings...)
	for _, item := range plan.Proposal.Items {
		losses, warnings = append(losses, item.Losses...), append(warnings, item.Warnings...)
	}
	for _, loss := range losses {
		if !slices.Contains(LossCodes, loss.Code) {
			t.Fatalf("a loss without a known code: %+v", loss)
		}
	}
	for _, warning := range warnings {
		if !slices.Contains(WarningCodes, warning.Code) {
			t.Fatalf("a warning without a known code: %+v", warning)
		}
	}
	if counts := plan.Proposal.Counts; counts.Duplicates != counts.DuplicateTasks+counts.DuplicateProjects {
		t.Fatalf("the duplicate counts do not add up: %+v", counts)
	}
	// Every selection builds, the last item alone included: chosen without
	// its parents it either brings them or lands flat, and both are stores
	// the checker accepts.
	last := []string{plan.Proposal.Items[len(plan.Proposal.Items)-1].Ref}
	for index, selection := range []Selection{{}, {Duplicates: "keep"}, {Completed: "exclude"}, {Ancestors: "flat"},
		{Refs: last}, {Refs: last, Ancestors: "flat"}, {Refs: last, Completed: "exclude", Duplicates: "keep"}} {
		build, refusal := plan.Build(selection, nil, minter())
		if refusal != nil {
			t.Fatalf("preview accepted what build refuses: %+v", refusal)
		}
		if index == 0 && len(build.Created) != plan.Proposal.Counts.WillCreate {
			t.Fatalf("the preview promised %d records and the build made %d", plan.Proposal.Counts.WillCreate, len(build.Created))
		}
		// What a preview of the selection says is what the build does.
		previewed, refusal := Read(source, options, testEnv)
		if refusal != nil {
			t.Fatalf("a second read refused: %+v", refusal)
		}
		stated, refusal := previewed.Plan(Library{}, selection)
		if refusal != nil || stated.Proposal.Token != plan.Proposal.Token {
			t.Fatalf("a selection changed the plan or its token: %+v", refusal)
		}
		made := map[string]Created{}
		for _, created := range build.Created {
			made[created.Ref] = created
		}
		for _, item := range stated.Proposal.Items {
			created, wrote := made[item.Ref]
			switch item.Outcome.Action {
			case ActionSkip:
				if wrote {
					t.Fatalf("item %s was previewed as skipped and written", item.Ref)
				}
			case ActionCreate, ActionCarry:
				// Under is nil only for a root creation (an area or unfiled task).
				if !wrote || created.Carried != (item.Outcome.Action == ActionCarry) || created.Detached != item.Outcome.Detached ||
					(item.Outcome.Under == nil) != (created.ParentID == "") {
					t.Fatalf("item %s: previewed %+v, built %+v", item.Ref, item.Outcome, created)
				}
			default:
				t.Fatalf("item %s has no outcome", item.Ref)
			}
		}
		text, err := record.Dump(build.Records)
		if err != nil {
			t.Fatalf("unserializable record: %v", err)
		}
		if result := check.CheckText([]byte(text)); !result.OK() {
			t.Fatalf("the built store is invalid: %+v\n%.2000s", result.Errors, text)
		}
		if index == 0 {
			partThenRest(t, source, options, last, text)
		}
		for _, row := range build.Records {
			for _, key := range []string{"title", "body"} {
				for _, char := range row.String(key) {
					if unicode.IsControl(char) && !(key == "body" && char == '\n') {
						t.Fatalf("a control character reached the %s: %q", key, row.String(key))
					}
					if key == "title" && (Hidden(char) || lineBreak(char)) {
						t.Fatalf("a character that cannot be seen reached the title: %q", row.String(key))
					}
				}
			}
			for _, tag := range record.DecodeStrings(mustGet(row, "tags")) {
				// The On Hold marker is stored only for a Someday item (its own
				// tag "defer" is still dropped as reserved).
				if strings.IndexFunc(tag, func(char rune) bool { return unicode.IsControl(char) || unicode.IsSpace(char) || Hidden(char) }) >= 0 || tag == "" ||
					(tag == deferTag && !strings.Contains(string(source), `"someday":true`)) {
					t.Fatalf("a bad tag was stored: %q", tag)
				}
			}
		}
	}
}

// partThenRest is the property of an import made in two steps. The last item
// is imported alone, which brings its parents along as containers; then the
// whole file is. The second import must do what its preview says, build a
// store the checker accepts, and leave the same tasks and projects, field for
// field, as importing the whole file at once: nothing a container stood for
// may be left behind.
func partThenRest(t testing.TB, source []byte, options Options, last []string, atOnce string) {
	t.Helper()
	first, refusal := Preview(source, options, testEnv, Library{})
	if refusal != nil {
		t.Fatalf("a second read refused: %+v", refusal)
	}
	part, refusal := first.Build(Selection{Refs: last}, nil, minter())
	if refusal != nil {
		t.Fatalf("the part was refused: %+v", refusal)
	}
	text, _ := record.Dump(part.Records)
	lib := Library{Live: record.Parse([]byte(text)).Records, Revision: "s1.part"}
	plan, refusal := Preview(source, options, testEnv, lib)
	if refusal != nil {
		t.Fatalf("the whole file was refused after a part of it: %+v", refusal)
	}
	counter := 0
	rest, refusal := plan.Build(Selection{}, lib.Live, func() string {
		counter++
		return fmt.Sprintf("cccc%04x", counter)
	})
	if refusal != nil {
		t.Fatalf("preview accepted the rest and build refuses it: %+v", refusal)
	}
	filled, made := map[string]bool{}, map[string]bool{}
	for _, entry := range rest.Filled {
		filled[entry.Ref] = true
	}
	for _, entry := range rest.Created {
		made[entry.Ref] = true
	}
	titleCopies := false
	for _, item := range plan.Proposal.Items {
		writes := item.Outcome.Action == ActionCreate || item.Outcome.Action == ActionCarry
		if (item.Outcome.Action == ActionFill) != filled[item.Ref] || writes != made[item.Ref] {
			t.Fatalf("item %s: previewed %+v, filled %v, created %v", item.Ref, item.Outcome, filled[item.Ref], made[item.Ref])
		}
		if item.Outcome.Action == ActionFill && (item.Fills == nil || len(item.Fills.Kept) != 0) {
			t.Fatalf("item %s fills a container nobody touched and keeps something back: %+v", item.Ref, item.Fills)
		}
		// Two tasks of one title are two tasks in one file, but a task
		// whose title is already in the library under the same parent is a
		// likely copy. Importing one of the two first therefore leaves the
		// other out, as a stated duplicate; that is not this property.
		if item.Kind == "task" && item.Duplicate != nil && item.Duplicate.Of == "library" && item.Duplicate.Reason == "title" {
			titleCopies = true
		}
	}
	whole, err := record.Dump(rest.Records)
	if err != nil {
		t.Fatalf("unserializable record: %v", err)
	}
	if result := check.CheckText([]byte(whole)); !result.OK() {
		t.Fatalf("part and then the rest is an invalid store: %+v\n%.2000s", result.Errors, whole)
	}
	for _, row := range rest.Records {
		first, _, _ := strings.Cut(row.String("body"), "\n")
		if match := sourceMarker.FindStringSubmatch(first); !titleCopies && ((match != nil && match[2] != "") || projectContainer(row) != "") {
			t.Fatalf("a container was left unfilled by an import of the whole file:\n%.2000s", whole)
		}
	}
	if !titleCopies && substance(whole) != substance(atOnce) {
		t.Fatalf("part and then the rest differs from the whole.\npart, rest:\n%.3000s\nat once:\n%.3000s", substance(whole), substance(atOnce))
	}
}

var hostileSources = []struct{ format, source string }{
	{FormatText, "- [ ] \x1b[31mred\x1b[0m \x00 nul \t tab\n"},
	{FormatText, "- [ ] \u202eright to left\u202c and \ufeff a stray mark\n"},
	{FormatText, "- [ ] " + strings.Repeat("long ", 20000) + "\n"},
	{FormatText, "- [ ] a @due(0000-01-01) @defer(9999-12-31 25:99) @done(not a date) @tags(,,defer,@,#x, a b ,)\n"},
	{FormatText, "- [ ] a @repeat-rule(FREQ=YEARLY;INTERVAL=999999999) @due(9999-12-31)\n"},
	{FormatText, "- [ ] a @repeat-rule(FREQ=MONTHLY;BYMONTHDAY=31) @due(2027-02-28)\n"},
	{FormatText, "- [ ] a @repeat-rule(FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30) @due(2027-02-28)\n"},
	{FormatText, "Project:\n\tProject:\n\t\tProject:\n\t\t\t- task\n:\n::\n-\n- \n#\n# \n"},
	{FormatText, "- [x] done\n  - [ ] open under done\n    - [x] done under open @done(2030-01-01)\n"},
	{FormatText, "\t\t\t- starts deep\n- then shallow\n \t - mixed\n"},
	{FormatTodoist, "TYPE,CONTENT,PRIORITY,INDENT,DATE,DATE_LANG,TIMEZONE,DEADLINE\ntask,\"multi\nline @a @defer @@ @\",9,1,every 0 days,en,Not/AZone,31/31/2027\n"},
	{FormatTodoist, "TYPE,CONTENT,INDENT,DATE\nnote,orphan,,\nsection,,,\ntask,,7,every 29 feb\ntask,x,2,every 31st at 25:00\nmeta,,,\nweird,row,,\n"},
	{FormatTodoist, "TYPE,CONTENT,DATE,DATE,TYPE\ntask,dup columns,2027-01-01,2028-01-01,note\n"},
	{FormatTodoist, "type,content,date\nTASK,lowercase header,every day starting 0001-01-01 ending 0001-01-02 for 3 weeks at noon\n"},
	{FormatCSV, "Title,Due,Start,Done,Priority,Tags,URL,ID\n,,,,,,,\n\"a\nb\",00/00/0000,99999-01-01,2027-13-45,-1,\"defer;defer|x\",javascript:alert(1),\n"},
	{FormatCSV, "title\n" + strings.Repeat("x\n", 50)},
	{FormatCSV, "Title;Title;Title\na;b;c\n"},
	{FormatICS, "BEGIN:VCALENDAR\nBEGIN:VTODO\nEND:VTODO\nBEGIN:VTODO\nUID:a\nRELATED-TO:a\nSUMMARY:self\nDUE:99999999T999999Z\nDTSTART;TZID=\"a:b\":20270101T000000\nRRULE:FREQ=DAILY;COUNT=1\nRRULE:FREQ=WEEKLY\nCOMPLETED:x\nPRIORITY:x\nEND:VTODO\nEND:VCALENDAR\n"},
	{FormatICS, "BEGIN:VTODO\nUID:a\nRELATED-TO:b\nEND:VTODO\nBEGIN:VTODO\nUID:b\nRELATED-TO:c\nEND:VTODO\nBEGIN:VTODO\nUID:c\nRELATED-TO:a\nSUMMARY:loop\\n\\,\\;\\\\\nEND:VTODO\n"},
	{FormatICS, "BEGIN:VTODO\nSUMMARY:gap\nDUE;TZID=Europe/London:20270328T013000\nDTSTART:20270328T0130\nCOMPLETED:20270101\nSTATUS:CANCELLED\nSTATUS:COMPLETED\nEND:VTODO\n"},
	{FormatJSON, `{"format":"tasks-import/1","items":[{"title":"\u0000\u001b[0m\n\ttitle","notes":"\u0000","tags":["defer","@","","a b"," x "],"url":"file:///etc/passwd","links":[{"url":"https://example.com","label":"\n"},{"url":"https://example.com"}],"due":{"date":"0001-01-01","time":"00:00","timezone":"UTC"},"start":{"date":"9999-12-31"},"recurrence":[{"frequency":"yearly","interval":1000000}],"completed":true,"completed_at":"0001-01-01T00:00:00Z","alarms":[{"offset_seconds":0}],"checklist":[{"title":"c","completed":true}]}]}`},
	{FormatJSON, `{"format":"tasks-import/1","items":[{"title":"a","list":"L"},{"title":"b","list":" l "},{"kind":"project","title":"L","children":[{"kind":"project","title":"L","children":[]}]}]}`},
	{FormatJSON, `{"format":"tasks-import/1","items":[{"title":"gap","due":{"date":"2027-03-28","time":"01:30","timezone":"Europe/London"},"recurrence":[{"frequency":"monthly","days_of_month":[31]},{"frequency":"daily"}]}]}`},
}

func TestHostileInputIsRefusedOrBuildsAValidStore(t *testing.T) {
	for index, test := range hostileSources {
		sound(t, []byte(test.source), Options{Format: test.format})
		if t.Failed() {
			t.Fatalf("case %d (%s)", index, test.format)
		}
	}
}

// FuzzPreview feeds arbitrary bytes to every format. Run it with
// `go test ./internal/importer -fuzz FuzzPreview -fuzztime 60s`.
func FuzzPreview(f *testing.F) {
	names, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "import", "*"))
	for _, name := range names {
		if raw, err := os.ReadFile(name); err == nil && !strings.HasSuffix(name, ".md") {
			for format := range Formats {
				f.Add(raw, uint8(format))
			}
		}
	}
	for _, test := range hostileSources {
		f.Add([]byte(test.source), uint8(len(Formats)))
	}
	f.Fuzz(func(t *testing.T, source []byte, choice uint8) {
		if len(source) > 1<<16 {
			return
		}
		format := ""
		if index := int(choice) % (len(Formats) + 1); index < len(Formats) {
			format = Formats[index]
		}
		sound(t, source, Options{Format: format})
	})
}

func mustGet(row record.Record, key string) []byte {
	raw, _ := row.Get(key)
	return raw
}
