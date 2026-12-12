package store

import (
	"testing"

	"github.com/marcus/tasks/internal/temporal"
)

// A two-step chain can circle back to the same day and same state.
// A retry carrying an earlier field baseline must still lose.
func TestChainRejectsStaleCompletionAfterSameDayWrap(t *testing.T) {
	const today = "2026-06-11"
	const fixture = `{"type":"meta","version":2}
{"type":"task","id":"00000001","state":"TODO","title":"A","scheduled":"2026-06-11"}
{"type":"task","id":"00000002","state":"TODO","title":"B"}
`
	writer, _ := writerFixture(t, fixture)
	day, _ := temporal.ParseDate(today)
	token, err := writer.StoreRevision()
	if err != nil {
		t.Fatal(err)
	}
	preChain, _ := writer.ExpectedFor("00000001", FieldState)
	mustOK(t, writer.ChangeChain(ChainChange{ID: "00000001", Steps: []ChainStep{{ID: "00000001"}, {ID: "00000002"}}, ExpectedRevision: token}, day))
	complete := func(id, baseline string) MutationResult {
		return writer.PatchTask(id, FieldState, "DONE", baseline, "", today)
	}
	if got := complete("00000001", preChain); got.Status != MutationConflict {
		t.Fatalf("a completion before linking took effect: %v", got.Status)
	}
	current, _ := writer.ExpectedFor("00000001", FieldState)
	mustOK(t, complete("00000001", current))
	next, _ := writer.ExpectedFor("00000002", FieldState)
	mustOK(t, complete("00000002", next))
	before, _ := writer.StoreRevision()
	if got := complete("00000001", current); got.Status != MutationConflict {
		t.Fatalf("same-day retry took effect: %v", got.Status)
	}
	if after, _ := writer.StoreRevision(); before != after {
		t.Fatal("a rejected completion changed the store")
	}
}
