package check

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/record"
)

// The boundary ADR 0020 draws: newer (warning) versus corrupt (error).
func TestNewerValueBoundary(t *testing.T) {
	cases := []struct {
		field string
		raw   string
		newer bool
	}{
		{"recur", `"y:07-04@09:00"`, true},
		{"recur", `"q:1,15"`, true},
		{"recur", `".+1w"`, false},          // this engine reads it
		{"recur", `"y:07-04,12-25"`, false}, // this engine reads it
		{"recur", `""`, false},
		{"recur", `" .+1w"`, false},      // padded
		{"recur", `"every week"`, false}, // whitespace: not a stored token
		{"recur", `"y:07-04\n"`, false},  // control character
		{"recur", `"y:07-04é"`, false},   // outside the token alphabet
		{"recur", `7`, false},            // wrong JSON type
		{"recur", `["y:07-04"]`, false},
		{"recur", `{"every":"week"}`, false},
		{"recur", `"` + strings.Repeat("x", 129) + `"`, false},
		{"lead", `"3w+2d"`, true},
		{"lead", `"3w"`, false},
		{"lead", `"three weeks"`, false},
		{"lead", `3`, false},
		{"scheduled", `"2026-13-45"`, false}, // dates are a fixed spelling
		{"state", `"SOMEDAY"`, false},        // closed vocabulary
	}
	for _, tc := range cases {
		if got := NewerValue(tc.field, json.RawMessage(tc.raw)); got != tc.newer {
			t.Errorf("NewerValue(%s, %s) = %v, want %v", tc.field, tc.raw, got, tc.newer)
		}
	}
}

func TestCheckWarnsOnNewerValuesAndStillErrorsOnCorruption(t *testing.T) {
	result := CheckText([]byte(`{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"aa000011","parent":"aa000001","state":"TODO","title":"Lease","deadline":"2026-09-01","lead":"3w+2d"}
`))
	if !result.OK() {
		t.Fatalf("newer values made the file invalid: %v", result.Errors)
	}
	if len(result.Warnings) != 2 {
		t.Fatalf("warnings = %v, want one per newer value", result.Warnings)
	}
	for index, want := range []string{`recur "y:07-04@09:00" was written by a newer Tasks`, `lead "3w+2d" was written by a newer Tasks`} {
		if !strings.Contains(result.Warnings[index].Message, want) {
			t.Errorf("warning %d = %q, want it to contain %q", index, result.Warnings[index].Message, want)
		}
	}

	corrupt := CheckText([]byte(`{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Cards","scheduled":"2026-07-04","recur":"every week"}
{"type":"task","id":"aa000011","parent":"aa000001","state":"TODO","title":"Lease","deadline":"2026-09-01","lead":3}
`))
	if len(corrupt.Errors) != 2 {
		t.Fatalf("errors = %v, want one per corrupt value", corrupt.Errors)
	}

	// A newer repeat is still a repeat: a proposal may not carry one.
	proposed := CheckText([]byte(`{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"PROPOSED","title":"Cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`))
	if proposed.OK() {
		t.Error("a proposal carrying a newer repeat passed check")
	}
}

func TestNewerValueProblemAllowsUnchangedAndDeleted(t *testing.T) {
	current := record.Parse([]byte(`{"type":"task","id":"aa000010","state":"TODO","title":"Cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`)).Records
	same := record.Parse([]byte(`{"type":"task","id":"aa000010","state":"NEXT","title":"Cards!","scheduled":"2026-07-05","recur":"y:07-04@09:00"}
`)).Records
	if problem := NewerValueProblem(current, same); problem != nil {
		t.Errorf("unchanged newer value refused: %v", problem)
	}
	if problem := NewerValueProblem(current, nil); problem != nil {
		t.Errorf("deleting the task refused: %v", problem)
	}
	cancelled := record.Parse([]byte(`{"type":"task","id":"aa000010","state":"CANCELLED","title":"Cards","scheduled":"2026-07-04","closed":"2026-06-10","recur":"y:07-04@09:00"}
`)).Records
	if problem := NewerValueProblem(current, cancelled); problem != nil {
		t.Errorf("cancelling refused: %v", problem)
	}
}

// Preservation is of the decoded value: a re-emit that normalizes an escape
// is not a change.
func TestNewerValueProblemComparesDecodedValues(t *testing.T) {
	current := record.Parse([]byte(`{"type":"task","id":"aa000010","state":"TODO","title":"Cards","scheduled":"2026-07-04","recur":"y:07-04\/2"}
`)).Records
	normalized := record.Parse([]byte(`{"type":"task","id":"aa000010","state":"TODO","title":"Cards!","scheduled":"2026-07-04","recur":"y:07-04/2"}
`)).Records
	if !NewerValue("recur", rawField(current[0], "recur")) {
		t.Fatal("fixture is not a newer value")
	}
	if problem := NewerValueProblem(current, normalized); problem != nil {
		t.Errorf("a normalized escape was refused as a change: %v", problem)
	}
}
