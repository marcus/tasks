package record

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// ProposedByField is the task field that records who proposed the task. It is
// provenance: written once, when a PROPOSED task is created, and kept through
// approve, reject, archive and restore. See docs/conventions.md.
const ProposedByField = "proposed_by"

// ProposerNameLimit bounds the display name in characters. It matches the
// delegation assignee limit, so any worker id `claim` accepts is also a valid
// proposer name.
const ProposerNameLimit = delegationAssigneeLimit

// Proposer kinds. They are the delegation marker's vocabulary for the same
// distinction, so one file never spells "a person" two ways.
const (
	ProposerAgent = "agent"
	ProposerHuman = "human"
)

// Proposer is the typed `proposed_by` value. Kind is "" when unknown.
type Proposer struct {
	Name string
	Kind string
}

// proposerKnownKeys is the canonical member order.
var proposerKnownKeys = []string{"name", "kind"}

// ProposerErrors validates a typed value about to be written.
func ProposerErrors(value Proposer) []string {
	object := map[string]any{"name": value.Name}
	if value.Kind != "" {
		object["kind"] = value.Kind
	}
	return ProposedByErrors(object)
}

// ProposedByErrors validates a stored `proposed_by` value (decoded JSON). It is
// the one rule for every path: a create, `check` on a live or archived row, and
// so a merge, all hold the field to the same shape.
func ProposedByErrors(value any) []string {
	object, ok := value.(map[string]any)
	if !ok {
		return []string{"proposed_by must be an object"}
	}
	errors := []string{}
	errors = append(errors, ProposerNameErrors(object["name"])...)
	if kind, present := object["kind"]; present {
		text, isString := kind.(string)
		if !isString || (text != ProposerAgent && text != ProposerHuman) {
			errors = append(errors, fmt.Sprintf("proposed_by.kind must be %s or %s",
				ProposerAgent, ProposerHuman))
		}
	}
	return errors
}

// ProposerNameErrors validates the display name on its own, so an adapter can
// name its own flag or field when it refuses one.
func ProposerNameErrors(value any) []string {
	text, ok := value.(string)
	if !ok || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return []string{"proposed_by.name must be a non-empty string"}
	}
	if strings.TrimSpace(text) != text {
		return []string{"proposed_by.name must not start or end with whitespace"}
	}
	// The name is printed raw by show, list, the TUI and every client, so
	// anything that can move a terminal cursor or break a line is refused.
	if strings.IndexFunc(text, func(r rune) bool {
		return r <= 0x1f || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029
	}) >= 0 {
		return []string{"proposed_by.name must be a single line without control characters"}
	}
	if count := utf8.RuneCountInString(text); count > ProposerNameLimit {
		return []string{fmt.Sprintf("proposed_by.name must be at most %d characters (got %d)",
			ProposerNameLimit, count)}
	}
	return nil
}

// ProposedByUnknownKeys reports members a newer Tasks may have added, sorted.
// They are warnings, and kept on write.
func ProposedByUnknownKeys(value any) []string {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	unknown := []string{}
	for key := range object {
		if key != "name" && key != "kind" {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown
}

// ProposerRaw encodes a typed value in canonical member order.
func ProposerRaw(value Proposer) json.RawMessage {
	var out strings.Builder
	out.WriteString(`{"name":`)
	name, _ := json.Marshal(value.Name)
	out.Write(name)
	if value.Kind != "" {
		out.WriteString(`,"kind":`)
		kind, _ := json.Marshal(value.Kind)
		out.Write(kind)
	}
	out.WriteByte('}')
	return json.RawMessage(out.String())
}

// ProposerFromRaw decodes a stored value, reporting ok=false when it is absent
// or not valid. Unknown members are ignored here; the record keeps them.
func ProposerFromRaw(raw json.RawMessage) (Proposer, bool) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return Proposer{}, false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil || len(ProposedByErrors(decoded)) > 0 {
		return Proposer{}, false
	}
	object := decoded.(map[string]any)
	proposer := Proposer{Name: object["name"].(string)}
	if kind, ok := object["kind"].(string); ok {
		proposer.Kind = kind
	}
	return proposer, true
}

// Label is the human rendering shared by show, list and the TUI:
// "Wren (agent)", or just the name when the kind is unknown.
func (p Proposer) Label() string {
	if p.Kind == "" {
		return p.Name
	}
	return p.Name + " (" + p.Kind + ")"
}

// ProposerJSON is the wire shape every surface publishes: null when absent,
// otherwise `{"name": ..., "kind": ... | null}` with both members present.
func ProposerJSON(value *Proposer) json.RawMessage {
	if value == nil {
		return json.RawMessage("null")
	}
	name, _ := json.Marshal(value.Name)
	kind := []byte("null")
	if value.Kind != "" {
		kind, _ = json.Marshal(value.Kind)
	}
	return json.RawMessage(`{"name":` + string(name) + `,"kind":` + string(kind) + `}`)
}
