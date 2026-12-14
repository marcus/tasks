// Package checklist is a task's structured checklist (ADR 0018): an ordered
// list of entries and headings stored in the task record's `checklist` field.
package checklist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Limits keep one record a reasonable line.
const (
	MaxItems      = 500
	MaxTitleBytes = 1000
	MaxNoteBytes  = 10000
)

// Item is an entry (Title, Done, Note) or a heading (Heading only).
type Item struct {
	Heading string
	Title   string
	Done    bool
	// Cancelled marks an entry dropped rather than done (daymark GH #36).
	Cancelled bool
	Note      string
	// Extra keeps keys this build does not know, in source order, so a write
	// by an older engine never drops what a newer one added.
	Extra []Field
}

// Field is one unknown key kept verbatim.
type Field struct {
	Key   string
	Value json.RawMessage
}

// IsHeading reports whether the item is a heading rather than an entry.
func (i Item) IsHeading() bool { return i.Heading != "" }

// Problems are errors (the field is invalid) and warnings (unknown keys).
type Problems struct {
	Errors   []string
	Warnings []string
}

// Parse decodes and validates a raw `checklist` value. Null or absent is an
// empty checklist.
func Parse(raw json.RawMessage) ([]Item, Problems) {
	var problems Problems
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, problems
	}
	var entries []json.RawMessage
	if trimmed[0] != '[' || json.Unmarshal(trimmed, &entries) != nil {
		problems.Errors = append(problems.Errors, "checklist must be an array")
		return nil, problems
	}
	if len(entries) > MaxItems {
		problems.Errors = append(problems.Errors, fmt.Sprintf("checklist has %d items (maximum %d)", len(entries), MaxItems))
	}
	items := make([]Item, 0, len(entries))
	for index, entry := range entries {
		item, errs, warns := parseItem(entry)
		for _, message := range errs {
			problems.Errors = append(problems.Errors, fmt.Sprintf("checklist[%d] %s", index, message))
		}
		for _, message := range warns {
			problems.Warnings = append(problems.Warnings, fmt.Sprintf("checklist[%d] %s", index, message))
		}
		items = append(items, item)
	}
	return items, problems
}

func parseItem(raw json.RawMessage) (Item, []string, []string) {
	var item Item
	var errs, warns []string
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	token, err := decoder.Token()
	if delim, ok := token.(json.Delim); err != nil || !ok || delim != '{' {
		return item, []string{"must be an object"}, nil
	}
	seen := map[string]bool{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return item, []string{"must be an object"}, nil
		}
		key, _ := keyToken.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return item, []string{"must be an object"}, nil
		}
		if seen[key] {
			errs = append(errs, "names "+key+" twice")
			continue
		}
		seen[key] = true
		text := func(limit int, multiline bool) (string, bool) {
			var s string
			if json.Unmarshal(value, &s) != nil {
				errs = append(errs, key+" must be text")
				return "", false
			}
			switch {
			case strings.TrimSpace(s) == "":
				errs = append(errs, key+" must not be blank")
			case len(s) > limit:
				errs = append(errs, fmt.Sprintf("%s exceeds %d bytes", key, limit))
			case !multiline && strings.ContainsAny(s, "\r\n"):
				errs = append(errs, key+" must be one line")
			default:
				return s, true
			}
			return "", false
		}
		switch key {
		case "heading":
			item.Heading, _ = text(MaxTitleBytes, false)
		case "title":
			item.Title, _ = text(MaxTitleBytes, false)
		case "note":
			item.Note, _ = text(MaxNoteBytes, true)
		case "done":
			if string(value) == "true" {
				item.Done = true
			} else if string(value) != "false" {
				errs = append(errs, "done must be true or false")
			}
		case "cancelled":
			if string(value) == "true" {
				item.Cancelled = true
			} else if string(value) != "false" {
				errs = append(errs, "cancelled must be true or false")
			}
		default:
			item.Extra = append(item.Extra, Field{Key: key, Value: value})
			warns = append(warns, "has unknown key "+fmt.Sprintf("%q", key))
		}
	}
	switch {
	case item.Done && item.Cancelled:
		errs = append(errs, "is done or cancelled, not both")
	case seen["heading"] && (seen["title"] || seen["done"] || seen["cancelled"] || seen["note"]):
		errs = append(errs, "is a heading or an entry, not both")
	case !seen["heading"] && !seen["title"]:
		errs = append(errs, "needs a title or a heading")
	}
	return item, errs, warns
}

// Encode is the canonical stored form: heading alone, or title, done (only
// when true) and note, then unknown keys in their source order. An empty
// checklist encodes as nil, meaning the field is absent.
func Encode(items []Item) json.RawMessage {
	if len(items) == 0 {
		return nil
	}
	var out bytes.Buffer
	out.WriteByte('[')
	for index, item := range items {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteByte('{')
		first := true
		put := func(key string, value []byte) {
			if !first {
				out.WriteByte(',')
			}
			first = false
			name, _ := json.Marshal(key)
			out.Write(name)
			out.WriteByte(':')
			out.Write(value)
		}
		str := func(s string) []byte {
			var buffer bytes.Buffer
			encoder := json.NewEncoder(&buffer)
			encoder.SetEscapeHTML(false)
			_ = encoder.Encode(s)
			return bytes.TrimRight(buffer.Bytes(), "\n")
		}
		if item.IsHeading() {
			put("heading", str(item.Heading))
		} else {
			put("title", str(item.Title))
			if item.Done {
				put("done", []byte("true"))
			}
			if item.Cancelled {
				put("cancelled", []byte("true"))
			}
			if item.Note != "" {
				put("note", str(item.Note))
			}
		}
		for _, extra := range item.Extra {
			put(extra.Key, extra.Value)
		}
		out.WriteByte('}')
	}
	out.WriteByte(']')
	return out.Bytes()
}

// Unchecked is the checklist with every entry open, for the next occurrence
// of a repeating task. It reports whether anything changed.
func Unchecked(items []Item) ([]Item, bool) {
	changed := false
	out := make([]Item, len(items))
	for index, item := range items {
		if item.Done || item.Cancelled {
			item.Done, item.Cancelled = false, false
			changed = true
		}
		out[index] = item
	}
	return out, changed
}

// lineEntry reads a legacy Markdown checklist line: "- [ ] title" or
// "- [x] title" (either case) at the very start of a body line. A trailing
// carriage return from a CRLF body is not part of the title.
func lineEntry(line string) (Item, bool) {
	for _, prefix := range []string{"- [ ] ", "- [x] ", "- [X] "} {
		if strings.HasPrefix(line, prefix) {
			return Item{Title: strings.TrimSuffix(line[len(prefix):], "\r"), Done: prefix != "- [ ] "}, true
		}
	}
	return Item{}, false
}

// FromBody moves legacy checklist lines out of a body: it returns the entries
// in order and the body without them. Nothing else in the body changes. ok is
// false, and the body is returned untouched, when any of those lines can't be
// stored as an entry (a blank or too-long title, control characters, or more
// than MaxItems), so a migration never strands part of a list.
func FromBody(body string) (items []Item, rest string, ok bool) {
	if !strings.Contains(body, "- [") {
		return nil, body, true
	}
	lines := strings.Split(body, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		item, found := lineEntry(line)
		if !found {
			kept = append(kept, line)
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, body, true
	}
	if _, problems := Parse(Encode(items)); len(problems.Errors) > 0 {
		return nil, body, false
	}
	rest = strings.Join(kept, "\n")
	// Removing a CRLF body's last line leaves its predecessor's "\r" behind.
	if !strings.HasSuffix(body, "\r") {
		rest = strings.TrimSuffix(rest, "\r")
	}
	return items, rest, true
}

// FromTitles builds open entries from plain strings, as a follow-up template
// stores them. A template saved before the limits existed may exceed them;
// its copies keep the first MaxItems entries, each cut to MaxTitleBytes.
func FromTitles(titles []string) []Item {
	items := make([]Item, 0, len(titles))
	for _, title := range titles {
		if strings.TrimSpace(title) == "" || len(items) == MaxItems {
			continue
		}
		if len(title) > MaxTitleBytes {
			title = strings.ToValidUTF8(title[:MaxTitleBytes], "")
		}
		items = append(items, Item{Title: title})
	}
	return items
}
