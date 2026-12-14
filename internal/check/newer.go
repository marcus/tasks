package check

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/marcus/tasks/internal/lead"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/recur"
)

// A NEWER value is one a later Tasks may have written in a field this engine
// knows: well-formed JSON of the right type, spelled in the field's token
// alphabet, that this engine's grammar does not (yet) accept. ADR 0020 draws
// the line. It is a warning, the value is kept on write, and the task
// behaves as if the field were absent for scheduling. Anything else that
// fails the grammar (wrong JSON type, blank, padded, whitespace or control
// characters, too long) is corruption and stays an error.
//
// Only the open grammars are covered: `recur` and `lead`. Dates, `_time`
// objects, states and priorities are fixed spellings or closed vocabularies;
// widening one of those is a schema change, which the meta version gates.

// NewerValueFields are the fields whose values may be a newer spelling.
var NewerValueFields = []string{"recur", "lead"}

// maxNewerValueBytes bounds a plausible newer spelling. Today's longest
// cookies are a few dozen bytes; a value far past that is not a token.
const maxNewerValueBytes = 128

// newerValueAlphabet is every byte a stored recur cookie or lead span uses
// today, plus the separators a grammar is most likely to grow with.
func newerValueByte(b byte) bool {
	switch {
	case b >= '0' && b <= '9', b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z':
		return true
	}
	return strings.IndexByte(".+-:,;/_@=*~!", b) >= 0
}

// NewerValue reports whether raw, stored in field, is a value a newer Tasks
// may have written: the right JSON type and token shape, but outside this
// engine's grammar. A value this engine reads is never newer.
func NewerValue(field string, raw json.RawMessage) bool {
	value, ok := decodeString(raw)
	if !ok || value == "" || len(value) > maxNewerValueBytes {
		return false
	}
	for index := 0; index < len(value); index++ {
		if !newerValueByte(value[index]) {
			return false
		}
	}
	switch field {
	case "recur":
		return !recur.Cookie(value)
	case "lead":
		return !lead.Span(value)
	}
	return false
}

// RecordNewerFields lists the fields of one record that hold a newer value,
// in NewerValueFields order.
func RecordNewerFields(parsed record.Record) []string {
	fields := []string{}
	for _, field := range NewerValueFields {
		if raw := rawField(parsed, field); truthy(raw) && NewerValue(field, raw) {
			fields = append(fields, field)
		}
	}
	return fields
}

// newerValueWarning is the diagnostic `check` reports for a newer value.
func newerValueWarning(field string, raw json.RawMessage) string {
	effect := "this task does not repeat here"
	if field == "lead" {
		effect = "this task is not hidden before its date here"
	}
	return fmt.Sprintf("%s %s was written by a newer Tasks: kept as written, %s; upgrade Tasks to use it",
		field, rubyInspect(raw), effect)
}

// NewerValueProblem refuses a write that would change a newer value: the
// proposed records must carry every newer value the current ones hold, byte
// for byte, on the same task, or drop the task entirely (a delete or an
// archive move is not a change of the field). Completing a task that repeats
// by a newer cookie is refused too: this engine cannot roll it, and closing
// it would end a series the newer engine still repeats.
//
// A nil result means the write may proceed.
func NewerValueProblem(current, proposed []record.Record) *Entry {
	held := map[string]record.Record{}
	for _, parsed := range current {
		if len(RecordNewerFields(parsed)) == 0 {
			continue
		}
		if id, ok := decodeString(rawField(parsed, "id")); ok && id != "" {
			held[id] = parsed
		}
	}
	if len(held) == 0 {
		return nil
	}
	for _, next := range proposed {
		id, _ := decodeString(rawField(next, "id"))
		before, ok := held[id]
		if !ok {
			continue
		}
		fields := RecordNewerFields(before)
		title := stringField(before, "title")
		if contains(fields, "recur") &&
			stringField(next, "state") == "DONE" && stringField(before, "state") != "DONE" {
			return &Entry{Line: next.Line, Message: NewerValueRefusal("recur", rawField(before, "recur"), title, "complete it")}
		}
		for _, field := range fields {
			// Compared decoded: preservation keeps the value, and a re-emit may
			// normalize an escape (`\/` to `/`) without changing it.
			was, _ := decodeString(rawField(before, field))
			now, isString := decodeString(rawField(next, field))
			if !isString || now != was {
				return &Entry{Line: next.Line, Message: NewerValueRefusal(field, rawField(before, field), title, "change it")}
			}
		}
	}
	return nil
}

// NewerValueRefusal is the one sentence every surface shows when a write
// meets a newer value it would have to change. It names the task, because a
// cascade (a parent's DONE, a project's complete or drop) can reach a task
// the caller did not name.
func NewerValueRefusal(field string, raw json.RawMessage, title, action string) string {
	return fmt.Sprintf("%s %s on %s %s; upgrade Tasks to %s (nothing was written)",
		field, rubyInspect(raw), rubyInspectString(title), newerRefusalMarker, action)
}

const newerRefusalMarker = "was written by a newer Tasks"

// IsNewerValueRefusal reports whether a mutation error is NewerValueRefusal,
// so a surface that words its own failures can still pass this one through.
func IsNewerValueRefusal(message string) bool {
	return strings.Contains(message, " "+newerRefusalMarker+"; upgrade Tasks to ")
}
