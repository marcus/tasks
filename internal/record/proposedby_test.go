package record

import (
	"strings"
	"testing"
)

func TestProposedByErrorsHoldsTheStoredShape(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"agent", map[string]any{"name": "Wren", "kind": "agent"}, ""},
		{"human with spaces", map[string]any{"name": "Marcus V", "kind": "human"}, ""},
		{"kind unknown", map[string]any{"name": "Claude Code"}, ""},
		{"unicode at the limit", map[string]any{"name": strings.Repeat("名", ProposerNameLimit)}, ""},
		{"not an object", "Wren", "proposed_by must be an object"},
		{"no name", map[string]any{"kind": "agent"}, "proposed_by.name must be a non-empty string"},
		{"blank", map[string]any{"name": "  "}, "proposed_by.name must be a non-empty string"},
		{"padded", map[string]any{"name": " Wren"}, "proposed_by.name must not start or end with whitespace"},
		{"newline", map[string]any{"name": "Wren\nX"}, "proposed_by.name must be a single line without control characters"},
		{"escape", map[string]any{"name": "Wren\x1b[2K"}, "proposed_by.name must be a single line without control characters"},
		{"line separator", map[string]any{"name": "Wren X"}, "proposed_by.name must be a single line without control characters"},
		{"too long", map[string]any{"name": strings.Repeat("a", ProposerNameLimit+1)}, "proposed_by.name must be at most 200 characters (got 201)"},
		{"bad kind", map[string]any{"name": "Wren", "kind": "robot"}, "proposed_by.kind must be agent or human"},
		{"kind not text", map[string]any{"name": "Wren", "kind": 1.0}, "proposed_by.kind must be agent or human"},
	} {
		got := ProposedByErrors(tc.value)
		if tc.want == "" && len(got) != 0 {
			t.Errorf("%s: errors = %v, want none", tc.name, got)
		}
		if tc.want != "" && (len(got) == 0 || got[0] != tc.want) {
			t.Errorf("%s: errors = %v, want %q", tc.name, got, tc.want)
		}
	}
}

func TestProposerRoundTripsInCanonicalOrder(t *testing.T) {
	raw := ProposerRaw(Proposer{Name: "Wren", Kind: "agent"})
	if string(raw) != `{"name":"Wren","kind":"agent"}` {
		t.Fatalf("raw = %s", raw)
	}
	back, ok := ProposerFromRaw(raw)
	if !ok || back != (Proposer{Name: "Wren", Kind: "agent"}) {
		t.Fatalf("decoded = %+v, %v", back, ok)
	}
	if string(ProposerRaw(Proposer{Name: "Pat"})) != `{"name":"Pat"}` {
		t.Fatal("an unknown kind is omitted, not written empty")
	}
	if _, ok := ProposerFromRaw([]byte(`{"name":""}`)); ok {
		t.Fatal("an invalid stored value reads as absent")
	}
	if got := string(ProposerJSON(nil)); got != "null" {
		t.Fatalf("absent wire value = %s", got)
	}
	if got := string(ProposerJSON(&Proposer{Name: "Pat"})); got != `{"name":"Pat","kind":null}` {
		t.Fatalf("wire value = %s", got)
	}
}

// The emitter puts proposed_by right after delegation and its members in
// canonical order, keeping a member a newer engine added.
func TestEmitPlacesProposedByAndKeepsUnknownMembers(t *testing.T) {
	parsed := Parse([]byte(`{"type":"meta","version":2}` + "\n" +
		`{"body":"b","proposed_by":{"future":1,"kind":"agent","name":"Wren"},"state":"PROPOSED","title":"t","id":"aaaa0001","type":"task","delegation":null,"chain":null}` + "\n"))
	line, err := DumpRecord(parsed.Records[1])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"task","id":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"name":"Wren","kind":"agent","future":1},"body":"b"}`
	if line != want {
		t.Fatalf("line =\n%s\nwant\n%s", line, want)
	}
}

// Unknown proposer members belong to a newer engine, so a write keeps them
// even when their value is empty (Codex review of td-57e5fe).
func TestEmitKeepsEmptyUnknownProposerMembers(t *testing.T) {
	parsed := Parse([]byte(`{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"kind":"agent","name":"Wren","a":null,"b":"","c":[],"d":{}}}` + "\n"))
	line, err := DumpRecord(parsed.Records[1])
	if err != nil {
		t.Fatal(err)
	}
	want := `"proposed_by":{"name":"Wren","kind":"agent","a":null,"b":"","c":[],"d":{}}`
	if !strings.Contains(line, want) {
		t.Fatalf("line = %s, want it to contain %s", line, want)
	}
}
