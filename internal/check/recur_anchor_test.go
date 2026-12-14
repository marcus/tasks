package check

import (
	"strings"
	"testing"
)

func TestRecurAnchorRequiresScheduledValueAndRecurrence(t *testing.T) {
	for _, tc := range []struct{ fields, want string }{
		{`"recur":".+1w","recur_anchor":"scheduled"`, ""},
		{`"recur":".+1w","recur_anchor":"deadline"`, "recur_anchor must be scheduled"},
		{`"recur":".+1w","recur_anchor":true`, "recur_anchor must be scheduled"},
	} {
		got := taskErrors(t, `"state":"TODO","title":"T","scheduled":"2026-12-06",`+tc.fields)
		if tc.want == "" {
			if len(got) != 0 {
				t.Fatal(got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0].Message, tc.want) {
			t.Fatalf("%s: %+v", tc.fields, got)
		}
	}
}

// Review P1 (recur-anchor): an older Tasks clears `recur` and keeps the key it
// doesn't know. The orphan is a warning, never an error.
func TestOrphanedRecurAnchorIsAWarning(t *testing.T) {
	result := CheckText([]byte(`{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"T","scheduled":"2026-12-06","deadline":"2026-12-20","recur_anchor":"scheduled"}
`))
	if !result.OK() {
		t.Fatalf("an orphaned recur_anchor made the file invalid: %v", result.Errors)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0].Message, "recur_anchor without recur is ignored") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
}
