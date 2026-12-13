package importer

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"strings"

	"github.com/marcus/tasks/internal/links"
)

// deferTag is the tag Tasks itself reads as "on hold". An imported label with
// that name must not quietly put a task on hold.
const deferTag = "defer"

// cleanTitle makes a source title one trimmed line, which is what a record's
// title is.
func cleanTitle(text string) string {
	return strings.TrimSpace(collapseSpaces.ReplaceAllString(text, " "))
}

// setTitle stores the title, naming the item when the source left it blank:
// a task needs a title, and inventing one silently would hide that.
func (n *node) setTitle(text string) {
	n.title = cleanTitle(text)
	if n.title == "" {
		n.title = "Untitled"
		n.warn(WarnUntitled, "title", "", "the source has no title for this item; it is imported as \"Untitled\"")
	}
}

// addNotes appends free text to the item's notes, one line per source line.
func (n *node) addNotes(text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	n.notes = append(n.notes, strings.Split(text, "\n")...)
}

// addTags stores source labels as Tasks tags. A label keeps a leading "@"
// only when the source spelled it as a context; whitespace inside a label
// becomes a hyphen because a tag is one word.
func (n *node) addTags(field string, labels ...string) {
	for _, label := range labels {
		original := label
		tag := strings.TrimSpace(label)
		tag = strings.TrimPrefix(tag, "#")
		tag = collapseSpaces.ReplaceAllString(tag, "-")
		if tag == "" || tag == "@" {
			continue
		}
		if tag == deferTag {
			n.lose(field, original, LossDropped,
				"\"defer\" is the tag Tasks reads as on hold; importing it would hide the task")
			continue
		}
		if tag != strings.TrimSpace(original) {
			n.lose(field, original, LossChanged, "a Tasks tag is one word; imported as \""+tag+"\"")
		}
		seen := false
		for _, existing := range n.tags {
			if existing == tag {
				seen = true
				break
			}
		}
		if !seen {
			n.tags = append(n.tags, tag)
		}
	}
}

// addLink stores a URL as a formal link when Tasks can hold it as one, and
// otherwise keeps the text in the notes and says so.
func (n *node) addLink(field, rawURL, label string) {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return
	}
	label = cleanTitle(label)
	if !links.ValidFormalLabel(label) {
		label = ""
	}
	for _, existing := range n.links {
		if existing.URL == target {
			return
		}
	}
	if links.ValidFormalURL(target) && len(n.links) < links.MaxFormalLinks {
		n.links = append(n.links, links.FormalLink{URL: target, Label: label})
		return
	}
	reason := "Tasks links are http or https addresses; this one is kept in the notes as text"
	if links.ValidFormalURL(target) {
		reason = "a task holds at most 50 links; this one is kept in the notes as text"
	}
	n.lose(field, target, LossChanged, reason)
	n.addNotes(target)
}

// readRows reads delimited text into rows and the source line each starts
// on. Quoting is strict RFC 4180: a stray or unterminated quote is refused
// with its line, because reading on past one can merge rows without a sign.
// A row may be shorter or longer than the header.
func readRows(source []byte, delimiter rune) ([][]string, []int, *Refusal) {
	reader := csv.NewReader(bytes.NewReader(source))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	rows := [][]string{}
	lines := []int{}
	for {
		row, err := reader.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			line := 0
			if parseErr, ok := err.(*csv.ParseError); ok {
				line = parseErr.StartLine
			}
			return nil, nil, refuseAt(line, RefusalMalformed, "the file is not readable as delimited text: %s", err.Error())
		}
		line, _ := reader.FieldPos(0)
		rows = append(rows, row)
		lines = append(lines, line)
	}
	return rows, lines, nil
}

// blankRow reports a row with no content, which exports use as a separator.
func blankRow(row []string) bool {
	for _, cell := range row {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}
	return true
}

// cell reads one column of a row that may be shorter than the header.
func cell(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[index])
}
