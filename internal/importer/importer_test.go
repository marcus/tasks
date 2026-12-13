package importer

import (
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/temporal"
)

// Every test reads the reader's day as Saturday 12 December 2026 in London.
var testEnv = Environment{Today: temporal.Date{Year: 2026, Month: 12, Day: 12}, Timezone: "Europe/London", MaxDepth: 4}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "import", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustPreview(t *testing.T, source []byte, options Options, lib Library) *Plan {
	t.Helper()
	plan, refusal := Preview(source, options, testEnv, lib)
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	return plan
}

func when(value *When) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(value.Date + " " + value.Time + " " + value.Timezone)
}

func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// line is one proposal item in a form a table can state:
// ref<parent kind state priority "title" tags | start | deadline | repeat | closed
func line(item Item) string {
	repeat := ""
	if item.Recurrence != nil {
		repeat = item.Recurrence.Rule + " " + strings.Join(item.Recurrence.Next, ",")
	}
	fields := []string{
		item.Ref + "<" + text(item.ParentRef), item.Kind, text(item.State), text(item.Priority),
		`"` + item.Title + `"`, strings.Join(item.Tags, ","),
	}
	checklist := ""
	if len(item.Checklist) > 0 {
		checklist = " " + string(item.Checklist)
	}
	return strings.Join(fields, " ") + " | " + when(item.Scheduled) + " | " + when(item.Deadline) + " | " + repeat + " | " + text(item.Closed) + checklist
}

func TestFixturesMapEveryField(t *testing.T) {
	cases := []struct {
		file, format string
		detected     bool
		items        []string
	}{
		{"todoist-project.csv", FormatTodoist, true, []string{
			`1< task TODO A "Plan the garden beds" outdoors,spring |  | 2027-03-14 |  | `,
			`2<1 task TODO  "Measure the plot"  |  |  |  | `,
			`3<1 task TODO B "Order seeds"  | 2027-03-15 09:30 Europe/London | 2027-03-20 |  | `,
			`4< project   "Weekly chores"  |  |  |  | `,
			`5<4 task TODO C "Water the tomatoes"  |  | 2026-12-14 08:00 Europe/London | w:mon 2026-12-21,2026-12-28,2027-01-04 | `,
			`6<4 task TODO  "Turn the compost"  |  | 2026-12-12 | ++2w 2026-12-26,2027-01-09,2027-01-23 | `,
			`7<4 task TODO  "Clean the tools"  |  | 2026-12-12 | .+3m 2027-03-12,2027-06-12,2027-09-12 | `,
			`8<4 task TODO  "Check the greenhouse vents"  |  | 2027-01-15 | m:3fri 2027-02-19,2027-03-19,2027-04-16 | `,
			`9<4 task TODO  "Sharpen the mower blade"  |  |  |  | `,
			`10<4 task TODO  "Bestelle neue Handschuhe"  |  |  |  | `,
			`11<4 task TODO  "Turn the compost"  |  |  |  | `,
		}},
		{"reminders.json", FormatJSON, true, []string{
			`1< project   "Errands"  |  |  |  | `,
			`2<1 task TODO A "Renew the library card" town,paper-work | 2027-01-05 | 2027-01-12 17:00 Europe/London |  | `,
			`3<1 task TODO B "Pay the water bill"  |  | 2027-01-31 | m:last 2027-02-28,2027-03-31,2027-04-30 | `,
			`4< project   "Health"  |  |  |  | `,
			`5<4 task TODO  "Stretch"  |  | 2027-01-04 07:30 | 2w:mon,thu 2027-01-07,2027-01-18,2027-01-21 | `,
			`6<4 task DONE  "Book the dentist"  |  |  |  | 2026-11-30`,
			`7< task INBOX  "Pack for the trip"  |  |  |  |  [{"title":"Passport","done":true},{"title":"Chargers"}]`,
			`8<7 task TODO  "Buy travel adapters"  |  | 2027-02-01 |  | `,
			`9< project   "House"  |  |  |  | `,
			`10<9 task TODO C "Fix the gate latch"  |  |  |  | `,
			`11<9 task TODO  "Bleed the radiators"  |  | 2027-10-01 | y:10:1sat 2027-10-02,2028-10-07,2029-10-06 | `,
		}},
		{"todos.ics", FormatICS, true, []string{
			`1< task TODO A "Prepare the quarterly report" work,finance | 2027-01-04 | 2027-01-15 17:00 America/New_York | 3m:15 2027-04-15,2027-07-15,2027-10-15 | `,
			`2<1 task TODO B "Collect the figures"  |  | 2027-01-10 12:00 UTC |  | `,
			`3< task DONE  "File last year's receipts and a title long enough that the line has to be folded across two lines"  |  |  |  | 2026-11-28`,
			`4< task TODO  "Stand-up notes"  |  | 2027-01-05 09:00 | w:mon,tue,wed,thu,fri 2027-01-06,2027-01-07,2027-01-08 | `,
			`5< task CANCELLED  "Cancel the old subscription"  |  | 2027-01-07 10:00 |  | 2026-12-12`,
		}},
		{"generic.csv", FormatCSV, true, []string{
			`1< project   "Travel"  |  |  |  | `,
			`2<1 task TODO A "Book flights" travel,money |  | 2027-03-04 |  | `,
			`3<1 task TODO A "Renew passport" paperwork | 2027-01-10 | 2027-02-01 |  | `,
			`4<1 task DONE  "Buy a guidebook"  |  |  |  | 2026-11-15`,
			`5< task INBOX C "Water the plants" home |  |  |  | `,
		}},
		{"checklist.md", FormatText, true, []string{
			`1< project   "Kitchen refit"  |  |  |  | `,
			`2<1 task TODO  "Choose the worktop"  |  |  |  | `,
			`3<2 task DONE  "Collect samples"  |  |  |  | 2026-12-12`,
			`4<2 task TODO  "Compare prices"  |  |  |  | `,
			`5<1 task TODO  "Book the fitter @home"  |  |  |  | `,
			`6<1 project   "Later"  |  |  |  | `,
			`7<6 task TODO  "Paint the walls"  |  |  |  | `,
		}},
		{"outline.taskpaper", FormatText, true, []string{
			`1< project   "Garden shed"  |  |  |  | `,
			`2<1 task TODO  "Clear out the shed" garden,weekend |  | 2027-04-19 17:00 |  | `,
			`3<2 task DONE  "Sort the tools"  |  |  |  | 2026-11-30`,
			`4<1 task TODO  "Oil the hinges"  | 2027-03-01 |  | .+6m 2027-06-12,2027-12-12,2028-06-12 | `,
			`5<1 task TODO  "Check the roof felt"  |  | 2027-05-01 |  | `,
		}},
		{"plain.txt", FormatText, false, []string{
			`1< task INBOX  "Buy stamps"  |  |  |  | `,
			`2< task INBOX  "Post the parcel"  |  |  |  | `,
			`3<2 task TODO  "Weigh it first"  |  |  |  | `,
			`4< task INBOX  "Return the library books"  |  |  |  | `,
		}},
	}
	for _, test := range cases {
		t.Run(test.file, func(t *testing.T) {
			options := Options{}
			if !test.detected {
				options.Format = test.format
			}
			plan := mustPreview(t, fixture(t, test.file), options, Library{})
			proposal := plan.Proposal
			if proposal.Format != test.format || proposal.FormatDetected != test.detected {
				t.Fatalf("format %q detected %v", proposal.Format, proposal.FormatDetected)
			}
			got := []string{}
			for _, item := range proposal.Items {
				got = append(got, line(item))
			}
			if strings.Join(got, "\n") != strings.Join(test.items, "\n") {
				t.Fatalf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.items, "\n"))
			}
			if proposal.Counts.Items != len(test.items) || proposal.Counts.WillCreate == 0 || len(proposal.Mapping) == 0 {
				t.Fatalf("counts %+v", proposal.Counts)
			}
			// Every stored repeat is one the engine's own parser accepts as is.
			for _, item := range proposal.Items {
				if item.Recurrence != nil && (!recur.Cookie(item.Recurrence.Rule) || recur.Parse(item.Recurrence.Rule, "").Canonical != item.Recurrence.Rule) {
					t.Errorf("%s: repeat %q does not round-trip", item.Title, item.Recurrence.Rule)
				}
			}
			// The records an apply would write are a valid store.
			counter := 0
			build, refusal := plan.Build(Selection{}, nil, func() string {
				counter++
				return "aaaa" + strings.Repeat("0", 4-len(itoa(counter))) + itoa(counter)
			})
			if refusal != nil {
				t.Fatalf("build: %+v", refusal)
			}
			dumped, err := record.Dump(build.Records)
			if err != nil {
				t.Fatal(err)
			}
			if result := check.CheckText([]byte(dumped)); !result.OK() {
				t.Fatalf("built store is invalid: %+v\n%s", result.Errors, dumped)
			}
		})
	}
}

func itoa(value int) string {
	const digits = "0123456789abcdef"
	if value < 16 {
		return digits[value : value+1]
	}
	return itoa(value/16) + digits[value%16:value%16+1]
}

// lossLine is one loss as "field=value (kind)".
func lossLines(losses []Loss) string {
	out := []string{}
	for _, loss := range losses {
		out = append(out, loss.Field+"="+loss.Value+" ("+loss.Kind+")")
	}
	return strings.Join(out, "; ")
}

func TestLossesNameTheFieldAndKeepTheOriginalValue(t *testing.T) {
	cases := []struct {
		file, format, title, losses string
	}{
		{"todoist-project.csv", "", "Plan the garden beds", "AUTHOR=Sample User (1000001) (dropped); note=Ask at the nursery about soil. (changed)"},
		{"todoist-project.csv", "", "Measure the plot", "AUTHOR=Sample User (1000001) (dropped); DURATION=30 minute (dropped)"},
		{"todoist-project.csv", "", "Order seeds", "AUTHOR=Sample User (1000001) (dropped); RESPONSIBLE=Second Person (1000002) (dropped)"},
		{"todoist-project.csv", "", "Sharpen the mower blade", "DATE=every morning (dropped); AUTHOR=Sample User (1000001) (dropped)"},
		{"todoist-project.csv", "", "Bestelle neue Handschuhe", "DATE=jeden Montag (dropped); AUTHOR=Sample User (1000001) (dropped)"},
		{"reminders.json", "", "Renew the library card", "created_at=2026-11-20T08:15:00Z (dropped); tags=paper work (changed); alarm=15m0s before (dropped); alarm=arriving at Sample Library (dropped)"},
		{"reminders.json", "", "Stretch", "recurrence end=after 10 times (dropped)"},
		{"reminders.json", "", "Book the dentist", "flagged=true (dropped)"},
		{"reminders.json", "", "Pack for the trip", "url=x-sample-app://item/42 (changed); location=Hall cupboard (changed)"},
		{"reminders.json", "", "Buy travel adapters", "recurrence=FREQ=YEARLY;weeks_of_year=5 (dropped)"},
		{"todos.ics", "", "Prepare the quarterly report", "CREATED=20261120T081500Z (dropped); STATUS=IN-PROCESS (changed); VALARM=1 alarm(s) (dropped); " +
			"RRULE anchor=DTSTART 2027-01-04 and deadline 2027-01-15: deadlines 2027-01-26, 2027-04-26, 2027-07-26 counted from DTSTART, 2027-04-15, 2027-07-15, 2027-10-15 once imported (changed)"},
		{"todos.ics", "", "Collect the figures", "LOCATION=Finance office (changed)"},
		{"generic.csv", "", "Book flights", "Effort=2h (dropped)"},
		{"generic.csv", "", "Water the plants", "Due Date=every week (dropped)"},
		{"outline.taskpaper", "", "Sort the tools", "@estimate=2h (dropped)"},
		{"outline.taskpaper", "", "Oil the hinges", "@flagged=true (dropped)"},
		{"outline.taskpaper", "", "Check the roof felt", "@repeat-rule=FREQ=YEARLY;BYWEEKNO=20 (dropped)"},
	}
	for _, test := range cases {
		t.Run(test.file+"/"+test.title, func(t *testing.T) {
			plan := mustPreview(t, fixture(t, test.file), Options{Format: test.format}, Library{})
			for _, item := range plan.Proposal.Items {
				if item.Title != test.title {
					continue
				}
				for _, loss := range item.Losses {
					if loss.Reason == "" {
						t.Errorf("loss %q has no reason", loss.Field)
					}
				}
				if got := lossLines(item.Losses); got != test.losses {
					t.Fatalf("losses:\n %s\nwant:\n %s", got, test.losses)
				}
				return
			}
			t.Fatalf("no item titled %q", test.title)
		})
	}
}

func TestAggregateLossesAndWarnings(t *testing.T) {
	proposal := mustPreview(t, fixture(t, "todoist-project.csv"), Options{}, Library{}).Proposal
	got := []string{}
	for _, loss := range proposal.Losses {
		got = append(got, loss.Field+"×"+itoa(loss.Count)+" "+loss.Kind)
	}
	want := "meta×1 dropped; AUTHOR×a dropped; note×1 changed; DURATION×1 dropped; RESPONSIBLE×1 dropped; DATE×2 dropped"
	if strings.Join(got, "; ") != want {
		t.Fatalf("aggregate losses: %s", strings.Join(got, "; "))
	}
	if proposal.Counts.Losses != 16 || proposal.Counts.ItemsWithLosses != 10 || len(proposal.FileLosses) != 1 {
		t.Fatalf("counts %+v file %+v", proposal.Counts, proposal.FileLosses)
	}
	codes := map[string]int{}
	for _, item := range proposal.Items {
		for _, warning := range item.Warnings {
			codes[warning.Code]++
		}
	}
	if codes[WarnRecurrenceStart] != 3 || codes[WarnTimezoneAssumed] != 2 || proposal.Counts.Warnings != 5 {
		t.Fatalf("warnings %v", codes)
	}

	csv := mustPreview(t, fixture(t, "generic.csv"), Options{}, Library{}).Proposal
	file := []string{}
	for _, warning := range csv.Warnings {
		file = append(file, warning.Code+":"+warning.Field)
	}
	if strings.Join(file, " ") != "unknown_column:Effort priority_scale_assumed:Priority" {
		t.Fatalf("file warnings %v", file)
	}
	item := map[string][]string{}
	for _, entry := range csv.Items {
		for _, warning := range entry.Warnings {
			item[entry.Title] = append(item[entry.Title], warning.Code)
		}
	}
	if strings.Join(item["Book flights"], ",") != WarnAmbiguousDate || strings.Join(item["Water the plants"], ",") != WarnUnreadableValue {
		t.Fatalf("item warnings %v", item)
	}
	columns := []string{}
	for _, column := range csv.Columns {
		columns = append(columns, column.Column+"="+text(column.Field))
	}
	if strings.Join(columns, ",") != "Task Name=title,Details=notes,List=project,Labels=tags,Priority=priority,Due Date=due,Start=start,Done=completed,Link=url,Effort=" {
		t.Fatalf("columns %v", columns)
	}

	ics := mustPreview(t, fixture(t, "todos.ics"), Options{}, Library{}).Proposal
	if len(ics.Warnings) != 1 || ics.Warnings[0].Code != WarnSkippedComponents {
		t.Fatalf("ics warnings %+v", ics.Warnings)
	}
	zone := false
	for _, entry := range ics.Items {
		for _, warning := range entry.Warnings {
			zone = zone || warning.Code == WarnUnknownTimezone
		}
	}
	if !zone {
		t.Fatal("an unknown TZID was not flagged")
	}
}

// The core must stay usable where there is no filesystem or network of its
// own to reach: the browser build and the embedded engine pass it bytes. This
// fails the moment a non-test file here imports a package that could open one.
func TestTheCoreOpensNoFilesOrSockets(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := map[string]bool{"os": true, "os/exec": true, "net": true, "net/http": true, "io/ioutil": true, "io/fs": true, "path/filepath": true, "syscall": true}
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := goparser.ParseFile(token.NewFileSet(), name, nil, goparser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, spec := range parsed.Imports {
			if path := strings.Trim(spec.Path.Value, `"`); forbidden[path] {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
	if checked < 8 {
		t.Fatalf("only %d source files were checked", checked)
	}
}
