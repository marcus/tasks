package checklist

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseEncodeRoundTripsCanonically(t *testing.T) {
	raw := json.RawMessage(`[{"heading":"Before"},{"done":true,"title":"Water"},{"title":"Lock","note":"Key under mat","done":false},{"title":"New","color":"red"}]`)
	items, problems := Parse(raw)
	if len(problems.Errors) != 0 || len(problems.Warnings) != 1 {
		t.Fatalf("problems %+v", problems)
	}
	want := `[{"heading":"Before"},{"title":"Water","done":true},{"title":"Lock","note":"Key under mat"},{"title":"New","color":"red"}]`
	if got := string(Encode(items)); got != want {
		t.Fatalf("encode\n got %s\nwant %s", got, want)
	}
	if Encode(nil) != nil {
		t.Fatal("an empty checklist must encode as absent")
	}
}

func TestParseRefusesMalformedItems(t *testing.T) {
	for raw, want := range map[string]string{
		`{}`:                            "must be an array",
		`["x"]`:                         "must be an object",
		`[{"done":true}]`:               "needs a title or a heading",
		`[{"title":" "}]`:               "must not be blank",
		`[{"title":"a\nb"}]`:            "must be one line",
		`[{"heading":"H","title":"T"}]`: "not both",
		`[{"title":"T","done":"yes"}]`:  "done must be true or false",
		`[{"title":"T","title":"U"}]`:   "twice",
		`[{"title":"` + strings.Repeat("x", MaxTitleBytes+1) + `"}]`: "exceeds",
	} {
		_, problems := Parse(json.RawMessage(raw))
		if len(problems.Errors) == 0 || !strings.Contains(strings.Join(problems.Errors, ";"), want) {
			t.Errorf("%s: %v, want %q", raw, problems.Errors, want)
		}
	}
}

func TestFromBodyMovesOnlyChecklistLines(t *testing.T) {
	items, body, ok := FromBody("Captured [2026-12-01].\nSteps:\n- [x] first\n- [ ] second\n  - [ ] indented stays\n- [X] third\nDone note")
	if !ok {
		t.Fatal("refused a representable list")
	}
	if got := string(Encode(items)); got != `[{"title":"first","done":true},{"title":"second"},{"title":"third","done":true}]` {
		t.Fatalf("items %s", got)
	}
	if body != "Captured [2026-12-01].\nSteps:\n  - [ ] indented stays\nDone note" {
		t.Fatalf("body %q", body)
	}
	if items, body, ok := FromBody("plain"); items != nil || body != "plain" || !ok {
		t.Fatal("a body without a checklist must not change")
	}
	// CRLF bodies: the title has no carriage return, other lines keep theirs.
	items, body, ok = FromBody("Note\r\n- [ ] milk\r\nEnd")
	if !ok || string(Encode(items)) != `[{"title":"milk"}]` || body != "Note\r\nEnd" {
		t.Fatalf("crlf: %s %q %v", Encode(items), body, ok)
	}
	if _, body, _ := FromBody("Note\r\n- [x] milk"); body != "Note" {
		t.Fatalf("crlf tail: %q", body)
	}
	// A line that can't be an entry leaves the whole body as it was.
	long := "- [ ] " + strings.Repeat("x", MaxTitleBytes+1)
	if items, body, ok := FromBody("- [ ] fine\n" + long); ok || items != nil || body != "- [ ] fine\n"+long {
		t.Fatal("an unrepresentable line must refuse the whole body")
	}
}

func TestUncheckedOpensEveryEntry(t *testing.T) {
	items, _ := Parse(json.RawMessage(`[{"heading":"H"},{"title":"a","done":true},{"title":"b"}]`))
	open, changed := Unchecked(items)
	if !changed || string(Encode(open)) != `[{"heading":"H"},{"title":"a"},{"title":"b"}]` {
		t.Fatalf("unchecked %s", Encode(open))
	}
	if _, changed := Unchecked(open); changed {
		t.Fatal("already open reported a change")
	}
}

// daymark GH #36: an entry can be cancelled, never also done; a repeat clears it.
func TestCancelledEntries(t *testing.T) {
	items, problems := Parse(json.RawMessage(`[{"title":"a","cancelled":true,"note":"n"},{"title":"b","done":true}]`))
	if len(problems.Errors) != 0 || string(Encode(items)) != `[{"title":"a","cancelled":true,"note":"n"},{"title":"b","done":true}]` {
		t.Fatalf("round trip: %v %s", problems.Errors, Encode(items))
	}
	if _, problems := Parse(json.RawMessage(`[{"title":"a","cancelled":true,"done":true}]`)); len(problems.Errors) == 0 {
		t.Fatal("done and cancelled together accepted")
	}
	if _, problems := Parse(json.RawMessage(`[{"heading":"H","cancelled":true}]`)); len(problems.Errors) == 0 {
		t.Fatal("a cancelled heading accepted")
	}
	open, changed := Unchecked(items)
	if !changed || string(Encode(open)) != `[{"title":"a","note":"n"},{"title":"b"}]` {
		t.Fatalf("unchecked: %s", Encode(open))
	}
}
