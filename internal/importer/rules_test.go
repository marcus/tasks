package importer

import (
	"encoding/json"
	"github.com/marcus/tasks/internal/check"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/temporal"
)

func TestRuleMapsOnlyExactEquivalents(t *testing.T) {
	cases := []struct {
		rrule          string
		fromCompletion bool
		cookie         string
		reason         string
	}{
		{"FREQ=DAILY", false, "++1d", ""},
		{"FREQ=DAILY;INTERVAL=3", false, "++3d", ""},
		{"FREQ=DAILY;INTERVAL=3", true, ".+3d", ""},
		{"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR", false, "w:mon,tue,wed,thu,fri", ""},
		{"FREQ=DAILY;INTERVAL=2;BYDAY=MO", false, "", "daily repeat limited"},
		{"FREQ=WEEKLY", false, "++1w", ""},
		{"FREQ=WEEKLY;BYDAY=WE,MO", false, "w:mon,wed", ""},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=SA", false, "2w:sat", ""},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,TH;WKST=SU", false, "", "weeks start on SU"},
		{"FREQ=WEEKLY;BYDAY=MO", true, "", "from completion"},
		{"FREQ=WEEKLY;BYDAY=2MO", false, "", "cannot number"},
		{"FREQ=MONTHLY", false, "++1m", ""},
		{"FREQ=MONTHLY;BYMONTHDAY=15", false, "m:15", ""},
		{"FREQ=MONTHLY;BYMONTHDAY=15,1", false, "m:1,15", ""},
		{"FREQ=MONTHLY;BYMONTHDAY=-1", false, "m:last", ""},
		{"FREQ=MONTHLY;BYMONTHDAY=-2", false, "", "end of the month"},
		{"FREQ=MONTHLY;BYDAY=2TU", false, "m:2tue", ""},
		{"FREQ=MONTHLY;BYDAY=-1FR", false, "m:lastfri", ""},
		{"FREQ=MONTHLY;BYDAY=TU;BYSETPOS=2", false, "m:2tue", ""},
		{"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", false, "", "position among several days"},
		{"FREQ=MONTHLY;BYDAY=TU", false, "", "numbered weekday"},
		{"FREQ=MONTHLY;INTERVAL=3;BYMONTHDAY=15", false, "3m:15", ""},
		{"FREQ=YEARLY", false, "++1y", ""},
		{"FREQ=YEARLY;BYMONTH=7;BYMONTHDAY=4", false, "y:07-04", ""},
		{"FREQ=YEARLY;BYMONTH=11;BYDAY=3TH", false, "y:11:3thu", ""},
		{"FREQ=YEARLY;INTERVAL=2;BYMONTH=11;BYDAY=TH;BYSETPOS=-1", false, "2y:11:lastthu", ""},
		{"FREQ=YEARLY;BYMONTH=1,7;BYMONTHDAY=1", false, "y:01-01,07-01", ""},
		{"FREQ=YEARLY;BYMONTH=4,2,3;BYMONTHDAY=1", false, "y:02-01,03-01,04-01", ""},
		{"FREQ=YEARLY;BYMONTH=11;BYMONTHDAY=1;BYDAY=4TH", false, "y:11-01,11:4thu", ""},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1", false, "", "last day"},
		{"FREQ=YEARLY;BYWEEKNO=20", false, "", "BYWEEKNO=20"},
		{"FREQ=HOURLY", false, "", "not hourly"},
		{"FREQ=DAILY;BYHOUR=9", false, "", "BYHOUR=9"},
	}
	for _, test := range cases {
		t.Run(test.rrule, func(t *testing.T) {
			parsed, err := parseRRule(test.rrule)
			if err != nil {
				t.Fatal(err)
			}
			parsed.fromCompletion = test.fromCompletion
			cookie, reason := parsed.cookie()
			if cookie != "" {
				// What reaches the file is the engine's own canonical spelling.
				canonical := recur.Parse(cookie, "")
				if canonical.Error != "" || !recur.Cookie(canonical.Canonical) {
					t.Fatalf("%q is not a stored repeat: %s", cookie, canonical.Error)
				}
				cookie = canonical.Canonical
			}
			if cookie != test.cookie || (test.reason == "") != (reason == "") || !strings.Contains(reason, test.reason) {
				t.Fatalf("cookie %q reason %q", cookie, reason)
			}
		})
	}
}

func TestMalformedRulesAreErrors(t *testing.T) {
	for _, value := range []string{"", "INTERVAL=2", "FREQ=WEEKLY;INTERVAL=0", "FREQ=WEEKLY;BYDAY=XX", "FREQ=WEEKLY;COUNT=x", "FREQ=WEEKLY;UNTIL=soon", "FREQ=WEEKLY;BYDAY"} {
		if _, err := parseRRule(value); err == nil {
			t.Errorf("%q parsed", value)
		}
	}
}

func todoistRow(date, lang, zone, deadline string) []byte {
	return []byte("TYPE,CONTENT,PRIORITY,INDENT,DATE,DATE_LANG,TIMEZONE,DEADLINE\ntask,Sample,4,1," +
		`"` + date + `",` + lang + "," + zone + "," + deadline + "\n")
}

func TestTodoistDates(t *testing.T) {
	cases := []struct {
		date, lang, zone, deadline string
		line                       string
		losses, warnings           string
	}{
		{"2027-03-14", "en", "Europe/London", "", ` |  | 2027-03-14 |  | `, "", ""},
		{"14 Mar 2027 09:30", "en", "Europe/London", "", ` |  | 2027-03-14 09:30 Europe/London |  | `, "", WarnTimezoneAssumed},
		{"14 Mar 2027 09:30", "en", "", "", ` |  | 2027-03-14 09:30 |  | `, "", ""},
		{"14 Mar 2027 9:30am", "en", "Nowhere/Land", "", ` |  | 2027-03-14 09:30 |  | `, "", WarnUnknownTimezone},
		{"2027-03-14", "en", "", "2027-03-20", ` | 2027-03-14 | 2027-03-20 |  | `, "", ""},
		{"03/04/2027", "en", "", "", ` |  | 2027-03-04 |  | `, "", WarnAmbiguousDate},
		{"14 Mar", "en", "", "", ` |  | 2027-03-14 |  | `, "", WarnRelativeDate},
		{"tomorrow", "en", "", "", ` |  | 2026-12-13 |  | `, "", WarnRelativeDate},
		{"2027-03-28 01:30", "en", "Europe/London", "", ` |  | 2027-03-28 |  | `, "DATE", ""},
		{"14. März 2027", "de", "", "", ` |  |  |  | `, "DATE", ""},
		{"2027-03-14", "de", "", "", ` |  | 2027-03-14 |  | `, "", ""},
		{"every day", "en", "", "", ` |  | 2026-12-12 | ++1d 2026-12-13,2026-12-14,2026-12-15 | `, "", WarnRecurrenceStart},
		{"ev other day", "en", "", "", ` |  | 2026-12-12 | ++2d 2026-12-14,2026-12-16,2026-12-18 | `, "", WarnRecurrenceStart},
		{"every weekday at 9am", "en", "Europe/Paris", "", ` |  | 2026-12-14 09:00 Europe/Paris | w:mon,tue,wed,thu,fri 2026-12-15,2026-12-16,2026-12-17 | `, "", WarnRecurrenceStart + "," + WarnTimezoneAssumed},
		{"after 10 days", "en", "", "", ` |  | 2026-12-12 | .+10d 2026-12-22,2027-01-01,2027-01-11 | `, "", WarnRecurrenceStart},
		{"every 15th", "en", "", "", ` |  | 2026-12-15 | m:15 2027-01-15,2027-02-15,2027-03-15 | `, "", WarnRecurrenceStart},
		{"every jan 27", "en", "", "", ` |  | 2027-01-27 | y:01-27 2028-01-27,2029-01-27,2030-01-27 | `, "", WarnRecurrenceStart},
		{"every monday starting 2027-02-01 ending 2027-06-01", "en", "", "", ` |  | 2027-02-01 | w:mon 2027-02-08,2027-02-15,2027-02-22 | `, "DATE end", ""},
		{"every! monday", "en", "", "", ` |  | 2026-12-14 |  | `, "DATE", WarnRecurrenceStart},
		{"every day at 9am and 5pm", "en", "", "", ` |  | 2026-12-12 | ++1d 2026-12-13,2026-12-14,2026-12-15 | `, "DATE time", WarnRecurrenceStart},
		{"every full moon", "en", "", "", ` |  |  |  | `, "DATE", ""},
	}
	for _, test := range cases {
		t.Run(test.date, func(t *testing.T) {
			plan := mustPreview(t, todoistRow(test.date, test.lang, test.zone, test.deadline), Options{Format: FormatTodoist}, Library{})
			item := plan.Proposal.Items[0]
			got := line(item)
			if !strings.HasSuffix(got, test.line) {
				t.Fatalf("dates %q", got)
			}
			losses, warnings := []string{}, []string{}
			for _, loss := range item.Losses {
				losses = append(losses, loss.Field)
				if loss.Value == "" {
					t.Errorf("loss %q lost the original value", loss.Field)
				}
			}
			for _, warning := range item.Warnings {
				warnings = append(warnings, warning.Code)
			}
			if strings.Join(losses, ",") != test.losses || strings.Join(warnings, ",") != test.warnings {
				t.Fatalf("losses %v warnings %v", losses, warnings)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	cases := []struct{ source, format string }{
		{`{"format":"tasks-import/1","items":[]}`, FormatJSON},
		{"BEGIN:VCALENDAR\nEND:VCALENDAR", FormatICS},
		{"begin:vtodo\nend:vtodo", FormatICS},
		{"TYPE,CONTENT,PRIORITY\ntask,A,1", FormatTodoist},
		{"- [ ] one\n- [x] two", FormatText},
		{"* one\n* two", FormatText},
		{"Title,Due\nA,2027-01-01", FormatCSV},
		{"Name;Notes\nA;B", FormatCSV},
		{"just a line\nand another", ""},
		{"Colour,Weight\nred,4", ""},
		{"Content Type,Size\ntext,4", ""},
		{"Task,Notes\nShop,\"- milk\n- eggs\"\n", FormatCSV},
		{"Title\nOnly one column\n", ""},
		{"   \n", ""},
	}
	for _, test := range cases {
		if got, refusal := detect([]byte(test.source)); got != test.format || refusal != nil {
			t.Errorf("%q detected as %q, want %q", test.source, got, test.format)
		}
	}
}

func TestMalformedInputIsRefusedNotGuessed(t *testing.T) {
	cases := []struct {
		name, format, source, code string
	}{
		{"not utf-8", "", "TYPE,CONTENT\ntask,\xff\xfe", RefusalMalformed},
		{"undetectable", "", "one line of prose", RefusalUnsupportedFormat},
		{"unknown format", "things", "x", RefusalUnsupportedFormat},
		{"empty", FormatText, " \n\n", RefusalMalformed},
		{"todoist without content", FormatTodoist, "TYPE,PRIORITY\ntask,1", RefusalMalformed},
		{"todoist bad indent", FormatTodoist, "TYPE,CONTENT,INDENT\ntask,A,deep", RefusalMalformed},
		{"todoist bad quoting", FormatTodoist, "TYPE,CONTENT\ntask,\"A", RefusalMalformed},
		{"todoist only sections", FormatTodoist, "TYPE,CONTENT\nnote,hello", RefusalMalformed},
		{"csv without a title column", FormatCSV, "Colour,Weight\nred,4", RefusalMalformed},
		{"ics unterminated", FormatICS, "BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:A", RefusalMalformed},
		{"ics crossed components", FormatICS, "BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:A\nEND:VCALENDAR", RefusalMalformed},
		{"ics no colon", FormatICS, "BEGIN:VCALENDAR\nnonsense\nEND:VCALENDAR", RefusalMalformed},
		{"ics no todos", FormatICS, "BEGIN:VCALENDAR\nBEGIN:VEVENT\nSUMMARY:A\nEND:VEVENT\nEND:VCALENDAR", RefusalMalformed},
		{"json syntax", FormatJSON, `{"format":"tasks-import/1","items":[`, RefusalMalformed},
		{"json other version", FormatJSON, `{"format":"tasks-import/2","items":[]}`, RefusalUnsupportedFormat},
		{"json no items", FormatJSON, `{"format":"tasks-import/1"}`, RefusalMalformed},
		{"json empty items", FormatJSON, `{"format":"tasks-import/1","items":[]}`, RefusalMalformed},
		{"columns on another format", FormatText, "- [ ] a", RefusalInvalidOptions},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			options := Options{Format: test.format}
			if test.name == "columns on another format" {
				options.Columns = map[string]string{"title": "x"}
			}
			_, refusal := Preview([]byte(test.source), options, testEnv, Library{})
			if refusal == nil || refusal.Code != test.code || refusal.Message == "" {
				t.Fatalf("refusal %+v, want %s", refusal, test.code)
			}
		})
	}
}

func TestInterchangeIsValidatedStrictly(t *testing.T) {
	item := func(body string) string {
		return `{"format":"tasks-import/1","items":[` + body + `]}`
	}
	cases := []struct{ name, source, message string }{
		{"unknown member", item(`{"title":"A","colour":"red"}`), `unknown field "colour"`},
		{"unknown top-level member", `{"format":"tasks-import/1","items":[{"title":"A"}],"extra":1}`, `unknown field "extra"`},
		{"nothing but empty items", item(`{"notes":" "},{"title":"  ","completed":true},{"children":[{}]}`), "the file contains no tasks: every item in it is empty"},
		{"an empty item that is wrong", item(`{"title":"","kind":"folder"},{"title":"A"}`), "items[0]: kind must be"},
		{"an empty item with a priority out of range", item(`{"priority":12},{"title":"A"}`), "items[0]: priority must be"},
		{"an empty item completed at no time", item(`{"completed_at":"2026-11-02"},{"title":"A"}`), "items[0]: completed_at needs completed"},
		{"wrong type", item(`{"title":"A","tags":"home"}`), "items[0].tags must be an array"},
		{"wrong scalar type", item(`{"title":7}`), "items[0].title has the wrong type"},
		{"member named twice", item(`{"title":"A","title":"B"}`), `items[0]: names "title" twice`},
		{"top-level member named twice", `{"format":"tasks-import/1","format":"tasks-import/1","items":[{"title":"A"}]}`, `names "format" twice`},
		{"member in the wrong case", item(`{"Title":"A"}`), `unknown field "Title"`},
		{"too many tags", item(`{"title":"A","tags":[` + strings.Repeat(`"t",`, 1000) + `"t"]}`), "items[0].tags holds more than 1000 entries"},
		{"oversized rule", item(`{"title":"A","recurrence":[{"frequency":"daily","days_of_month":[` + strings.Repeat("1,", 3000) + `1]}]}`), "a repeat rule is far smaller"},
		{"item that is not an object", item(`"A"`), "items[0] must be an object"},
		{"items that is not an array", `{"format":"tasks-import/1","items":{}}`, "items must be an array"},
		{"bad kind", item(`{"title":"A","kind":"folder"}`), `kind must be`},
		{"bad date", item(`{"title":"A","due":{"date":"2027-02-30"}}`), "due.date must be a real"},
		{"bad time", item(`{"title":"A","due":{"date":"2027-02-03","time":"9am"}}`), "due.time must be HH:MM"},
		{"zone without time", item(`{"title":"A","start":{"date":"2027-02-03","timezone":"Europe/Paris"}}`), "start.timezone needs a time"},
		{"priority range", item(`{"title":"A","priority":12}`), "priority must be"},
		{"completed_at without completed", item(`{"title":"A","completed_at":"2026-01-01"}`), "completed_at needs completed"},
		{"bad completed_at", item(`{"title":"A","completed":true,"completed_at":"yesterday"}`), "completed_at must be"},
		{"bad frequency", item(`{"title":"A","recurrence":[{"frequency":"hourly"}]}`), "recurrence[0]: frequency must be"},
		{"bad weekday", item(`{"title":"A","recurrence":[{"frequency":"weekly","days_of_week":[{"day":"Mon"}]}]}`), "days_of_week.day"},
		{"bad end", item(`{"title":"A","recurrence":[{"frequency":"weekly","end":{"count":3,"until":"2027-01-01"}}]}`), "end needs exactly one"},
		{"bad alarm", item(`{"title":"A","alarms":[{"offset_seconds":-60,"at":"2027-01-01T00:00:00Z"}]}`), "alarms[0]: give exactly one"},
		{"list below the top", item(`{"title":"A","children":[{"title":"B","list":"X"}]}`), "items[0].children[0]: list is only valid"},
		{"project under a task", item(`{"title":"A","children":[{"title":"B","kind":"project"}]}`), "a project cannot be nested under a task"},
		{"project with task fields", item(`{"title":"A","kind":"project","priority":1}`), "a project, heading or area carries only"},
		{"nested problem names its path", item(`{"title":"A","kind":"project","children":[{"title":"B","children":[{"title":"C","kind":"folder"}]}]}`), "items[0].children[0].children[0]: kind must be"},
		{"link without url", item(`{"title":"A","links":[{"label":"x"}]}`), "links[0].url is required"},
		{"trailing content", item(`{"title":"A"}`) + ` {}`, "unexpected content"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, refusal := Preview([]byte(test.source), Options{}, testEnv, Library{})
			if refusal == nil || refusal.Code != RefusalMalformed || !strings.Contains(refusal.Message, test.message) {
				t.Fatalf("refusal %+v, want message containing %q", refusal, test.message)
			}
		})
	}
}

func TestGenericCSVColumnMapping(t *testing.T) {
	source := []byte("What;When;Notes;Who\nPaint the fence;2027-05-01;Two coats;Sam\n")
	if _, refusal := Preview(source, Options{Format: FormatCSV}, testEnv, Library{}); refusal == nil || refusal.Code != RefusalMalformed {
		t.Fatalf("a file with no recognisable title column was accepted: %+v", refusal)
	}
	plan := mustPreview(t, source, Options{Format: FormatCSV, Columns: map[string]string{"title": "what", "due": "When", "notes": "-"}}, Library{})
	item := plan.Proposal.Items[0]
	if item.Title != "Paint the fence" || when(item.Deadline) != "2027-05-01" || item.Notes != "" || lossLines(item.Losses) != "Notes=Two coats (dropped); Who=Sam (dropped)" {
		t.Fatalf("item %+v", item)
	}
	for _, options := range []Options{
		{Format: FormatCSV, Columns: map[string]string{"title": "Missing"}},
		{Format: FormatCSV, Columns: map[string]string{"colour": "What"}},
		{Format: FormatCSV, Columns: map[string]string{"title": "What", "notes": "What"}},
		{Format: FormatCSV, DateOrder: "ymd"},
	} {
		if _, refusal := Preview(source, options, testEnv, Library{}); refusal == nil || refusal.Code != RefusalInvalidOptions {
			t.Errorf("%+v: refusal %+v", options, refusal)
		}
	}
	dmy := mustPreview(t, []byte("Title,Due\nA,03/04/2027\n"), Options{DateOrder: "dmy"}, Library{}).Proposal.Items[0]
	if when(dmy.Deadline) != "2027-04-03" || len(dmy.Warnings) != 1 {
		t.Fatalf("day-first read %+v", dmy)
	}
}

// A repeat anchored on day 29, 30 or 31 uses the day-of-month schedule, not
// the plain interval: the interval rolls from wherever it last landed, so it
// would slide to the 28th after one February and never return.
func TestMonthEndRepeatsStayOnTheirDay(t *testing.T) {
	cases := []struct{ due, rule, cookie, next string }{
		{"2027-01-31", "FREQ=MONTHLY", "m:31", "2027-02-28,2027-03-31,2027-04-30"},
		{"2027-01-30", "FREQ=MONTHLY;INTERVAL=2", "2m:30", "2027-03-30,2027-05-30,2027-07-30"},
		{"2027-01-28", "FREQ=MONTHLY", "++1m", "2027-02-28,2027-03-28,2027-04-28"},
		{"2028-02-29", "FREQ=YEARLY", "y:02-29", "2029-02-28,2030-02-28,2031-02-28"},
		{"2028-02-28", "FREQ=YEARLY", "++1y", "2029-02-28,2030-02-28,2031-02-28"},
		{"2027-01-31", "FREQ=WEEKLY", "++1w", "2027-02-07,2027-02-14,2027-02-21"},
	}
	for _, test := range cases {
		source := "- [ ] a @due(" + test.due + ") @repeat-rule(" + test.rule + ")\n"
		item := mustPreview(t, []byte(source), Options{}, Library{}).Proposal.Items[0]
		if item.Recurrence == nil || item.Recurrence.Rule != test.cookie || strings.Join(item.Recurrence.Next, ",") != test.next {
			t.Errorf("%s %s: %+v", test.due, test.rule, item.Recurrence)
			continue
		}
		// Where the day does not exist in every month, iCalendar skips the
		// month and Tasks does not. That is a changed value on the item,
		// stated once, and not a warning beside an unchanged one.
		changed := lossLines(item.Losses) == "@repeat-rule=FREQ="+test.rule[len("FREQ="):]+" (changed)" &&
			strings.HasPrefix(item.Losses[0].Reason, "iCalendar skips a ")
		if steady := !strings.HasPrefix(test.cookie, "++"); changed != steady || len(item.Warnings) != 0 {
			t.Errorf("%s %s: losses %+v warnings %+v", test.due, test.rule, item.Losses, item.Warnings)
		}
	}
}

// The preview projects from an anchor moved forward along the repeat's grid.
// That must name exactly the dates the engine reaches by stepping from the
// original anchor, for every unit and for anchors years behind.
func TestFastForwardMatchesTheEngine(t *testing.T) {
	today := testEnv.Today
	anchors := []string{"1999-12-31", "2019-02-28", "2024-02-29", "2026-01-31", "2026-11-12", "2026-12-11", "2026-12-12", "2026-12-13", "2031-05-05"}
	checked := 0
	for _, text := range anchors {
		anchor, _ := temporal.ParseDate(text)
		for _, unit := range []string{"d", "w", "m", "y"} {
			for _, count := range []int{1, 2, 3, 7, 13, 400} {
				cookie := "++" + strconv.Itoa(count) + unit
				direct, err := recur.Occurrences(cookie, civil(anchor), civil(today), 3)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{}
				for _, date := range direct {
					want = append(want, date.String())
				}
				got, err := nextDates(cookie, anchor, today, 3)
				if err != nil || strings.Join(got, ",") != strings.Join(want, ",") {
					t.Errorf("%s from %s: %v, engine %v (%v)", cookie, text, got, want, err)
				}
				checked++
			}
		}
	}
	if checked != len(anchors)*24 {
		t.Fatalf("checked %d", checked)
	}
}

// A file of long-overdue repeating tasks must not make a preview crawl. The
// engine steps a catch-up repeat one interval at a time; without the fast
// forward this file took minutes. The bound is loose enough for a busy machine.
func TestLongOverdueRepeatsPreviewQuickly(t *testing.T) {
	var source strings.Builder
	for index := 0; index < 3000; index++ {
		source.WriteString("- [ ] Task " + strconv.Itoa(index) + " @due(1900-01-0" + strconv.Itoa(index%9+1) + ") @repeat-rule(FREQ=DAILY)\n")
	}
	started := time.Now()
	plan := mustPreview(t, []byte(source.String()), Options{}, Library{})
	took := time.Since(started)
	if item := plan.Proposal.Items[0]; item.Recurrence == nil || item.Recurrence.Next[0] != "2026-12-12" {
		t.Fatalf("item %+v", item.Recurrence)
	}
	t.Logf("3,000 daily repeats anchored in 1900 previewed in %s", took.Round(time.Millisecond))
	if took > 30*time.Second {
		t.Fatalf("preview took %s", took)
	}
}

func TestDatesBeforeNineteenHundredAreReportedNotImported(t *testing.T) {
	item := mustPreview(t, []byte("- [ ] a @due(0001-01-01) @defer(1899-12-31) @repeat-rule(FREQ=DAILY)\n"), Options{}, Library{}).Proposal.Items[0]
	if item.Deadline != nil || item.Scheduled != nil || item.Recurrence != nil ||
		lossLines(item.Losses) != "@due=0001-01-01 (dropped); @defer=1899-12-31 (dropped); @repeat-rule=FREQ=DAILY (dropped)" {
		t.Fatalf("item %+v\nlosses %s", item, lossLines(item.Losses))
	}
}

// daymark GH #2: a yearly repeat on several dates, given as one rule with
// several months or as one rule per date, is kept instead of reported lost.
func TestSeveralYearlyDatesAreKept(t *testing.T) {
	for name, recurrence := range map[string]string{
		"months": `[{"frequency":"yearly","months_of_year":[2,3,4],"days_of_month":[1]}]`,
		"rules":  `[{"frequency":"yearly","months_of_year":[4],"days_of_month":[1]},{"frequency":"yearly","months_of_year":[2],"days_of_month":[1]},{"frequency":"yearly","months_of_year":[3],"days_of_month":[1]}]`,
	} {
		source := `{"format":"tasks-import/1","items":[{"title":"Fertilize","due":{"date":"2027-02-01"},"recurrence":` + recurrence + `}]}`
		plan := mustPreview(t, []byte(source), Options{}, Library{})
		item := plan.Proposal.Items[0]
		if item.Recurrence == nil || item.Recurrence.Rule != "y:02-01,03-01,04-01" ||
			strings.Join(item.Recurrence.Next, ",") != "2027-03-01,2027-04-01,2028-02-01" {
			t.Fatalf("%s: %+v", name, item.Recurrence)
		}
		for _, loss := range plan.Proposal.Losses {
			if strings.Contains(loss.Field, "recurrence") {
				t.Fatalf("%s: reported %+v", name, loss)
			}
		}
	}
	// Mixed rules still keep only one, as before.
	mixed := `{"format":"tasks-import/1","items":[{"title":"A","due":{"date":"2027-02-01"},"recurrence":[{"frequency":"yearly","months_of_year":[2],"days_of_month":[1]},{"frequency":"monthly","days_of_month":[1]}]}]}`
	if plan := mustPreview(t, []byte(mixed), Options{}, Library{}); plan.Proposal.Items[0].Recurrence != nil {
		t.Fatal("a yearly and a monthly rule must not merge")
	}
}

// daymark GH #6: a Things to-do can be cancelled on its day, or held in Someday.
func TestInterchangeCancelledAndSomeday(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[
		{"title":"Dropped","cancelled":true,"completed_at":"2026-11-03"},
		{"title":"Later","someday":true,"tags":["home"]}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	dropped, later := plan.Proposal.Items[0], plan.Proposal.Items[1]
	if text(dropped.State) != "CANCELLED" || text(dropped.Closed) != "2026-11-03" {
		t.Fatalf("cancelled: %s %s", text(dropped.State), text(dropped.Closed))
	}
	_, written := built(t, plan, Library{}, Selection{})
	if !strings.Contains(written, `"tags":["home","defer"],"scheduled"`) && !strings.Contains(written, `"title":"Later","tags":["home","defer"]`) {
		t.Fatalf("someday not held: %s", written)
	}
	if later.Title != "Later" {
		t.Fatalf("later: %+v", later)
	}
	for _, bad := range []string{
		`{"title":"x","completed":true,"cancelled":true}`,
		`{"title":"x","someday":true,"completed":true}`,
		`{"kind":"project","title":"P","someday":true}`,
	} {
		if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[`+bad+`]}`), Options{}, testEnv, Library{}); refusal == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// daymark GH #6: an unfiled to-do lands at the library root as TODO, not in Inbox.
func TestInterchangeUnfiledGoesToTheRoot(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"title":"Loose end","unfiled":true},{"title":"Captured"}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	loose := plan.Proposal.Items[0]
	if text(loose.Outcome.State) != "TODO" || loose.Outcome.Under != nil {
		t.Fatalf("unfiled outcome: %+v", loose.Outcome)
	}
	_, written := built(t, plan, Library{}, Selection{})
	row := titled(t, written, "Loose end")
	if row.Has("parent") || row.String("state") != "TODO" {
		t.Fatalf("not at the root: %s", written)
	}
	if titled(t, written, "Captured").String("state") != "INBOX" {
		t.Fatalf("an ordinary item left Inbox: %s", written)
	}
	if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[{"title":"P","children":[{"title":"c","unfiled":true}]}]}`), Options{}, testEnv, Library{}); refusal == nil {
		t.Error("a nested unfiled item was accepted")
	}
}

// daymark GH #6: a project's headings become sections inside it.
func TestInterchangeHeadingsInsideAProject(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Move","children":[
		{"title":"Book van"},{"kind":"heading","title":"Packing","children":[{"title":"Buy boxes"}]}]}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	_, written := built(t, plan, Library{}, Selection{})
	move, packing, boxes := titled(t, written, "Move"), titled(t, written, "Packing"), titled(t, written, "Buy boxes")
	if packing.String("type") != "section" || packing.String("parent") != move.String("id") || boxes.String("parent") != packing.String("id") {
		t.Fatalf("heading: %s", written)
	}
	for _, bad := range []string{`{"kind":"heading","title":"Top"}`, `{"title":"Task","children":[{"kind":"heading","title":"H"}]}`} {
		if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[`+bad+`]}`), Options{}, testEnv, Library{}); refusal == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// daymark GH #6: a Things area becomes an area at the top level, holding its
// to-dos, with its projects as lists inside it; importing it again joins it.
func TestInterchangeAreas(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home","children":[
		{"title":"Fix the gate"},{"kind":"project","title":"Renovation","children":[{"title":"Pick tiles"}]}]}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	build, written := built(t, plan, Library{}, Selection{})
	home, gate, reno, tiles := titled(t, written, "Home"), titled(t, written, "Fix the gate"), titled(t, written, "Renovation"), titled(t, written, "Pick tiles")
	if home.String("type") != "section" || home.Has("parent") || gate.String("parent") != home.String("id") ||
		reno.String("parent") != home.String("id") || tiles.String("parent") != reno.String("id") {
		t.Fatalf("area: %s", written)
	}
	for _, created := range build.Created {
		if !strings.Contains(written, `"id":"`+created.ID+`"`) {
			t.Fatalf("reported %s but did not write it: %s", created.ID, written)
		}
	}
	if result := check.CheckText([]byte(written)); !result.OK() {
		t.Fatalf("invalid: %+v\n%s", result.Errors, written)
	}
	for _, bad := range []string{`{"title":"T","children":[{"kind":"area","title":"A"}]}`, `{"kind":"area","title":"A","tags":["x"]}`} {
		if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[`+bad+`]}`), Options{}, testEnv, Library{}); refusal == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// daymark GH #36: a cancelled checklist entry imports as cancelled.
func TestInterchangeCancelledChecklistEntry(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"title":"Trip","checklist":[{"title":"Visa","cancelled":true},{"title":"Bags","completed":true}]}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	if got := string(plan.Proposal.Items[0].Checklist); got != `[{"title":"Visa","cancelled":true},{"title":"Bags","done":true}]` {
		t.Fatalf("checklist %s", got)
	}
	if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[{"title":"T","checklist":[{"title":"x","completed":true,"cancelled":true}]}]}`), Options{}, testEnv, Library{}); refusal == nil {
		t.Fatal("completed and cancelled together accepted")
	}
}

// Review qc_882ba8c8: the import's edges hold.
func TestInterchangeReviewEdges(t *testing.T) {
	for _, bad := range []string{
		`{"kind":"area","title":"A","children":[{"kind":"heading","title":"H"}]}`,
		`{"kind":"project","title":"P","children":[{"kind":"heading","title":"H","children":[{"kind":"heading","title":"I"}]}]}`,
		`{"title":"T","someday":null}`,
		`{"title":"T","checklist":[{"title":"x","Cancelled":true}]}`,
		`{"title":"T","checklist":[{"title":"x","cancelled":true,"cancelled":false}]}`,
		`{"title":"T","checklist":[{"heading":"H","cancelled":false}]}`,
	} {
		if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[`+bad+`]}`), Options{}, testEnv, Library{}); refusal == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	// A root creation's parent is null on the wire.
	raw, _ := json.Marshal(Created{Ref: "1", ID: "aaaa0001", Kind: "task"})
	if !strings.Contains(string(raw), `"parent_id":null`) {
		t.Fatalf("created %s", raw)
	}
	// Two areas of one name in a file: one area.
	plan := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home"},{"kind":"area","title":"Home","children":[{"title":"x"}]}]}`), Options{}, Library{})
	_, written := built(t, plan, Library{}, Selection{})
	if strings.Count(written, `"title":"Home"`) != 1 {
		t.Fatalf("two areas: %s", written)
	}
}

// Review qc_882ba8c8 findings 1-3: root placement keeps its own namespace,
// yields to a chosen destination, and keys its own source ids.
func TestRootPlacementEdges(t *testing.T) {
	// 1: an area and a project called Home are never merged. Projects and
	// areas share one title namespace (review of area-projects), so the file
	// is refused with both items named rather than making two Homes.
	if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home","children":[{"title":"a"}]},{"kind":"project","title":"Home","children":[{"title":"b"}]}]}`), Options{}, testEnv, Library{}); refusal == nil ||
		!strings.Contains(refusal.Message, `two projects or areas named "Home" (items 1 and 3)`) {
		t.Fatalf("area and project Home: %+v", refusal)
	}
	if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Inbox"}]}`), Options{}, testEnv, Library{}); refusal == nil {
		t.Fatal("an area called Inbox was accepted")
	}
	// 2: with a chosen destination, an unfiled task goes there.
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Staging"}
`)
	into := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"Loose","unfiled":true}]}`), Options{Into: "aaaa0002"}, lib)
	_, staged := built(t, into, lib, Selection{})
	if titled(t, staged, "Loose").String("parent") != "aaaa0002" {
		t.Fatalf("--into ignored: %s", staged)
	}
	// 3: an unfiled task is not a duplicate of an earlier Inbox import of one name.
	first := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"Call"}]}`), Options{}, Library{})
	_, once := built(t, first, Library{}, Selection{})
	again := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"Call","unfiled":true}]}`), Options{}, libraryOf(t, once))
	if again.Proposal.Items[0].Duplicate != nil {
		t.Fatalf("unfiled matched the Inbox task: %+v", again.Proposal.Items[0].Duplicate)
	}
}

// Review qc_882ba8c8 finding 5: Someday shows in the preview and survives a
// later import filling a carried parent.
func TestSomedayInPreviewAndFill(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"id":"p","title":"Later","someday":true,"children":[{"id":"c","title":"Step"}]}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	if strings.Join(plan.Proposal.Items[0].Tags, ",") != "defer" {
		t.Fatalf("preview tags: %v", plan.Proposal.Items[0].Tags)
	}
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2"}})
	lib := libraryOf(t, partly)
	_, whole := builtAgain(t, planned(t, source, Options{}, lib, Selection{}), lib, Selection{})
	if tags, _ := titled(t, whole, "Later").Get("tags"); !strings.Contains(string(tags), "defer") {
		t.Fatalf("fill lost someday: %s", whole)
	}
}

// daymark GH #6: a finished Things project (its Logbook) is stamped closed,
// as `project complete` and `project drop` stamp a section.
func TestInterchangeFinishedProjects(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[
		{"id":"p1","kind":"project","title":"Old move","completed":true,"completed_at":"2025-04-02","children":[
			{"id":"t1","title":"Pack","completed":true,"completed_at":"2025-04-01"},
			{"id":"t2","title":"Leftover"}]},
		{"id":"p2","kind":"project","title":"Abandoned","cancelled":true,"completed_at":"2025-05-01"}]}`)
	plan := mustPreview(t, source, Options{}, Library{})
	move, dropped := plan.Proposal.Items[0], plan.Proposal.Items[3]
	if text(move.State) != "DONE" || text(move.Closed) != "2025-04-02" || !move.Completed {
		t.Fatalf("finished project preview: %s %s %v", text(move.State), text(move.Closed), move.Completed)
	}
	if text(dropped.State) != "CANCELLED" || text(dropped.Closed) != "2025-05-01" {
		t.Fatalf("cancelled project preview: %s %s", text(dropped.State), text(dropped.Closed))
	}
	if plan.Proposal.Counts.Completed != 3 {
		t.Fatalf("completed count: %d", plan.Proposal.Counts.Completed)
	}
	_, written := built(t, plan, Library{}, Selection{})
	if row := titled(t, written, "Old move"); row.String("type") != "section" || row.String("state") != "DONE" || row.String("closed") != "2025-04-02" {
		t.Fatalf("finished project: %s", written)
	}
	if row := titled(t, written, "Abandoned"); row.String("state") != "CANCELLED" || row.String("closed") != "2025-05-01" {
		t.Fatalf("cancelled project: %s", written)
	}
	if row := titled(t, written, "Leftover"); row.String("state") != "TODO" || row.Has("closed") {
		t.Fatalf("an open task under a finished project changed: %s", written)
	}
	if result := check.CheckText([]byte(written)); !result.OK() {
		t.Fatalf("invalid: %+v\n%s", result.Errors, written)
	}

	// Leaving finished items out leaves out the finished projects; open work
	// beneath one is carried under an open container.
	_, excluded := built(t, plan, Library{}, Selection{Completed: "exclude"})
	if strings.Contains(excluded, "Abandoned") || strings.Contains(excluded, "Pack\"") {
		t.Fatalf("excluded items written: %s", excluded)
	}
	if row := titled(t, excluded, "Old move"); row.Has("state") || row.Has("closed") {
		t.Fatalf("carried container closed: %s", excluded)
	}

	// A later import of the whole file fills the container in and closes it.
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"3"}})
	lib := libraryOf(t, partly)
	if row := titled(t, partly, "Old move"); row.Has("state") {
		t.Fatalf("carried project closed: %s", partly)
	}
	// Leaving finished items out does not close the container either.
	_, kept := builtAgain(t, planned(t, source, Options{}, lib, Selection{Completed: "exclude"}), lib, Selection{Completed: "exclude"})
	if row := titled(t, kept, "Old move"); row.Has("state") || row.Has("closed") {
		t.Fatalf("an excluded finished project closed its container: %s", kept)
	}
	_, whole := builtAgain(t, planned(t, source, Options{}, lib, Selection{}), lib, Selection{})
	if row := titled(t, whole, "Old move"); row.String("state") != "DONE" || row.String("closed") != "2025-04-02" {
		t.Fatalf("fill did not close the project: %s", whole)
	}

	for _, bad := range []string{
		`{"kind":"project","title":"P","completed":true,"cancelled":true}`,
		`{"kind":"project","title":"P","children":[{"kind":"heading","title":"H","completed":true}]}`,
		`{"kind":"area","title":"A","cancelled":true}`,
		`{"kind":"area","title":"A","completed_at":"2025-01-01"}`,
		`{"kind":"project","title":"P","completed_at":"2025-01-01"}`,
	} {
		if _, refusal := Preview([]byte(`{"format":"tasks-import/1","items":[`+bad+`]}`), Options{}, testEnv, Library{}); refusal == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// daymark GH #6: importing more of a Logbook later keeps each finished
// occurrence of a repeating to-do; open items keep the title rule.
func TestFinishedOccurrencesWithTheirOwnIdsAreNotTitleDuplicates(t *testing.T) {
	first := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Habits","children":[
		{"id":"a","title":"Stretch","completed":true,"completed_at":"2026-01-02"}]}]}`)
	_, _, written := applied(t, first, Options{}, libraryFixture, Selection{})
	lib := libraryOf(t, written)
	later := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Habits","children":[
		{"id":"b","title":"Stretch","completed":true,"completed_at":"2025-01-02"},
		{"id":"c","title":"Stretch"},
		{"title":"Stretch","completed":true,"completed_at":"2024-01-02"},
		{"id":"a","title":"Stretch","completed":true,"completed_at":"2026-01-02"}]}]}`)
	proposal := planned(t, later, Options{}, lib, Selection{}).Proposal
	want := map[string]string{"2": "", "3": "title", "4": "title", "5": "source_id"}
	for _, item := range proposal.Items {
		expected, checked := want[item.Ref]
		if !checked {
			continue
		}
		got := ""
		if item.Duplicate != nil {
			got = item.Duplicate.Reason
		}
		if got != expected {
			t.Errorf("item %s (%s): duplicate %q, want %q", item.Ref, item.Title, got, expected)
		}
	}
}
