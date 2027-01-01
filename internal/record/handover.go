package record

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The three members a delegation carries while work is handed over and back:
// the line the agent writes as it works, the result it hands in, and the note
// the owner sent the last result back with. See docs/conventions.md.
const (
	ProgressField = "progress"
	ResultField   = "result"
	SentBackField = "sent_back"
)

// RoundField counts how often the owner ended a claim and kept the delegation.
// Only the multi-device merge reads it, so no surface publishes it.
const RoundField = "round"

// roundValue reads a stored round, in either spelling: an older Tasks turns
// the number into a string. ok is false for anything but a whole number from 1.
func roundValue(raw json.RawMessage) (int, bool) {
	text := strings.Trim(string(bytes.TrimSpace(raw)), `"`)
	round, err := strconv.Atoi(text)
	return round, err == nil && round > 0 && strconv.Itoa(round) == text
}

// DelegationRound is a marker's round, 0 when it has none that is usable.
func DelegationRound(marker json.RawMessage) int {
	if !bytes.Contains(marker, []byte(`"round"`)) {
		return 0
	}
	fields, err := parseFields(bytes.TrimSpace(marker))
	if err != nil {
		return 0
	}
	for _, field := range fields {
		if field.Key == RoundField {
			if round, ok := roundValue(field.Value); ok {
				return round
			}
			return 0
		}
	}
	return 0
}

// ProgressLimit bounds the one-line progress text. A result and a send-back
// note share the briefing's limit (DelegationNoteLimit).
const ProgressLimit = 200

// handoverText names the text member of each object.
var handoverText = map[string]string{
	ProgressField: "text", ResultField: "summary", SentBackField: "note",
}

// IsHandoverField reports a delegation member that is one of the three objects.
func IsHandoverField(key string) bool { return handoverText[key] != "" }

// HandoverNote is one of the three members: what was said and when, and for
// progress and a result the claim it was said under, as the worker id and the
// marker's `at` at the time.
type HandoverNote struct{ Text, At, Worker, ClaimedAt string }

// Handover is what a marker says about the work right now.
type Handover struct{ Progress, Result, SentBack *HandoverNote }

// HandoverErrors validates text about to be written to one of the members.
func HandoverErrors(key, text string) []string {
	name := "delegation." + key
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return []string{name + " must be a non-empty string"}
	}
	limit, oneLine := delegationNoteLimit, key == ProgressField
	if oneLine {
		limit = ProgressLimit
	}
	// Printed raw by show, the TUI and every client, like the briefing.
	if strings.IndexFunc(text, func(r rune) bool {
		return (r != '\n' || oneLine) && (r <= 0x1f || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029)
	}) >= 0 {
		if oneLine {
			return []string{name + " must be a single line without control characters"}
		}
		return []string{name + " must not contain control characters"}
	}
	if count := utf8.RuneCountInString(text); count > limit {
		return []string{fmt.Sprintf("%s must be at most %d characters (got %d)", name, limit, count)}
	}
	return nil
}

// HandoverRaw encodes one member in canonical order.
func HandoverRaw(key string, note HandoverNote) json.RawMessage {
	var out bytes.Buffer
	out.WriteByte('{')
	encodeString(&out, handoverText[key])
	out.WriteByte(':')
	encodeString(&out, note.Text)
	out.WriteString(`,"at":`)
	encodeString(&out, note.At)
	if key != SentBackField {
		out.WriteString(`,"worker":`)
		encodeString(&out, note.Worker)
		out.WriteString(`,"claimed_at":`)
		encodeString(&out, note.ClaimedAt)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// canonicalHandover rewrites a stored member as the object, text and stamp
// first and any member a newer Tasks added after them. ok is false when the
// value is not a usable member.
//
// A Tasks before 1.29 rewrites a marker as strings, so what was stored as
// {"text":…} can come back as "{\"text\":…}". Both spellings are one value.
func canonicalHandover(key string, raw json.RawMessage) (json.RawMessage, *HandoverNote, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if json.Unmarshal(trimmed, &text) != nil {
			return nil, nil, false
		}
		trimmed = bytes.TrimSpace([]byte(text))
	}
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, nil, false
	}
	fields, err := parseFields(trimmed)
	if err != nil {
		return nil, nil, false
	}
	note := HandoverNote{}
	extra := []Field{}
	for _, field := range fields {
		into := map[string]*string{handoverText[key]: &note.Text, "at": &note.At}
		if key != SentBackField {
			into["worker"], into["claimed_at"] = &note.Worker, &note.ClaimedAt
		}
		if target := into[field.Key]; target == nil {
			extra = append(extra, field)
		} else if json.Unmarshal(field.Value, target) != nil {
			return nil, nil, false
		}
	}
	if len(HandoverErrors(key, note.Text)) > 0 || !DelegationTimestamp(note.At) ||
		key != SentBackField && (note.Worker == "" || !DelegationTimestamp(note.ClaimedAt)) {
		return nil, nil, false
	}
	encoded := HandoverRaw(key, note)
	if len(extra) > 0 {
		out := bytes.NewBuffer(append([]byte{}, encoded[:len(encoded)-1]...))
		for _, field := range extra {
			out.WriteByte(',')
			encodeString(out, field.Key)
			out.WriteByte(':')
			if encodeValue(out, field.Key, field.Value) != nil {
				return nil, nil, false
			}
		}
		out.WriteByte('}')
		encoded = out.Bytes()
	}
	return encoded, &note, true
}

// HandoverOf reads what a stored marker says now.
//
// Progress and a result count only on a marker held by the claim they name. A
// Tasks before 1.29 leaves them behind on a released or rolled-over marker and
// carries them into the next claim, where one worker's answer would pass as
// another's. A malformed member counts as absent.
func HandoverOf(raw json.RawMessage) Handover {
	out := Handover{}
	if len(raw) == 0 || !bytes.Contains(raw, []byte(`"progress"`)) && !bytes.Contains(raw, []byte(`"result"`)) &&
		!bytes.Contains(raw, []byte(`"sent_back"`)) {
		return out
	}
	fields, err := parseFields(bytes.TrimSpace(raw))
	if err != nil {
		return out
	}
	text := map[string]string{}
	notes := map[string]*HandoverNote{}
	for _, field := range fields {
		if IsHandoverField(field.Key) {
			if _, note, ok := canonicalHandover(field.Key, field.Value); ok {
				notes[field.Key] = note
			}
			continue
		}
		var value string
		if json.Unmarshal(field.Value, &value) == nil {
			text[field.Key] = value
		}
	}
	if text["kind"] != "agent" {
		return out
	}
	out.SentBack = notes[SentBackField]
	if text["status"] != "claimed" {
		return out
	}
	current := func(note *HandoverNote) *HandoverNote {
		if note == nil || note.Worker != text["assignee"] || note.ClaimedAt != text["at"] {
			return nil
		}
		return note
	}
	out.Progress, out.Result = current(notes[ProgressField]), current(notes[ResultField])
	return out
}

// HandoverJSON is the value a surface publishes for one member, or nil when
// the marker has none that counts. Readers then need no rule of their own.
func HandoverJSON(marker json.RawMessage, key string) json.RawMessage {
	now := HandoverOf(marker)
	if map[string]*HandoverNote{ProgressField: now.Progress, ResultField: now.Result, SentBackField: now.SentBack}[key] == nil {
		return nil
	}
	fields, err := parseFields(bytes.TrimSpace(marker))
	if err != nil {
		return nil
	}
	for _, field := range fields {
		if field.Key == key {
			encoded, _, _ := canonicalHandover(key, field.Value)
			return encoded
		}
	}
	return nil
}

// WithoutProgress is the marker without its progress line, and the value
// itself when it has none. Progress is display data: it takes no part in a
// task's revision or its update stamp.
func WithoutProgress(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`"progress"`)) {
		return raw
	}
	fields, err := parseFields(bytes.TrimSpace(raw))
	if err != nil {
		return raw
	}
	kept := make([]Field, 0, len(fields))
	for _, field := range fields {
		if field.Key != ProgressField {
			kept = append(kept, field)
		}
	}
	return ObjectRaw(kept)
}

// LiveDelegation is the marker as the merge compares it: canonical spelling,
// without a progress line or a result left over from another claim.
func LiveDelegation(raw json.RawMessage) json.RawMessage {
	text, err := NestedCanonical(DelegationField, raw)
	if err != nil {
		return raw
	}
	fields, err := parseFields([]byte(text))
	if err != nil {
		return raw
	}
	now := HandoverOf(json.RawMessage(text))
	kept := make([]Field, 0, len(fields))
	for _, field := range fields {
		if field.Key == ProgressField && now.Progress == nil || field.Key == ResultField && now.Result == nil {
			if _, _, usable := canonicalHandover(field.Key, field.Value); usable {
				continue
			}
		}
		kept = append(kept, field)
	}
	return ObjectRaw(kept)
}

// ResultEntry is the list entry a result leaves in the task's notes. It has no
// date, so every device writes the same text for the same result.
func ResultEntry(result HandoverNote) string {
	worker := result.Worker
	if name := AgentFromIdentity(worker); name != "" {
		worker = name
	}
	return NoteEntry("- Result from " + worker + ": " + result.Text)
}

// NoteEntry indents the later lines of a list entry under its first.
func NoteEntry(entry string) string {
	lines := strings.Split(entry, "\n")
	for index := 1; index < len(lines); index++ {
		if lines[index] != "" {
			lines[index] = "  " + lines[index]
		}
	}
	return strings.Join(lines, "\n")
}

// ObjectRaw joins fields into one object, values as given.
func ObjectRaw(fields []Field) json.RawMessage {
	var out bytes.Buffer
	out.WriteByte('{')
	for index, field := range fields {
		if index > 0 {
			out.WriteByte(',')
		}
		encodeString(&out, field.Key)
		out.WriteByte(':')
		out.Write(field.Value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// HandoverStamp is when a member is written: now, but never before the claim
// it belongs to and always after the value it replaces, so a slow clock cannot
// hide a newer line behind an older one.
func HandoverStamp(now time.Time, claimedAt string, previous *HandoverNote) string {
	stamp := max(DelegationStamp(now), claimedAt)
	if previous != nil {
		stamp = StampAfter(stamp, previous.At)
	}
	return stamp
}

// StampAfter is stamp, or the second after previous when that is later.
func StampAfter(stamp, previous string) string {
	if last, err := time.Parse(delegationStampLayout, previous); err == nil && stamp <= previous {
		return DelegationStamp(last.Add(time.Second))
	}
	return stamp
}

// handoverWarnings names the members of a stored marker that cannot be used.
// They are warnings, never errors: a bad progress line must not make the whole
// library unwritable.
func handoverWarnings(object map[string]any) []string {
	warnings := []string{}
	for _, key := range []string{ProgressField, ResultField, SentBackField} {
		value, present := object[key]
		if !present || delegationAbsent(value) {
			continue
		}
		encoded, err := json.Marshal(value)
		if err == nil {
			if _, _, ok := canonicalHandover(key, encoded); ok {
				continue
			}
		}
		warnings = append(warnings, fmt.Sprintf(
			"delegation.%s is not a usable {%s, at} object; it is ignored and the record is kept as it is", key, handoverText[key]))
	}
	if value, present := object[RoundField]; present && !delegationAbsent(value) {
		encoded, err := json.Marshal(value)
		if err == nil {
			_, present = roundValue(encoded)
		}
		if err != nil || !present {
			warnings = append(warnings, "delegation.round is not a whole number; it is ignored and the record is kept as it is")
		}
	}
	return warnings
}
