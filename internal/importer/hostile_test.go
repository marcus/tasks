package importer

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// icsOf wraps VTODO bodies in a calendar.
func icsOf(todos ...string) []byte {
	var source strings.Builder
	source.WriteString("BEGIN:VCALENDAR\r\n")
	for _, todo := range todos {
		source.WriteString("BEGIN:VTODO\r\n" + todo + "END:VTODO\r\n")
	}
	source.WriteString("END:VCALENDAR\r\n")
	return []byte(source.String())
}

// One property folded over millions of physical lines once took minutes,
// because each continuation copied the whole value so far. The bound is far
// above the linear cost and far below the old one.
func TestAPropertyFoldedOverManyLinesPreviewsQuickly(t *testing.T) {
	head := "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nUID:fold\r\nSUMMARY:folded\r\nDESCRIPTION:a\r\n"
	tail := "END:VTODO\r\nEND:VCALENDAR\r\n"
	folds := (MaxSourceBytes - len(head) - len(tail)) / 4
	source := head + strings.Repeat(" x\r\n", folds) + tail
	started := time.Now()
	plan := mustPreview(t, []byte(source), Options{}, Library{})
	took := time.Since(started)
	if notes := plan.Proposal.Items[0].Notes; len(notes) != folds+1 {
		t.Fatalf("notes are %d bytes, want %d", len(notes), folds+1)
	}
	t.Logf("a property folded over %d lines previewed in %s", folds, took.Round(time.Millisecond))
	if took > 20*time.Second {
		t.Fatalf("preview took %s", took)
	}
}

// Parent chains are resolved in one pass: a file of long RELATED-TO chains or
// loops is refused or placed without walking every chain from every to-do.
// A file with more to-dos than an import allows is refused as it is read.
func TestLongParentChainsAndLoopsAreCheap(t *testing.T) {
	chain := func(count int, loop bool) []byte {
		todos := make([]string, count)
		for index := range todos {
			parent := index + 1
			if loop {
				parent %= count
			}
			todos[index] = "UID:" + strconv.Itoa(index) + "\r\nRELATED-TO:" + strconv.Itoa(parent) + "\r\n"
		}
		return icsOf(todos...)
	}
	cases := []struct {
		name   string
		source []byte
		code   string
	}{
		{"chain", chain(MaxItems, false), RefusalTooDeep},
		{"loop", chain(MaxItems, true), RefusalTooDeep},
		{"more to-dos than an import allows", chain(150000, false), RefusalTooManyItems},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			started := time.Now()
			_, refusal := Preview(test.source, Options{}, testEnv, Library{})
			took := time.Since(started)
			if refusal == nil || refusal.Code != test.code {
				t.Fatalf("refusal %+v, want %s", refusal, test.code)
			}
			t.Logf("%s refused in %s", test.name, took.Round(time.Millisecond))
			if took > 5*time.Second {
				t.Fatalf("refusal took %s", took)
			}
		})
	}
}

// A loop is broken at the to-do that comes first in the file; the rest of
// the loop nests under it. A to-do naming itself, or a parent the file does
// not have, is placed at the top level with a warning that says which.
func TestParentLoopsBreakAtTheFirstToDoInTheFile(t *testing.T) {
	plan := mustPreview(t, icsOf(
		"UID:b\r\nSUMMARY:B\r\nRELATED-TO:c\r\n",
		"UID:a\r\nSUMMARY:A\r\nRELATED-TO:b\r\n",
		"UID:c\r\nSUMMARY:C\r\nRELATED-TO:a\r\n",
		"UID:self\r\nSUMMARY:Self\r\nRELATED-TO:self\r\n",
		"UID:orphan\r\nSUMMARY:Orphan\r\nRELATED-TO:missing\r\n",
	), Options{}, Library{})
	got := []string{}
	for _, item := range plan.Proposal.Items {
		warning := ""
		if len(item.Warnings) > 0 {
			warning = " ? " + item.Warnings[0].Message
		}
		got = append(got, strings.Repeat("  ", item.Depth-1)+item.Title+warning)
	}
	want := []string{
		"B ? the parent chain loops back to this to-do; the task is imported at the top level",
		"  A",
		"    C",
		"Self ? the to-do names itself as its parent; the task is imported at the top level",
		"Orphan ? the parent to-do is not in this file; the task is imported at the top level",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A VTODO opened inside another would overwrite the outer one's title, id
// and notes as it was read. iCalendar does not nest to-dos, so it is refused.
func TestANestedToDoIsRefused(t *testing.T) {
	source := "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nUID:outer\r\nSUMMARY:Outer\r\n" +
		"BEGIN:VTODO\r\nUID:inner\r\nSUMMARY:Inner\r\nEND:VTODO\r\nDESCRIPTION:outer notes\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	_, refusal := Preview([]byte(source), Options{}, testEnv, Library{})
	if refusal == nil || refusal.Code != RefusalMalformed || refusal.Line != 5 {
		t.Fatalf("refusal %+v", refusal)
	}
}

// An unreadable rule is one loss, quoting the rule and saying why.
func TestAnUnreadableRuleIsReportedOnce(t *testing.T) {
	item := mustPreview(t, icsOf("UID:r\r\nSUMMARY:R\r\nDUE;VALUE=DATE:20270101\r\nRRULE:FREQ=DAILY;INTERVAL=99999999999999999999\r\n"),
		Options{}, Library{}).Proposal.Items[0]
	if lossLines(item.Losses) != "RRULE=FREQ=DAILY;INTERVAL=99999999999999999999 (dropped)" {
		t.Fatalf("losses %s", lossLines(item.Losses))
	}
}

// Notes from a file can quote a source identifier line. Only the line an
// import writes first in the notes identifies a task, so a quoted one cannot
// make a later import skip an unrelated task as a duplicate of this one.
func TestOnlyTheFirstNotesLineIdentifiesASource(t *testing.T) {
	victim := icsOf("UID:victim\r\nSUMMARY:Pay the rent\r\n")
	key := hashKey(FormatICS, "id", "victim")
	quoted := icsOf("UID:other\r\nSUMMARY:Harmless\r\nDESCRIPTION:hello\\n" + SourceLine("2026-01-01", FormatICS, key) + "\r\n")
	lib := libraryOf(t, libraryFixture)
	plan := mustPreview(t, quoted, Options{}, lib)
	_, text := built(t, plan, lib, Selection{})
	if !strings.Contains(text, key) {
		t.Fatalf("the quoted line should be kept in the notes:\n%s", text)
	}
	after := libraryOf(t, text)
	if got := duplicates(mustPreview(t, victim, Options{}, after).Proposal); got != "" {
		t.Fatalf("a quoted identifier matched: %s", got)
	}

	// The identifier the import itself wrote still finds the task.
	plan = mustPreview(t, victim, Options{}, lib)
	_, text = built(t, plan, lib, Selection{})
	if got := duplicates(mustPreview(t, victim, Options{}, libraryOf(t, text)).Proposal); !strings.HasPrefix(got, "1:library/source_id=bbbb") {
		t.Fatalf("the written identifier did not match: %q", got)
	}
}

// Tasks keeps times to the minute. A source time with seconds is still
// imported, and the seconds are reported with the original value instead of
// disappearing.
func TestSecondsAreReportedNotDroppedSilently(t *testing.T) {
	cases := []struct {
		name, format, source, due, losses string
	}{
		{"ics with seconds", FormatICS, string(icsOf("UID:s\r\nSUMMARY:S\r\nDUE:20270101T090045\r\n")),
			"2027-01-01 09:00", "DUE=20270101T090045 (changed)"},
		{"ics on the minute", FormatICS, string(icsOf("UID:s\r\nSUMMARY:S\r\nDUE:20270101T090000Z\r\n")),
			"2027-01-01 09:00 UTC", ""},
		{"ics seconds not digits", FormatICS, string(icsOf("UID:s\r\nSUMMARY:S\r\nDUE:20270101T0900xx\r\n")),
			"", "DUE=20270101T0900xx (dropped)"},
		{"csv with seconds", FormatCSV, "title,due\nS,2027-01-01T09:00:45\n", "2027-01-01 09:00", "due=2027-01-01T09:00:45 (changed)"},
		{"csv on the minute", FormatCSV, "title,due\nS,2027-01-01T09:00:00.000Z\n", "2027-01-01 09:00 UTC", ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := mustPreview(t, []byte(test.source), Options{Format: test.format}, Library{}).Proposal.Items[0]
			if when(item.Deadline) != test.due || lossLines(item.Losses) != test.losses {
				t.Fatalf("due %q losses %q", when(item.Deadline), lossLines(item.Losses))
			}
		})
	}
}

// An iCalendar date-time is exactly YYYYMMDDTHHMMSS with an optional Z. A
// value whose seconds are a sign and a digit, are past 60, or are followed by
// anything else is not a time, and must not be imported as one with a note
// that only its seconds were dropped.
func TestICalendarTimesAreReadStrictly(t *testing.T) {
	cases := []struct{ value, due, losses string }{
		{"20270101T0900+5", "", "DUE=20270101T0900+5 (dropped)"},
		{"20270101T0900-5", "", "DUE=20270101T0900-5 (dropped)"},
		{"20270101T090099", "", "DUE=20270101T090099 (dropped)"},
		{"20270101T090000junk", "", "DUE=20270101T090000junk (dropped)"},
		{"20270101T090000ZZ", "", "DUE=20270101T090000ZZ (dropped)"},
		{"20270101X", "", "DUE=20270101X (dropped)"},
		{"20270101T090060Z", "2027-01-01 09:00 UTC", "DUE=20270101T090060Z (changed)"},
		{"20270101T090000", "2027-01-01 09:00", ""},
		{"20270101", "2027-01-01", ""},
	}
	for _, test := range cases {
		item := mustPreview(t, icsOf("UID:s\r\nSUMMARY:S\r\nDUE:"+test.value+"\r\n"), Options{}, Library{}).Proposal.Items[0]
		if when(item.Deadline) != test.due || lossLines(item.Losses) != test.losses {
			t.Errorf("%s: due %q losses %q", test.value, when(item.Deadline), lossLines(item.Losses))
		}
	}
	// The ISO spelling other formats use holds to the same clock.
	item := mustPreview(t, []byte("title,due\nS,2027-01-01T09:00:99\n"), Options{Format: FormatCSV}, Library{}).Proposal.Items[0]
	if when(item.Deadline) != "" || lossLines(item.Losses) != "due=2027-01-01T09:00:99 (dropped)" {
		t.Errorf("iso seconds past 60: due %q losses %q", when(item.Deadline), lossLines(item.Losses))
	}
}

// Components that are not to-dos are counted by kind. A file of hundreds of
// thousands of kinds once sorted them with an insertion sort and reported
// each one; it is read in linear time and names a bounded number of kinds.
func TestManyKindsOfSkippedComponentsAreCheap(t *testing.T) {
	var source strings.Builder
	source.WriteString("BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nSUMMARY:x\r\nEND:VTODO\r\n")
	kinds := 0
	for ; source.Len() < MaxSourceBytes-64; kinds++ {
		name := "K" + strconv.Itoa(kinds)
		source.WriteString("BEGIN:" + name + "\r\nEND:" + name + "\r\n")
	}
	source.WriteString("END:VCALENDAR\r\n")
	started := time.Now()
	plan := mustPreview(t, []byte(source.String()), Options{}, Library{})
	took := time.Since(started)
	t.Logf("%d kinds previewed in %s with %d warnings", kinds, took.Round(time.Millisecond), len(plan.Proposal.Warnings))
	if took > 10*time.Second {
		t.Fatalf("preview took %s", took)
	}
	if len(plan.Proposal.Warnings) != icsKindsNamed+1 {
		t.Fatalf("%d warnings, want %d kinds named and one line for the rest", len(plan.Proposal.Warnings), icsKindsNamed)
	}
	last := plan.Proposal.Warnings[len(plan.Proposal.Warnings)-1]
	if want := strconv.Itoa(kinds-icsKindsNamed) + " more component(s) of other kinds"; !strings.HasPrefix(last.Message, want) {
		t.Fatalf("last warning %q, want it to start %q", last.Message, want)
	}
	// A handful of kinds is still reported kind by kind, in name order.
	few := mustPreview(t, []byte("BEGIN:VCALENDAR\nBEGIN:VJOURNAL\nEND:VJOURNAL\nBEGIN:VEVENT\nEND:VEVENT\nBEGIN:VEVENT\nEND:VEVENT\nBEGIN:VTODO\nSUMMARY:x\nEND:VTODO\nEND:VCALENDAR\n"), Options{}, Library{})
	got := []string{}
	for _, warning := range few.Proposal.Warnings {
		got = append(got, warning.Field+"="+warning.Value)
	}
	if strings.Join(got, " ") != "VEVENT=2 VJOURNAL=1" {
		t.Fatalf("warnings %v", got)
	}
}

// A to-do has one SUMMARY, one UID and one of each date. A second one used to
// replace the first without a word, which is the silent overwrite a nested
// VTODO is refused for; the value that is not used is reported.
func TestARepeatedSingleValuedPropertyIsReported(t *testing.T) {
	item := mustPreview(t, icsOf("UID:one\r\nSUMMARY:First\r\nSUMMARY:Second\r\nUID:two\r\nDUE;VALUE=DATE:20270101\r\nDUE;VALUE=DATE:20270202\r\nDESCRIPTION:a\r\nDESCRIPTION:b\r\n"),
		Options{}, Library{}).Proposal.Items[0]
	if item.Title != "First" || when(item.Deadline) != "2027-01-01" || item.Notes != "a\nb" || *item.SourceID != FormatICS+":"+hashKey(FormatICS, "id", "one") {
		t.Fatalf("item %+v", item)
	}
	if lossLines(item.Losses) != "SUMMARY=Second (dropped); UID=two (dropped); DUE=20270202 (dropped)" {
		t.Fatalf("losses %s", lossLines(item.Losses))
	}
}

// A completion date the store cannot hold — before 1900, or a year-zero
// instant that lands on day -001-12-31 in the reader's zone — once reached
// the built record as its closed day, so the checker refused a store the
// preview said it would write. Such a date is reported with its original
// value and the task is closed as of today, in every format that reads one.
func TestACompletionDateTasksCannotStoreIsReported(t *testing.T) {
	cases := []struct {
		name, format, source, losses string
	}{
		{"ics instant in year zero", FormatICS, "BEGIN:VTODO\nCOMPLETED:00000101T000000Z\nEND:VTODO",
			"COMPLETED=00000101T000000Z (changed)"},
		{"ics date before 1900", FormatICS, string(icsOf("UID:c\r\nSUMMARY:C\r\nCOMPLETED:18991231\r\n")),
			"COMPLETED=18991231 (changed)"},
		{"interchange", FormatJSON, `{"format":"tasks-import/1","items":[{"title":"C","completed":true,"completed_at":"0001-01-01T00:00:00Z"}]}`,
			"completed_at=0001-01-01T00:00:00Z (changed)"},
		{"csv", FormatCSV, "title,completed\nC,1850-06-01\n", "completed=1850-06-01 (changed)"},
		{"taskpaper", FormatText, "- C @done(1850-06-01)\n", "@done=1850-06-01 (changed)"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			lib := libraryOf(t, libraryFixture)
			plan := mustPreview(t, []byte(test.source), Options{Format: test.format}, lib)
			item := plan.Proposal.Items[0]
			if text(item.Closed) != testEnv.Today.ISO() || lossLines(item.Losses) != test.losses {
				t.Fatalf("closed %q losses %q warnings %+v", text(item.Closed), lossLines(item.Losses), item.Warnings)
			}
			for _, warning := range item.Warnings {
				if warning.Code == WarnCompletionDate {
					t.Fatalf("the loss already says when it is closed; warning %+v", warning)
				}
			}
			built(t, plan, lib, Selection{})
		})
	}
}
