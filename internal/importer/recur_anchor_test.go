package importer

import (
	"github.com/marcus/tasks/internal/record"
	"strings"
	"testing"
)

func TestInterchangeRecurrenceStartAnchorPersists(t *testing.T) {
	source := `{"format":"tasks-import/1","items":[{"title":"Window","start":{"date":"2026-12-06"},"due":{"date":"2026-12-07"},"recur_anchor":"scheduled","recurrence":[{"frequency":"monthly","from_completion":true}]}]}`
	lib := libraryOf(t, libraryFixture)
	plan := mustPreview(t, []byte(source), Options{}, lib)
	if got := plan.Proposal.Items[0].Recurrence; got == nil || got.Anchor != "scheduled" {
		t.Fatalf("preview %+v", got)
	}
	_, text := built(t, plan, lib, Selection{})
	if !strings.Contains(text, `"recur":".+1m","recur_anchor":"scheduled"`) {
		t.Fatal(text)
	}
	for _, source := range []string{`{"format":"tasks-import/1","items":[{"title":"Bad","recur_anchor":"scheduled"}]}`, `{"format":"tasks-import/1","items":[{"title":"Bad","recur_anchor":"deadline","recurrence":[{"frequency":"daily"}]}]}`} {
		if _, refusal := Preview([]byte(source), Options{}, testEnv, lib); refusal == nil {
			t.Fatal("bad anchor accepted")
		}
	}
}

func TestContainerFillKeepsAndReportsItsOwnRepeatAnchor(t *testing.T) {
	source := []byte(strings.Replace(tripSource, `"recurrence":[`, `"recur_anchor":"scheduled","recurrence":[`, 1))
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2"}})
	theirs := replaced(t, partly, "Plan the trip", func(row *record.Record) {
		row.SetString("deadline", "2027-02-01")
		row.SetString("recur", "y:01-10")
	})
	plan := planned(t, source, Options{}, libraryOf(t, theirs), Selection{})
	if got := fills(plan.Proposal); !strings.Contains(got, "recurrence") {
		t.Fatalf("anchor mismatch not reported: %s", got)
	}
	found := false
	for _, loss := range plan.Proposal.Items[0].Losses {
		if loss.Field == "recurrence" && strings.Contains(loss.Reason, "anchor") {
			found = true
		}
	}
	if !found {
		t.Fatal(plan.Proposal.Items[0].Losses)
	}
	_, text := builtAgain(t, plan, libraryOf(t, theirs), Selection{})
	if titled(t, text, "Plan the trip").String("recur_anchor") != "" {
		t.Fatal("fill overwrote own default anchor")
	}
}
