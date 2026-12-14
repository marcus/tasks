package merge

import (
	"reflect"
	"testing"
)

// The named agent is a member of the one atomic marker, like the note: two
// devices that reserved the task for different agents resolve to the later
// owner intent WHOLE, never one side's agent spliced onto the other's marker.
func TestDelegationAgentTravelsWithTheWholeMarker(t *testing.T) {
	base := baseRecords().change("10000002", map[string]any{"delegation": ready(nil)})
	later := ready(map[string]any{"at": "2026-12-14T19:00:00Z", "agent": "wren"})
	earlier := ready(map[string]any{"at": "2026-12-14T18:30:00Z", "mode": "refine", "agent": "clara"})
	ours := base.change("10000002", map[string]any{"delegation": earlier, "updated": homeStamp})
	theirs := base.change("10000002", map[string]any{"delegation": later, "updated": workStamp})

	forward := Merge(base.text(t), ours.text(t), theirs.text(t))
	reverse := Merge(base.text(t), theirs.text(t), ours.text(t))
	if !forward.OK() || !reverse.OK() {
		t.Fatalf("merge failed: %q / %q", forward.Error, reverse.Error)
	}
	if got := delegationOf(parseDoc(t, forward.Text), "10000002"); !reflect.DeepEqual(got, anyMap(later)) {
		t.Fatalf("delegation = %#v, want the later reservation whole", got)
	}
	if forward.Text != reverse.Text {
		t.Fatal("not commutative")
	}
	if forward.Events[0].Delegation.Reason != ReasonLaterIntent {
		t.Fatalf("reason = %v, want no new merge reason", forward.Events[0].Delegation.Reason)
	}
}
