package check

import (
	"strings"
	"testing"
)

func TestRecurAnchorRequiresScheduledValueAndRecurrence(t *testing.T) {
	for _, tc := range []struct{ fields, want string }{
		{`"recur":".+1w","recur_anchor":"scheduled"`, ""},
		{`"recur_anchor":"scheduled"`, "recur_anchor requires recur"},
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
