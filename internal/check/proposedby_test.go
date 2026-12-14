package check

import (
	"reflect"
	"testing"
)

// A stored proposer is held to the create rule whoever wrote it, so a value
// that arrived by sync or merge cannot be looser than a fresh create.
func TestCheckValidatesStoredProposers(t *testing.T) {
	head := "{\"type\":\"meta\",\"version\":2}\n{\"type\":\"section\",\"id\":\"aaaa0001\",\"title\":\"Inbox\"}\n"
	for _, tc := range []struct {
		name     string
		line     string
		errors   []Entry
		warnings []Entry
	}{
		{"valid", `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"INBOX","title":"t","proposed_by":{"name":"Wren","kind":"agent"}}`,
			nil, nil},
		{"blank name", `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"name":""}}`,
			[]Entry{{3, "proposed_by.name must be a non-empty string"}}, nil},
		{"bad kind", `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"name":"Wren","kind":"robot"}}`,
			[]Entry{{3, "proposed_by.kind must be agent or human"}}, nil},
		{"string", `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":"Wren"}`,
			[]Entry{{3, "proposed_by must be an object"}}, nil},
		{"newer member", `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"name":"Wren","at":"x"}}`,
			nil, []Entry{{3, `unknown proposed_by key "at"`}}},
		{"on a section", `{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"s","proposed_by":{"name":"Wren"}}`,
			[]Entry{{3, `section must not carry "proposed_by"`}}, nil},
	} {
		result := CheckText([]byte(head + tc.line + "\n"))
		if !reflect.DeepEqual(result.Errors, tc.errors) && !(len(result.Errors) == 0 && len(tc.errors) == 0) {
			t.Errorf("%s: errors = %#v, want %#v", tc.name, result.Errors, tc.errors)
		}
		if !reflect.DeepEqual(result.Warnings, tc.warnings) && !(len(result.Warnings) == 0 && len(tc.warnings) == 0) {
			t.Errorf("%s: warnings = %#v, want %#v", tc.name, result.Warnings, tc.warnings)
		}
	}
}
