package store

import (
	"strings"
	"testing"
)

func TestScheduledRecurrenceAnchorRollsStartAndKeepsDeadlineOffset(t *testing.T) {
	for _, tc := range []struct{ cookie, start, due, nextStart, nextDue string }{
		{".+1m", "2026-12-06", "2026-12-07", "2027-01-06", "2027-01-07"},
		{"+1m", "2026-11-30", "2026-12-02", "2026-12-30", "2027-01-01"},
		{"++1m", "2026-10-06", "2026-10-07", "2027-01-06", "2027-01-07"},
		{"w:mon", "2026-11-01", "2026-11-03", "2026-12-07", "2026-12-09"},
		{"+w:mon", "2026-11-01", "2026-11-03", "2026-11-02", "2026-11-04"},
		{"m:15", "2026-11-01", "2026-11-03", "2026-12-15", "2026-12-17"},
	} {
		t.Run(tc.cookie, func(t *testing.T) {
			target, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"`+tc.start+`","deadline":"`+tc.due+`","recur":"`+tc.cookie+`","recur_anchor":"scheduled"}
`)
			before := readStore(t, target)
			expected, _ := target.ExpectedFor("aa000010", FieldState)
			result := target.Patch(PatchRequest{ID: "aa000010", Field: FieldState, Value: TextValue("DONE"), Expected: expected, Today: "2026-12-06"})
			mustOK(t, result)
			got := line(t, target, "aa000010")
			if !strings.Contains(got, `"scheduled":"`+tc.nextStart+`"`) || !strings.Contains(got, `"deadline":"`+tc.nextDue+`"`) || !strings.Contains(got, `"recur":"`+tc.cookie+`","recur_anchor":"scheduled"`) {
				t.Fatal(got)
			}
			if result.Summary.From != tc.start || result.Summary.To != tc.nextStart {
				t.Fatalf("roll summary: %+v", result.Summary)
			}
			assertChecked(t, target)
			if status, _ := target.HistoryStep(-1); status != HistoryOK || readStore(t, target) != before {
				t.Fatal("undo did not restore anchor and dates")
			}
		})
	}
}

func TestRecurAnchorCreatePatchClearAndRevision(t *testing.T) {
	target, _ := writerFixture(t, fixtureStore)
	command := CreateCommand{Title: "Window", Scheduled: isoValue(t, "2026-12-06"), HasScheduled: true, Deadline: isoValue(t, "2026-12-07"), HasDeadline: true, Recurrence: ".+1m", RecurAnchor: "scheduled"}
	result := mustOK(t, target.CreateTask(command, "2026-12-06"))
	id := result.TouchedIDs[0]
	if !strings.Contains(line(t, target, id), `"recur":".+1m","recur_anchor":"scheduled"`) {
		t.Fatal(line(t, target, id))
	}
	old, _ := target.TaskRevision(id)
	mustOK(t, patch(t, target, id, FieldRecurAnchor, NoValue()))
	next, _ := target.TaskRevision(id)
	if old == next {
		t.Fatal("anchor change did not invalidate revision")
	}
	mustOK(t, patch(t, target, id, FieldRecurAnchor, TextValue("scheduled")))
	mustOK(t, patch(t, target, id, FieldRecurrence, NoValue()))
	if strings.Contains(line(t, target, id), `"recur_anchor"`) {
		t.Fatal("cleared recurrence kept anchor")
	}
	mustInvalid(t, patch(t, target, id, FieldRecurAnchor, TextValue("scheduled")), "recur_anchor requires recur")
	mustInvalid(t, patch(t, target, id, FieldRecurAnchor, TextValue("deadline")), "recur_anchor must be scheduled or cleared")
	command.Recurrence = ""
	if got := target.CreateTask(command, "2026-12-06"); got.Status != MutationInvalid {
		t.Fatalf("orphan anchor: %+v", got)
	}
}

func TestRecurAnchorClearsWhenLastDateCleared(t *testing.T) {
	target, _ := writerFixture(t, fixtureStore)
	result := mustOK(t, target.CreateTask(CreateCommand{Title: "Repeat", Recurrence: ".+1w", RecurAnchor: "scheduled"}, "2026-12-06"))
	id := result.TouchedIDs[0]
	mustOK(t, patch(t, target, id, FieldScheduled, NoValue()))
	if got := line(t, target, id); strings.Contains(got, `"recur"`) || strings.Contains(got, `"recur_anchor"`) {
		t.Fatal(got)
	}
}

func TestScheduledAnchorRefusesPairedDateOutsideStorageRange(t *testing.T) {
	target, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"9999-12-30","deadline":"9999-12-31","recur":"+1d","recur_anchor":"scheduled"}
`)
	before := readStore(t, target)
	if got := patch(t, target, "aa000010", FieldState, TextValue("DONE")); got.OK() {
		t.Fatalf("out of range roll accepted: %+v", got)
	}
	if readStore(t, target) != before {
		t.Fatal("refused roll changed bytes")
	}
}

func TestAtomicRecurrenceAndAnchorUseTheFinalCombination(t *testing.T) {
	target, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"2028-01-01","deadline":"2029-01-01"}
`)
	result := target.ApplyChangeset(Changeset{ID: "aa000010", Today: "2026-12-06", Changes: []Change{{FieldRecurAnchor, TextValue("scheduled")}, {FieldRecurrence, TextValue("2y:02:5fri")}}})
	mustOK(t, result)
	before := readStore(t, target)
	result = patch(t, target, "aa000010", FieldRecurAnchor, NoValue())
	if result.Status != MutationInvalid || !strings.Contains(result.FirstError(), "no occurrence") {
		t.Fatalf("invalid default anchor accepted: %+v", result)
	}
	if readStore(t, target) != before {
		t.Fatal("invalid default anchor changed bytes")
	}
}

func TestScheduledAnchorSkipsDSTGapsInEitherPairedTime(t *testing.T) {
	target, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"2027-03-26","scheduled_time":{"local":"01:30","timezone":"Europe/London"},"deadline":"2027-03-27","deadline_time":{"local":"01:30","timezone":"Europe/London"},"recur":"+1d","recur_anchor":"scheduled"}
`)
	mustOK(t, patch(t, target, "aa000010", FieldState, TextValue("DONE")))
	got := line(t, target, "aa000010")
	if !strings.Contains(got, `"scheduled":"2027-03-29"`) || !strings.Contains(got, `"deadline":"2027-03-30"`) || strings.Count(got, `"timezone":"Europe/London"`) != 2 {
		t.Fatal(got)
	}
}

// Review P2: clearing the start date moves a start-anchored repeat onto the
// deadline. The repeat must still reach an occurrence from there, as for any
// other date, cookie or anchor edit.
func TestClearingTheStartDateRechecksTheDeadlineAnchor(t *testing.T) {
	target, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"2028-01-01","deadline":"2029-01-01","recur":"2y:02:5fri","recur_anchor":"scheduled"}
`)
	before := readStore(t, target)
	expected, _ := target.ExpectedFor("aa000010", FieldDateClear)
	result := target.Patch(PatchRequest{ID: "aa000010", Field: FieldDateClear, Value: TextValue("scheduled"), Expected: expected, Today: "2026-12-06"})
	if result.Status != MutationInvalid || !strings.Contains(result.FirstError(), "no occurrence") {
		t.Fatalf("undate onto an unreachable deadline anchor = %+v", result)
	}
	if readStore(t, target) != before {
		t.Fatal("a refused undate changed bytes")
	}
	// The same move through a changeset is checked on the final record too.
	result = target.ApplyChangeset(Changeset{ID: "aa000010", Today: "2026-12-06",
		Changes: []Change{{FieldTitle, TextValue("Window!")}, {FieldDateClear, TextValue("scheduled")}}})
	if result.Status != MutationInvalid || !strings.Contains(result.FirstError(), "no occurrence") {
		t.Fatalf("changeset undate onto an unreachable deadline anchor = %+v", result)
	}
}

// Review P1: an older Tasks cleared the repeat and kept recur_anchor. This
// engine's next edit of the task drops the orphan, so a repeat set later is
// anchored by the deadline unless the write chooses the start date itself.
func TestOrphanedRecurAnchorIsDroppedOnEdit(t *testing.T) {
	const orphan = `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Window","scheduled":"2026-12-06","deadline":"2026-12-07","recur_anchor":"scheduled"}
`
	target, _ := writerFixture(t, orphan)
	mustOK(t, patch(t, target, "aa000010", FieldTitle, TextValue("Window!")))
	if got := line(t, target, "aa000010"); strings.Contains(got, "recur_anchor") {
		t.Fatalf("orphan kept after an edit: %s", got)
	}

	revived, _ := writerFixture(t, orphan)
	mustOK(t, patch(t, revived, "aa000010", FieldRecurrence, TextValue(".+1w")))
	if got := line(t, revived, "aa000010"); strings.Contains(got, "recur_anchor") {
		t.Fatalf("setting a repeat revived the orphaned anchor: %s", got)
	}

	chosen, _ := writerFixture(t, orphan)
	mustOK(t, chosen.ApplyChangeset(Changeset{ID: "aa000010", Today: "2026-12-06",
		Changes: []Change{{FieldRecurrence, TextValue(".+1w")}, {FieldRecurAnchor, TextValue("scheduled")}}}))
	if got := line(t, chosen, "aa000010"); !strings.Contains(got, `"recur":".+1w","recur_anchor":"scheduled"`) {
		t.Fatalf("an explicit anchor was dropped: %s", got)
	}
}
