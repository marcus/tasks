package importer

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/recur"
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
		{"FREQ=YEARLY;BYMONTH=1,7;BYMONTHDAY=1", false, "", "exactly one month"},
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
		{"14 Mar 2027 09:30", "en", "Europe/London", "", ` |  | 2027-03-14 09:30 Europe/London |  | `, "", ""},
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
		{"every weekday at 9am", "en", "Europe/Paris", "", ` |  | 2026-12-14 09:00 Europe/Paris | w:mon,tue,wed,thu,fri 2026-12-15,2026-12-16,2026-12-17 | `, "", WarnRecurrenceStart},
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
		{"   \n", ""},
	}
	for _, test := range cases {
		if got := detect([]byte(test.source)); got != test.format {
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
		{"missing title", item(`{"notes":"x"}`), "items[0]: title is required"},
		{"blank title", item(`{"title":"  "}`), "items[0]: title is required"},
		{"wrong type", item(`{"title":"A","tags":"home"}`), "cannot unmarshal"},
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
		{"project with task fields", item(`{"title":"A","kind":"project","priority":1}`), "a project carries only"},
		{"nested problem names its path", item(`{"title":"A","kind":"project","children":[{"title":"B","children":[{"title":""}]}]}`), "items[0].children[0].children[0]: title is required"},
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
