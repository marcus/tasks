package store

import (
	"strings"
	"testing"
)

// A list a newer Tasks wrote (ADR 0020, tasks GH #41): one task repeats by a
// cookie this engine can't parse, another hides before its date by a span it
// can't parse. The rest of the list stays readable and writable, and both
// values survive every write byte for byte.
const newerValueFixture = `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"aa000011","parent":"aa000001","state":"TODO","title":"Renew the lease","deadline":"2026-09-01","lead":"3w+2d"}
{"type":"task","id":"aa000012","parent":"aa000001","state":"TODO","title":"Unrelated"}
`

const newerRecurLine = `"recur":"y:07-04@09:00"`
const newerLeadLine = `"lead":"3w+2d"`

func TestNewerValuesLeaveTheRestOfTheListWritable(t *testing.T) {
	store, _ := writerFixture(t, newerValueFixture)

	if result := store.CreateTask(CreateCommand{Title: "Anything"}, "2026-06-10"); !result.OK() {
		t.Fatalf("capture refused on a list with newer values: %q %v", result.Status, result.Errors)
	}
	if result := patch(t, store, "aa000012", FieldState, TextValue("DONE")); result.Status != MutationOK {
		t.Fatalf("completing an unrelated task: %q %v", result.Status, result.Errors)
	}
	// Edits to the carrying task that leave the newer field alone are fine,
	// and the field comes back exactly as written.
	if result := patch(t, store, "aa000010", FieldTitle, TextValue("Send the holiday cards")); result.Status != MutationOK {
		t.Fatalf("retitle of the carrying task: %q %v", result.Status, result.Errors)
	}
	if result := patch(t, store, "aa000011", FieldPriority, TextValue("A")); result.Status != MutationOK {
		t.Fatalf("priority on the carrying task: %q %v", result.Status, result.Errors)
	}
	if result := patch(t, store, "aa000010", FieldScheduled, TextValue("2026-07-05")); result.Status != MutationOK {
		t.Fatalf("moving the anchor of a newer repeat: %q %v", result.Status, result.Errors)
	}
	if got := line(t, store, "aa000010"); !strings.Contains(got, newerRecurLine) {
		t.Errorf("newer recur not kept byte for byte: %s", got)
	}
	if got := line(t, store, "aa000011"); !strings.Contains(got, newerLeadLine) {
		t.Errorf("newer lead not kept byte for byte: %s", got)
	}
	// Deleting the carrying task is not a change of its field.
	if result := store.DeleteTask("aa000011", false, "", ""); result.Status != MutationOK {
		t.Fatalf("deleting the carrying task: %q %v", result.Status, result.Errors)
	}
}

func TestWritesThatWouldChangeANewerValueAreRefused(t *testing.T) {
	cases := []struct {
		name  string
		id    string
		field PatchField
		value PatchValue
		want  string
	}{
		{"replace recur", "aa000010", FieldRecurrence, TextValue(".+1w"), "upgrade Tasks to change it"},
		{"clear recur", "aa000010", FieldRecurrence, NoValue(), "upgrade Tasks to change it"},
		{"complete a newer repeat", "aa000010", FieldState, TextValue("DONE"), "upgrade Tasks to complete this task"},
		{"undate drops the repeat", "aa000010", FieldDateClear, TextValue("scheduled"), "upgrade Tasks to change it"},
		{"replace lead", "aa000011", FieldLead, TextValue("1w"), "upgrade Tasks to change it"},
		{"clear lead", "aa000011", FieldLead, NoValue(), "upgrade Tasks to change it"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := writerFixture(t, newerValueFixture)
			before := readStore(t, store)
			result := patch(t, store, tc.id, tc.field, tc.value)
			if result.Status != MutationInvalid {
				t.Fatalf("status = %q, want invalid (errors %v)", result.Status, result.Errors)
			}
			if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "written by a newer Tasks") ||
				!strings.Contains(result.Errors[0], tc.want) {
				t.Errorf("errors = %v, want the newer-Tasks refusal naming %q", result.Errors, tc.want)
			}
			if got := readStore(t, store); got != before {
				t.Error("a refused write changed the file")
			}
		})
	}
}

// Completing a parent cascades DONE into its open children and retires their
// repeats; a child repeating by a newer cookie stops that cascade.
func TestCascadeIntoANewerRepeatIsRefused(t *testing.T) {
	store, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000020","parent":"aa000001","state":"TODO","title":"Holidays"}
{"type":"task","id":"aa000021","parent":"aa000020","state":"TODO","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`)
	before := readStore(t, store)
	result := patch(t, store, "aa000020", FieldState, TextValue("DONE"))
	if result.Status != MutationInvalid || len(result.Errors) == 0 ||
		!strings.Contains(result.Errors[0], "written by a newer Tasks") {
		t.Fatalf("status = %q errors = %v, want the newer-Tasks refusal", result.Status, result.Errors)
	}
	if got := readStore(t, store); got != before {
		t.Error("a refused cascade changed the file")
	}
}
