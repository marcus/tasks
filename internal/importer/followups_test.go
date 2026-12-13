package importer

import (
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/record"
)

// planned previews a source with a selection, as an adapter does.
func planned(t *testing.T, source []byte, options Options, lib Library, selection Selection) *Plan {
	t.Helper()
	read, refusal := Read(source, options, testEnv)
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	plan, refusal := read.Plan(lib, selection)
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	return plan
}

// outcomes is every item's outcome in a form a table can state:
// ref action(reason) >where, with "!" for a detached item.
func outcomes(proposal Proposal) string {
	out := []string{}
	for _, item := range proposal.Items {
		entry := item.Ref + " " + item.Outcome.Action
		if item.Outcome.Reason != nil {
			entry += "(" + *item.Outcome.Reason + ")"
		}
		if under := item.Outcome.Under; under != nil {
			entry += " >" + under.Kind + ":" + text(under.Ref) + text(under.ID) + ":" + under.Title
		}
		if item.Outcome.Detached {
			entry += " !"
		}
		out = append(out, entry)
	}
	return strings.Join(out, "\n")
}

// A subtask chosen without its parent must not land at the top of the Inbox
// without the person having seen that it would. By default the parent comes
// along as an open container, the preview says so before anything is
// written, and the apply result says the same. Only a selection that asks
// for it files the subtask flat, and then both say that instead.
func TestAChosenSubtaskBringsItsParentsOrSaysItLandsFlat(t *testing.T) {
	lib := libraryOf(t, libraryFixture)
	source := []byte(`{"format":"tasks-import/1","items":[
		{"id":"trip","title":"Plan the trip","priority":1,"notes":"Ask about dates.","completed":true,"completed_at":"2026-11-01",
		 "children":[{"id":"bags","title":"Pack the bags","children":[{"id":"socks","title":"Find socks"}]},{"id":"cat","title":"Feed the cat"}]},
		{"kind":"project","title":"House","notes":"Jobs.","children":[{"id":"gate","title":"Fix the gate"}]}]}`)

	chosen := Selection{Refs: []string{"3", "6"}}
	plan := planned(t, source, Options{}, lib, chosen)
	want := strings.Join([]string{
		"1 carry(not_selected) >existing:aaaa0001:Inbox",
		"2 carry(not_selected) >item:1:Plan the trip",
		"3 create >item:2:Pack the bags",
		"4 skip(not_selected)",
		"5 carry(not_selected) >existing:aaaa0004:Projects",
		"6 create >item:5:House",
	}, "\n")
	if got := outcomes(plan.Proposal); got != want {
		t.Fatalf("preview outcomes:\n%s", got)
	}
	if counts := plan.Proposal.Counts; counts.WillCreate != 5 || counts.WillCarry != 3 || counts.WillDetach != 0 {
		t.Fatalf("counts %+v", counts)
	}
	if view := plan.Proposal.Selection; strings.Join(view.Refs, ",") != "3,6" || view.Ancestors != "carry" || view.Duplicates != "skip" || view.Completed != "include" {
		t.Fatalf("selection %+v", view)
	}

	// The apply does exactly what the preview said.
	build, text := built(t, plan, lib, chosen)
	created := []string{}
	for _, entry := range build.Created {
		created = append(created, entry.Ref+"<"+entry.ParentID+" carried="+strconv.FormatBool(entry.Carried)+entry.CarriedFor+" detached="+strconv.FormatBool(entry.Detached))
	}
	wantCreated := "1<aaaa0001 carried=truenot_selected detached=false\n2<bbbb0001 carried=truenot_selected detached=false\n" +
		"3<bbbb0002 carried=false detached=false\n5<aaaa0004 carried=truenot_selected detached=false\n6<bbbb0004 carried=false detached=false"
	if strings.Join(created, "\n") != wantCreated {
		t.Fatalf("created:\n%s", strings.Join(created, "\n"))
	}
	// A carried parent is an open container: its title and where it came
	// from, marked as a container, and nothing else of its own. It was
	// finished in the source and had a priority and notes; none of that was
	// chosen.
	rows := map[string]record.Record{}
	for _, row := range record.Parse([]byte(text)).Records {
		rows[row.String("title")] = row
	}
	trip := rows["Plan the trip"]
	if trip.String("state") != "INBOX" || trip.Has("priority") || trip.Has("closed") ||
		trip.String("body") != ContainerLine("2026-12-12", FormatJSON, hashKey(FormatJSON, "id", "trip")) {
		t.Fatalf("carried parent: %s", text)
	}
	if house := rows["House"]; house.String("type") != "section" || house.String("body") != ProjectContainerLine("2026-12-12", FormatJSON) {
		t.Fatalf("carried project: %s", text)
	}

	// Importing the whole file afterwards finds the carried parents, files
	// the rest under them instead of making them a second time, and fills
	// them in (TestALaterImportFillsInWhatWasBroughtAlong has the detail).
	// Only what was imported as itself is a duplicate.
	later := libraryOf(t, text)
	again := mustPreview(t, source, Options{}, later)
	if got := duplicates(again.Proposal); got != "3:library/source_id=bbbb0003 6:library/source_id=bbbb0005" {
		t.Fatalf("a later import: %q", got)
	}
	minted := 0
	rest, refusal := again.Build(Selection{}, later.Live, func() string {
		minted++
		return "cccc000" + strconv.Itoa(minted)
	})
	if refusal != nil {
		t.Fatalf("a later import: %+v", refusal)
	}
	if text, _ := record.Dump(rest.Records); len(rest.Created) != 1 || !strings.Contains(outline(text), "cccc0001<bbbb0001 Feed the cat") {
		t.Fatalf("the rest was not filed under the carried parent: %+v\n%s", rest.Created, outline(text))
	}

	// Flat is a choice, and it is stated the same way in both places.
	flat := Selection{Refs: []string{"3", "6"}, Ancestors: "flat"}
	plan = planned(t, source, Options{}, lib, flat)
	want = strings.Join([]string{
		"1 skip(not_selected)", "2 skip(not_selected)",
		"3 create >existing:aaaa0001:Inbox !",
		"4 skip(not_selected)", "5 skip(not_selected)",
		"6 create >existing:aaaa0001:Inbox !",
	}, "\n")
	if got := outcomes(plan.Proposal); got != want || plan.Proposal.Counts.WillDetach != 2 || plan.Proposal.Counts.WillCarry != 0 {
		t.Fatalf("flat outcomes:\n%s\n%+v", got, plan.Proposal.Counts)
	}
	build, _ = built(t, plan, lib, flat)
	if len(build.Created) != 2 || !build.Created[0].Detached || !build.Created[1].Detached || build.Created[0].ParentID != "aaaa0001" {
		t.Fatalf("flat build %+v", build.Created)
	}

	// The selection does not change the token: one proposal, any choice.
	if all := mustPreview(t, source, Options{}, lib); all.Proposal.Token != plan.Proposal.Token {
		t.Fatal("the token depends on the selection")
	}
}

// A parent that is left out because it is finished, or because it is a copy
// of something that cannot take new subtasks, is carried the same way, and a
// parent that stands for a task already in the library is not: the subtask
// goes under that task.
func TestParentsAreCarriedWhateverKeptThemOut(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"id":"p","title":"Parent","completed":true,"completed_at":"2026-11-01","children":[{"id":"c","title":"Child"}]}]}`)
	plan := planned(t, source, Options{}, Library{}, Selection{Completed: "exclude"})
	if got := outcomes(plan.Proposal); got != "1 carry(completed) >heading::Inbox\n2 create >item:1:Parent" {
		t.Fatalf("finished parent:\n%s", got)
	}

	archived := Library{Live: libraryOf(t, libraryFixture).Live, Revision: "s1.x", Archive: record.Parse([]byte(
		`{"type":"meta","version":2}` + "\n" + `{"type":"task","id":"cccc0001","state":"DONE","closed":"2026-11-01","title":"Parent","body":"` +
			SourceLine("2026-11-01", FormatJSON, hashKey(FormatJSON, "id", "p")) + `"}` + "\n")).Records}
	plan = planned(t, source, Options{}, archived, Selection{})
	if got := outcomes(plan.Proposal); got != "1 carry(duplicate) >existing:aaaa0001:Inbox\n2 create >item:1:Parent" {
		t.Fatalf("archived parent:\n%s", got)
	}

	live := libraryOf(t, libraryFixture+`{"type":"task","id":"aaaa0009","parent":"aaaa0001","state":"TODO","title":"Parent"}`+"\n")
	plan = planned(t, source, Options{}, live, Selection{Refs: []string{"2"}})
	if got := outcomes(plan.Proposal); got != "1 skip(not_selected)\n2 create >existing:aaaa0009:Parent" {
		t.Fatalf("existing parent:\n%s", got)
	}
}

// The summary of what is lost names every reason a field was lost for, with
// how often, instead of the first reason standing in for all of them.
func TestTheLossSummaryCountsEveryReasonPerField(t *testing.T) {
	source := []byte("TYPE,CONTENT,DATE,DATE_LANG\n" +
		"task,A,every full moon,en\ntask,B,jeden Montag,de\ntask,C,every blue moon,en\ntask,D,someday maybe,en\n")
	proposal := mustPreview(t, source, Options{}, Library{}).Proposal
	if len(proposal.Losses) != 1 {
		t.Fatalf("summaries %+v", proposal.Losses)
	}
	summary := proposal.Losses[0]
	got := []string{}
	total := 0
	for _, reason := range summary.Reasons {
		got = append(got, strconv.Itoa(reason.Count)+"× "+reason.Reason+" ["+reason.Example+"]")
		total += reason.Count
	}
	want := []string{
		"2× this repeat has no exact equivalent; the task is imported without a date [every full moon]",
		"1× it is written in de, and only dates written in English or as numbers are read [jeden Montag]",
		"1× it could not be read as a date [someday maybe]",
	}
	if summary.Field != "DATE" || summary.Kind != LossDropped || summary.Count != 4 || total != 4 || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("summary %s %s ×%d:\n%s", summary.Field, summary.Kind, summary.Count, strings.Join(got, "\n"))
	}
	// The JSON carries the reasons as a list and no single reason beside it.
	raw, _ := json.Marshal(summary)
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || len(keys) != 4 || keys["reasons"] == nil || keys["reason"] != nil {
		t.Fatalf("summary JSON %s", raw)
	}
}

// Todoist exports one TIMEZONE, the account's, and no zone per task. Pinning
// every timed task to it is right for most and wrong for some, so it is an
// assumption: each task it touches says so, and the mapping names the zone
// once. A date with no time, and a file with no zone, assume nothing.
func TestTodoistAccountZoneIsStatedAsAnAssumption(t *testing.T) {
	source := []byte("TYPE,CONTENT,DATE,TIMEZONE\n" +
		"task,Timed,14 Mar 2027 09:30,Europe/London\ntask,Dated,2027-03-14,Europe/London\n" +
		"task,Repeating,every day at 7am,Europe/London\ntask,Gap,2027-03-28 01:30,Europe/London\n")
	proposal := mustPreview(t, source, Options{}, Library{}).Proposal
	got := []string{}
	for _, item := range proposal.Items {
		for _, warning := range item.Warnings {
			if warning.Code == WarnTimezoneAssumed {
				got = append(got, item.Title+": "+warning.Field+"="+warning.Value+": "+warning.Message)
			}
		}
	}
	const said = " is assumed to be a time in Europe/London: TIMEZONE is the zone of the Todoist account, and the export gives no zone for each task"
	want := []string{"Timed: TIMEZONE=Europe/London: 09:30" + said, "Repeating: TIMEZONE=Europe/London: 07:00" + said}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("assumptions:\n%s", strings.Join(got, "\n"))
	}
	notes := []string{}
	for _, note := range proposal.Mapping {
		if note.Source == "TIMEZONE" {
			notes = append(notes, note.Target+": "+note.Rule)
		}
	}
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "time zone: assumed, not stated by the file: TIMEZONE is the zone of the Todoist account (Europe/London)") {
		t.Fatalf("mapping notes %q", notes)
	}
	plain := mustPreview(t, []byte("TYPE,CONTENT,DATE\ntask,Timed,14 Mar 2027 09:30\n"), Options{}, Library{}).Proposal
	for _, note := range plain.Mapping {
		if note.Source == "TIMEZONE" {
			t.Fatalf("a file with no zone assumed one: %+v", note)
		}
	}
	if len(plain.Items[0].Warnings) != 0 {
		t.Fatalf("warnings %+v", plain.Items[0].Warnings)
	}
}

// iCalendar counts a repeat from DTSTART and moves DUE with it. Tasks rolls
// the deadline and moves the start date with it. For most rules that is the
// same series; where it is not, the item says so with both dates and both
// series, and where it is the same nothing is said.
func TestARepeatCountedFromTheStartDateIsReportedWhenItDiffers(t *testing.T) {
	cases := []struct{ name, start, due, rule, next, loss string }{
		{"weekdays differ", "20270104", "20270106", "FREQ=WEEKLY;BYDAY=MO", "2027-01-11,2027-01-18,2027-01-25",
			"DTSTART 2027-01-04 and deadline 2027-01-06: deadlines 2027-01-13, 2027-01-20, 2027-01-27 counted from DTSTART, 2027-01-11, 2027-01-18, 2027-01-25 once imported"},
		{"day of the month differs", "20270115", "20270120", "FREQ=MONTHLY;BYMONTHDAY=15", "2027-02-15,2027-03-15,2027-04-15",
			"DTSTART 2027-01-15 and deadline 2027-01-20: deadlines 2027-02-20, 2027-03-20, 2027-04-20 counted from DTSTART, 2027-02-15, 2027-03-15, 2027-04-15 once imported"},
		{"a plain week is the same series", "20270104", "20270106", "FREQ=WEEKLY", "2027-01-13,2027-01-20,2027-01-27", ""},
		{"a plain day is the same series", "20270104", "20270106", "FREQ=DAILY;INTERVAL=3", "2027-01-09,2027-01-12,2027-01-15", ""},
		{"one date is no difference", "20270104", "20270104", "FREQ=WEEKLY;BYDAY=MO", "2027-01-11,2027-01-18,2027-01-25", ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := mustPreview(t, icsOf("UID:r\r\nSUMMARY:R\r\nDTSTART;VALUE=DATE:"+test.start+"\r\nDUE;VALUE=DATE:"+test.due+"\r\nRRULE:"+test.rule+"\r\n"),
				Options{}, Library{}).Proposal.Items[0]
			if item.Recurrence == nil || strings.Join(item.Recurrence.Next, ",") != test.next {
				t.Fatalf("recurrence %+v losses %+v", item.Recurrence, item.Losses)
			}
			want := ""
			if test.loss != "" {
				want = "RRULE anchor=" + test.loss + " (changed)"
			}
			if lossLines(item.Losses) != want {
				t.Fatalf("losses %s", lossLines(item.Losses))
			}
		})
	}
	// With only one of the two dates there is one date to count from.
	for _, dates := range []string{"DTSTART;VALUE=DATE:20270104\r\n", "DUE;VALUE=DATE:20270106\r\n"} {
		item := mustPreview(t, icsOf("UID:r\r\nSUMMARY:R\r\n"+dates+"RRULE:FREQ=WEEKLY;BYDAY=MO\r\n"), Options{}, Library{}).Proposal.Items[0]
		if item.Recurrence == nil || len(item.Losses) != 0 {
			t.Fatalf("%s: %+v %+v", dates, item.Recurrence, item.Losses)
		}
	}
	// Todoist repeats its DATE; with a DEADLINE as well, Tasks rolls the
	// deadline. OmniFocus says which date it counts from.
	todoist := mustPreview(t, []byte("TYPE,CONTENT,DATE,DEADLINE\ntask,A,every monday starting 2027-01-04,2027-01-06\n"), Options{}, Library{}).Proposal.Items[0]
	if !strings.Contains(lossLines(todoist.Losses), "DATE anchor=DATE 2027-01-04 and deadline 2027-01-06: ") {
		t.Fatalf("todoist: %s", lossLines(todoist.Losses))
	}
	paper := "- a @defer(2027-01-04) @due(2027-01-06) @repeat-rule(FREQ=WEEKLY;BYDAY=MO)"
	if item := mustPreview(t, []byte(paper+" @repeat-anchor-date(dateToStart)\n"), Options{}, Library{}).Proposal.Items[0]; !strings.Contains(lossLines(item.Losses), "@repeat-rule anchor=@defer 2027-01-04 and deadline 2027-01-06: ") {
		t.Fatalf("taskpaper from the defer date: %s", lossLines(item.Losses))
	}
	if item := mustPreview(t, []byte(paper+" @repeat-anchor-date(dateDue)\n"), Options{}, Library{}).Proposal.Items[0]; len(item.Losses) != 0 {
		t.Fatalf("taskpaper from the due date: %s", lossLines(item.Losses))
	}
}

// What a repeat on day 29, 30 or 31 does in a shorter month is a changed
// value in every format, worded by what the format is known to do.
func TestShortMonthRepeatsAreChangedValues(t *testing.T) {
	cases := []struct{ name, format, source, cookie, reason string }{
		{"icalendar day 31", FormatICS, string(icsOf("UID:r\r\nSUMMARY:R\r\nDUE;VALUE=DATE:20270131\r\nRRULE:FREQ=MONTHLY;BYMONTHDAY=31\r\n")), "m:31",
			"iCalendar skips a month that has no day 31; here the repeat lands on the last day of that month instead, so the task comes up there too"},
		{"icalendar leap day", FormatICS, string(icsOf("UID:r\r\nSUMMARY:R\r\nDUE;VALUE=DATE:20280229\r\nRRULE:FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29\r\n")), "y:02-29",
			"iCalendar skips a year that has no 29 February; here the repeat lands on 28 February instead, so the task comes up there too"},
		{"icalendar from the anchor", FormatICS, string(icsOf("UID:r\r\nSUMMARY:R\r\nDUE;VALUE=DATE:20270130\r\nRRULE:FREQ=MONTHLY\r\n")), "m:30",
			"iCalendar skips a month that has no day 30; here the repeat lands on the last day of that month instead, so the task comes up there too"},
		{"todoist says nothing either way", FormatTodoist, "TYPE,CONTENT,DATE\ntask,A,every 31st\n", "m:31",
			"in a month that has no day 31 the repeat lands on the last day of that month; the file does not say whether the source skips it instead"},
		{"interchange says nothing either way", FormatJSON, `{"format":"tasks-import/1","items":[{"title":"A","due":{"date":"2027-01-31"},"recurrence":[{"frequency":"monthly","days_of_month":[15,31]}]}]}`, "m:15,31",
			"in a month that has no day 31 the repeat lands on the last day of that month; the file does not say whether the source skips it instead"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := mustPreview(t, []byte(test.source), Options{Format: test.format}, Library{}).Proposal.Items[0]
			if item.Recurrence == nil || item.Recurrence.Rule != test.cookie {
				t.Fatalf("recurrence %+v losses %+v", item.Recurrence, item.Losses)
			}
			found := 0
			for _, loss := range item.Losses {
				if loss.Kind == LossChanged && loss.Reason == test.reason && loss.Value != "" {
					found++
				}
			}
			if found != 1 {
				t.Fatalf("losses %+v", item.Losses)
			}
			for _, warning := range item.Warnings {
				if strings.Contains(warning.Message, "last day") {
					t.Fatalf("still a warning: %+v", warning)
				}
			}
		})
	}
	// A day every month has, and the last day by name, change nothing.
	for _, rule := range []string{"FREQ=MONTHLY;BYMONTHDAY=28", "FREQ=MONTHLY;BYMONTHDAY=-1"} {
		item := mustPreview(t, icsOf("UID:r\r\nSUMMARY:R\r\nDUE;VALUE=DATE:20270128\r\nRRULE:"+rule+"\r\n"), Options{}, Library{}).Proposal.Items[0]
		if item.Recurrence == nil || len(item.Losses) != 0 {
			t.Fatalf("%s: %+v %+v", rule, item.Recurrence, item.Losses)
		}
	}
}

// A repeat counted from completion has no dates of its own, so the three the
// preview shows are a projection, and the proposal says what they assume. A
// repeat on fixed dates assumes nothing.
func TestFromCompletionDatesSayWhatTheyAssume(t *testing.T) {
	source := []byte("TYPE,CONTENT,DATE\ntask,Clean,after 10 days\ntask,Water,every 3 days\n")
	items := mustPreview(t, source, Options{}, Library{}).Proposal.Items
	clean, water := items[0].Recurrence, items[1].Recurrence
	if clean == nil || !clean.FromCompletion || clean.NextAssumption == nil || *clean.NextAssumption != NextAssumesOnTime ||
		!strings.Contains(NextAssumesOnTime, "assume the task is completed on the day each one comes due") {
		t.Fatalf("from completion: %+v", clean)
	}
	if water == nil || water.FromCompletion || water.NextAssumption != nil {
		t.Fatalf("fixed: %+v", water)
	}
	// The dates are what that assumption gives: done today, then on each date.
	if strings.Join(clean.Next, ",") != "2026-12-22,2027-01-01,2027-01-11" {
		t.Fatalf("next %v", clean.Next)
	}
}

// Characters that cannot be seen are taken out of a title the way control
// characters are, and the change is reported with the original value. Two
// titles a person reads as the same are compared as the same. Joiners, which
// emoji and several scripts are spelled with, stay in the stored title.
func TestHiddenCharactersAreRemovedFromTitlesAndIgnoredInMatching(t *testing.T) {
	lib := libraryOf(t, libraryFixture)
	source := []byte("- Buy\u200b stamps\n- Post the \u202eparcel\u202c\n- Family \U0001F468\u200d\U0001F469\u200d\U0001F467 trip\n- plain\n")
	proposal := mustPreview(t, source, Options{}, lib).Proposal
	titles := []string{}
	for _, item := range proposal.Items {
		titles = append(titles, item.Title)
	}
	if strings.Join(titles, "|") != "Buy stamps|Post the parcel|Family \U0001F468\u200d\U0001F469\u200d\U0001F467 trip|plain" {
		t.Fatalf("titles %q", titles)
	}
	const reason = "characters that cannot be seen (zero-width, or setting the direction of text) were removed from the title"
	for index, original := range []string{"Buy\u200b stamps", "Post the \u202eparcel\u202c"} {
		losses := proposal.Items[index].Losses
		if len(losses) != 1 || losses[0].Field != "title" || losses[0].Kind != LossChanged || losses[0].Value != original || losses[0].Reason != reason {
			t.Fatalf("item %d losses %+v", index+1, losses)
		}
	}
	if len(proposal.Items[2].Losses) != 0 || len(proposal.Items[3].Losses) != 0 {
		t.Fatalf("a joiner or a plain title was reported: %+v", proposal.Items[2].Losses)
	}
	// Both hidden titles match the library's tasks, which is what a person
	// comparing the two lists by eye would say.
	if got := duplicates(proposal); got != "1:library/title=aaaa0002 2:library/title=aaaa0003" {
		t.Fatalf("duplicates %q", got)
	}
	// A hidden character in a library title does not hide the match either,
	// and a joiner does not make two titles different.
	hidden := libraryOf(t, strings.Replace(libraryFixture, "Post the parcel", "Post the\u2060 par\u200dcel", 1))
	if got := duplicates(mustPreview(t, []byte("- Post the parcel\n"), Options{}, hidden).Proposal); got != "1:library/title=aaaa0003" {
		t.Fatalf("library side: %q", got)
	}
	// A control character and a hidden one are reported each for what it is.
	both := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"Red\u001b[0m \u202eevil","tags":["ho\u200bme"]}]}`), Options{}, Library{}).Proposal.Items[0]
	if both.Title != "Red[0m evil" || strings.Join(both.Tags, ",") != "home" || len(both.Losses) != 3 ||
		both.Losses[0].Reason != "control characters were removed from the title" || both.Losses[1].Reason != reason || both.Losses[2].Field != "tags" {
		t.Fatalf("title %q tags %v losses %+v", both.Title, both.Tags, both.Losses)
	}
	// Notes keep the marks that right-to-left prose is written with.
	notes := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"title":"A","notes":"שלום\u200f, world"}]}`), Options{}, Library{}).Proposal.Items[0]
	if notes.Notes != "שלום\u200f, world" || len(notes.Losses) != 0 {
		t.Fatalf("notes %q losses %+v", notes.Notes, notes.Losses)
	}
}

// overLimit is one file per shape that passes a limit, sized near the largest
// source an import accepts. Each must be refused while it is being read.
func overLimit() []struct {
	name, format, code string
	source             []byte
} {
	size := MaxSourceBytes
	fill := func(head, unit, tail string) []byte {
		return []byte(head + strings.Repeat(unit, (size-len(head)-len(tail))/len(unit)) + tail)
	}
	// distinct fills a cell or a property with labels that all differ.
	distinct := func(limit int, head, before, after, tail string) []byte {
		var out strings.Builder
		out.WriteString(head)
		for index := 0; out.Len() < limit-len(tail)-32; index++ {
			out.WriteString(before + strconv.Itoa(index) + after)
		}
		out.WriteString(tail)
		return []byte(out.String())
	}
	kinds := func() []byte {
		var out strings.Builder
		out.WriteString("BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\n")
		for index := 0; out.Len() < size-64; index++ {
			out.WriteString("X" + strconv.Itoa(index) + ":v\n")
		}
		out.WriteString("END:VTODO\nEND:VCALENDAR\n")
		return []byte(out.String())
	}
	return []struct {
		name, format, code string
		source             []byte
	}{
		{"text: two million bullets", FormatText, RefusalTooManyItems, fill("", "- a\n", "")},
		{"text: unmarked lines", FormatText, RefusalTooManyItems, fill("", "a\n", "")},
		{"text: prose after one task", FormatText, RefusalTooManyReports, fill("- a\n", "b\n", "")},
		{"text: one line of parameters", FormatText, "", fill("- a", " @b", "\n")},
		{"todoist: rows", FormatTodoist, RefusalTooManyItems, fill("TYPE,CONTENT\n", "task,a\n", "")},
		{"todoist: comments", FormatTodoist, RefusalTooManyReports, fill("TYPE,CONTENT\ntask,a\n", "note,b\n", "")},
		{"todoist: one wide row", FormatTodoist, RefusalMalformed, fill("TYPE,CONTENT\ntask,a", ",", "\n")},
		{"todoist: one cell of labels", FormatTodoist, RefusalTooManyReports, distinct(MaxRowBytes, "TYPE,CONTENT\ntask,a", " @b", "", "\n")},
		{"todoist: one cell of megabytes", FormatTodoist, RefusalMalformed, fill("TYPE,CONTENT\ntask,a", " @b c", "\n")},
		{"csv: rows", FormatCSV, RefusalTooManyItems, fill("title\n", "a\n", "")},
		{"csv: unmapped cells", FormatCSV, RefusalTooManyItems, fill("title,x\n", "a,b\n", "")},
		{"csv: one wide header", FormatCSV, RefusalMalformed, fill("title", ",", "\na\n")},
		{"csv: one cell of tags", FormatCSV, RefusalTooManyReports, distinct(MaxRowBytes, "title,tags\na,\"", "b", ",", "\"\n")},
		{"csv: one cell of megabytes", FormatCSV, RefusalMalformed, fill("title,tags\na,\"", "b c,\n", "\"\n")},
		{"json: items", FormatJSON, RefusalTooManyItems, fill(`{"format":"tasks-import/1","items":[`, `{"title":"a"},`, `{"title":"a"}]}`)},
		{"json: checklist entries", FormatJSON, RefusalTooManyItems, fill(`{"format":"tasks-import/1","items":[{"title":"a","checklist":[`, `{"title":"a"},`, `{"title":"a"}]}]}`)},
		{"json: children", FormatJSON, RefusalTooManyItems, fill(`{"format":"tasks-import/1","items":[{"title":"a","children":[`, `{"title":"a"},`, `{"title":"a"}]}]}`)},
		{"json: tags on one item", FormatJSON, RefusalMalformed, fill(`{"format":"tasks-import/1","items":[{"title":"a","tags":[`, `"b c",`, `"d"]}]}`)},
		{"json: alarms on one item", FormatJSON, RefusalMalformed, fill(`{"format":"tasks-import/1","items":[{"title":"a","alarms":[`, `{},`, `{}]}]}`)},
		{"json: one huge rule", FormatJSON, RefusalMalformed, fill(`{"format":"tasks-import/1","items":[{"title":"a","recurrence":[{"frequency":"daily","days_of_week":[`, `{},`, `{}]}]}]}`)},
		{"json: trailing value", FormatJSON, RefusalMalformed, fill(`{"format":"tasks-import/1","items":[{"title":"a"}]} [`, `{},`, `{}]`)},
		{"ics: to-dos", FormatICS, RefusalTooManyItems, fill("BEGIN:VCALENDAR\n", "BEGIN:VTODO\nEND:VTODO\n", "END:VCALENDAR\n")},
		{"ics: properties with no field", FormatICS, RefusalTooManyReports, kinds()},
		{"ics: rules on one to-do", FormatICS, "", fill("BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\n", "RRULE:FREQ=DAILY\n", "END:VTODO\nEND:VCALENDAR\n")},
		{"ics: categories on one to-do", FormatICS, RefusalTooManyReports, distinct(size, "BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\nCATEGORIES:a", ",b", "", "\nEND:VTODO\nEND:VCALENDAR\n")},
		{"ics: one property of megabytes", FormatICS, "", fill("BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\nATTACH;ENCODING=BASE64:", "QUJD", "\nEND:VTODO\nEND:VCALENDAR\n")},
		{"ics: one category many times", FormatICS, "", fill("BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\nCATEGORIES:a", ",b c", "\nEND:VTODO\nEND:VCALENDAR\n")},
		{"ics: one rule of semicolons", FormatICS, "", fill("BEGIN:VCALENDAR\nBEGIN:VTODO\nSUMMARY:x\nRRULE:FREQ=DAILY", ";", "\nEND:VTODO\nEND:VCALENDAR\n")},
	}
}

// allocated is how many bytes a function allocates in total. It bounds the
// peak from above: whatever was live at the worst moment was allocated.
func allocated(run func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A file that passes a limit is refused as it is read, not after all of it
// has been turned into rows, lines and nodes. Before this, an 8 MiB list of
// two million bullets allocated 930 MB and the other formats between 400 MB
// and 6.8 GB before the same refusal. Every refused shape now allocates
// under 52 MB in total, most of them a few MB, so the ceiling is set a
// little above the worst and far below what any of them cost before: a
// parser that goes back to reading the whole file first fails here in every
// format.
//
// The shapes that are not refused are one enormous item, which is allowed.
// Those are copied by each stage that handles the item, so they have their
// own, looser ceiling; what it holds is that the cost stays a small multiple
// of the file and does not grow with the number of labels or rules in it.
func TestAnOverLimitFileIsRefusedWithoutBeingReadIntoMemory(t *testing.T) {
	const refused, whole = 64 << 20, 176 << 20
	for _, test := range overLimit() {
		t.Run(test.name, func(t *testing.T) {
			var refusal *Refusal
			var plan *Plan
			bytes := allocated(func() {
				plan, refusal = Preview(test.source, Options{Format: test.format}, testEnv, Library{})
			})
			code := ""
			if refusal != nil {
				code = refusal.Code
			}
			t.Logf("%8d bytes of source, %5.1f MB allocated, %s", len(test.source), float64(bytes)/(1<<20), code)
			if code != test.code {
				t.Fatalf("refusal %+v, want %q", refusal, test.code)
			}
			ceiling := uint64(refused)
			if test.code == "" {
				ceiling = whole
				if plan == nil || len(plan.Proposal.Items) != 1 {
					t.Fatalf("plan %+v", plan)
				}
			}
			if bytes > ceiling && !raceDetector {
				t.Fatalf("allocated %d bytes, ceiling %d", bytes, ceiling)
			}
		})
	}
}

// The limits themselves: a file at a limit is read, one past it is refused.
func TestReportAndWidthLimits(t *testing.T) {
	prose := func(lines int) []byte { return []byte("- a\n" + strings.Repeat("b\n", lines)) }
	// Each loose line is one warning and one loss.
	if plan := mustPreview(t, prose(MaxReports/2), Options{}, Library{}); plan.Proposal.Counts.Losses != MaxReports/2 || plan.Proposal.Counts.Warnings != MaxReports/2 {
		t.Fatalf("at the limit: %+v", plan.Proposal.Counts)
	}
	_, refusal := Preview(prose(MaxReports/2+1), Options{}, testEnv, Library{})
	if refusal == nil || refusal.Code != RefusalTooManyReports || !strings.Contains(refusal.Message, "100000") {
		t.Fatalf("one past the limit: %+v", refusal)
	}
	wide := func(columns int) []byte {
		return []byte("title" + strings.Repeat(",", columns-1) + "\na\n")
	}
	if plan := mustPreview(t, wide(MaxColumns), Options{Format: FormatCSV}, Library{}); len(plan.Proposal.Columns) != MaxColumns {
		t.Fatalf("at the width limit: %d columns", len(plan.Proposal.Columns))
	}
	_, refusal = Preview(wide(MaxColumns+1), Options{Format: FormatCSV}, testEnv, Library{})
	if refusal == nil || refusal.Code != RefusalMalformed || refusal.Line != 1 || !strings.Contains(refusal.Message, "more than 1000 columns") {
		t.Fatalf("one past the width limit: %+v", refusal)
	}
	// A delimiter inside quotes is text, on any line.
	quoted := []byte("title,notes\na,\"" + strings.Repeat(",", 5000) + "\"\n")
	if plan := mustPreview(t, quoted, Options{Format: FormatCSV}, Library{}); len(plan.Proposal.Items[0].Notes) != 5000 {
		t.Fatal("a quoted cell of commas was counted as columns")
	}
	// A task keeps a bounded number of tags, and says which it left out.
	tags := make([]string, MaxTags+2)
	for index := range tags {
		tags[index] = "t" + strconv.Itoa(index)
	}
	item := mustPreview(t, []byte("- a @tags("+strings.Join(tags, ",")+")\n"), Options{}, Library{}).Proposal.Items[0]
	if len(item.Tags) != MaxTags || lossLines(item.Losses) != "@tags=t50 (dropped); @tags=t51 (dropped)" {
		t.Fatalf("%d tags, losses %s", len(item.Tags), lossLines(item.Losses))
	}
}

// A legitimate file of 5,000 tasks, for the memory the report quotes.
func TestFiveThousandTasksStayWithinTheirMemory(t *testing.T) {
	var source strings.Builder
	source.WriteString("TYPE,CONTENT,DESCRIPTION,PRIORITY,INDENT,AUTHOR,RESPONSIBLE,DATE,DATE_LANG,TIMEZONE\n")
	for project := 0; project < 50; project++ {
		source.WriteString("section,Project " + strconv.Itoa(project) + ",,,,,,,,\n")
		for task := 0; task < 100; task++ {
			number := strconv.Itoa(project*100 + task)
			source.WriteString("task,Task number " + number + " @label" + strconv.Itoa(task%7) + ",Notes for task " + number + ".," +
				strconv.Itoa(task%4+1) + "," + strconv.Itoa(task%3+1) + ",Sample User (1000001),,every " + strconv.Itoa(task%9+2) + " days,en,Europe/London\n")
		}
	}
	text := []byte(source.String())
	var plan *Plan
	var refusal *Refusal
	bytes := allocated(func() { plan, refusal = Preview(text, Options{}, testEnv, Library{}) })
	if refusal != nil || plan.Proposal.Counts.Tasks != 5000 || plan.Proposal.Counts.Projects != 50 {
		t.Fatalf("refusal %+v", refusal)
	}
	t.Logf("%d bytes of source, %d items: %.1f MB allocated to read and plan", len(text), len(plan.Proposal.Items), float64(bytes)/(1<<20))
	if bytes > 96<<20 && !raceDetector {
		t.Fatalf("allocated %d bytes for a legitimate file", bytes)
	}
}
