package importer

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/marcus/tasks/internal/links"
)

// deferTag is the tag Tasks itself reads as "on hold". An imported label with
// that name must not quietly put a task on hold.
const deferTag = "defer"

// Hidden reports a character that changes how the text around it is shown
// without being visible itself: the controls that set the direction of text,
// and the zero-width and other invisible characters. A title holding one can
// read as something it is not, and two titles that look the same can differ
// by one. The two joiners that emoji sequences and several scripts are
// spelled with are not hidden in this sense and are kept.
func Hidden(char rune) bool {
	switch {
	case char == 0x00ad, char == 0x061c, char == 0x180e, char == 0x200b, char == 0x200e, char == 0x200f, char == 0x2060, char == 0xfeff:
		return true
	case char >= 0x202a && char <= 0x202e, char >= 0x2061 && char <= 0x2064, char >= 0x2066 && char <= 0x206f:
		return true
	case char >= 0xfff9 && char <= 0xfffb:
		return true
	}
	return false
}

// lineBreak reports the Unicode line and paragraph separators, which are
// line breaks that are not control characters.
func lineBreak(char rune) bool { return char == 0x2028 || char == 0x2029 }

// clean removes what no task field should carry. An imported file is someone
// else's bytes: a control character in a title would reach every terminal
// that lists it, and a hidden one makes the title read as something else.
// Tabs and line breaks become spaces; line breaks are kept only where the
// caller allows them, and hidden characters only where the caller keeps
// them, which is in notes, where right-to-left prose needs its marks. It
// reports which of the two kinds it removed.
func clean(text string, keepNewlines, keepHidden bool) (cleaned string, controls, hidden bool) {
	cleaned = strings.Map(func(char rune) rune {
		switch {
		case (char == '\n' || lineBreak(char)) && keepNewlines:
			return '\n'
		case char == '\t' || char == '\n' || char == '\r' || lineBreak(char):
			return ' '
		case unicode.IsControl(char):
			controls = true
			return -1
		case Hidden(char) && !keepHidden:
			hidden = true
			return -1
		}
		return char
	}, text)
	return cleaned, controls, hidden
}

// cleanTitle makes a source title one trimmed line, which is what a record's
// title is.
func cleanTitle(text string) string {
	text, _, _ = clean(text, false, false)
	return oneLine(text)
}

func asciiSpace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\n' || char == '\f' || char == '\r'
}

// oneLine trims a text and makes every run of whitespace inside it one
// space. A text that is already in that form is returned as it is: most are,
// and a title can be as long as the file.
func oneLine(text string) string {
	text = strings.TrimSpace(text)
	tidy := true
	for index := 0; index < len(text) && tidy; index++ {
		char := text[index]
		tidy = !asciiSpace(char) || (char == ' ' && !asciiSpace(text[index+1]))
	}
	if tidy {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	gap := false
	for index := 0; index < len(text); index++ {
		if asciiSpace(text[index]) {
			gap = true
			continue
		}
		if gap {
			out.WriteByte(' ')
			gap = false
		}
		out.WriteByte(text[index])
	}
	return out.String()
}

// matchable is a title without the characters that cannot be seen, joiners
// included, so that two titles a person reads as the same are compared as
// the same.
func matchable(title string) string {
	return strings.Map(func(char rune) rune {
		if Hidden(char) || char == 0x200c || char == 0x200d || unicode.IsControl(char) {
			return -1
		}
		return char
	}, title)
}

// setTitle stores the title, naming the item when the source left it blank:
// a task needs a title, and inventing one silently would hide that.
func (n *node) setTitle(text string) {
	_, controls, hidden := clean(text, false, false)
	original := strings.ToValidUTF8(strings.TrimSpace(text), "")
	if controls {
		n.lose(LostControlCharacters, "title", original, LossChanged, "control characters were removed from the title")
	}
	if hidden {
		n.lose(LostHiddenCharacters, "title", original, LossChanged,
			"characters that cannot be seen (zero-width, or setting the direction of text) were removed from the title")
	}
	n.title = cleanTitle(text)
	if n.title == "" {
		n.title = "Untitled"
		n.warn(WarnUntitled, "title", "", "the source has no title for this item; it is imported as \"Untitled\"")
	}
}

// addNotes appends free text to the item's notes. Each call adds one block,
// which may hold several lines.
func (n *node) addNotes(text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	text, controls, _ := clean(text, true, true)
	if controls {
		n.lose(LostControlCharacters, "notes", "control characters", LossChanged, "control characters were removed from the notes")
	}
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	n.notes = append(n.notes, text)
}

// eachPart calls each for every part of text between any of the separator
// characters, without first building the list of parts.
func eachPart(text, separators string, each func(part string)) {
	for {
		index := strings.IndexAny(text, separators)
		if index < 0 {
			each(text)
			return
		}
		each(text[:index])
		text = text[index+1:]
	}
}

var tooManyTags = "an imported task keeps at most " + strconv.Itoa(MaxTags) + " tags"

// addTags stores source labels as Tasks tags.
func (n *node) addTags(field string, labels ...string) {
	for _, label := range labels {
		n.addTag(field, label)
	}
}

// addTag stores one source label as a Tasks tag. A label keeps a leading "@"
// only when the source spelled it as a context; whitespace inside a label
// becomes a hyphen because a tag is one word. A task keeps MaxTags tags;
// more than that are reported and not imported.
func (n *node) addTag(field, label string) {
	if n.counts != nil && n.counts.refusal != nil {
		// The file is already refused; one cell can hold a million labels.
		return
	}
	original := label
	tag, _, _ := clean(label, false, false)
	tag = strings.TrimPrefix(strings.TrimSpace(tag), "#")
	if strings.IndexFunc(tag, unicode.IsSpace) >= 0 {
		tag = strings.Join(strings.FieldsFunc(tag, unicode.IsSpace), "-")
	}
	if tag == "" || tag == "@" {
		return
	}
	if tag == deferTag {
		n.lose(LostReservedTag, field, original, LossDropped,
			"\"defer\" is the tag that puts a task on hold; importing it would hide the task")
		return
	}
	for _, existing := range n.tags {
		if existing == tag {
			return
		}
	}
	if len(n.tags) >= MaxTags {
		n.lose(LostTooManyTags, field, original, LossDropped, tooManyTags)
		return
	}
	if tag != strings.TrimSpace(original) {
		n.lose(LostTagChanged, field, original, LossChanged,
			"a tag is one word: spaces become hyphens, and a leading # and characters that cannot be seen are removed")
	}
	n.tags = append(n.tags, tag)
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
	code, reason := LostLinkAsText, "only http and https addresses are kept as links; this one is kept in the notes as text"
	if links.ValidFormalURL(target) {
		code, reason = LostTooManyLinks, "a task holds at most 50 links; this one is kept in the notes as text"
	}
	n.lose(code, field, target, LossChanged, reason)
	n.addNotes(target)
}

// rowReader reads delimited text one row at a time, so a file with more rows
// than an import allows is refused at the row that passes the limit and the
// rest is never read. Quoting is strict RFC 4180: a stray or unterminated
// quote is refused with its line, because reading on past one can merge rows
// without a sign. A row may be shorter or longer than the header.
type rowReader struct {
	reader *csv.Reader
}

// newRows opens the source. It first makes sure no row is wider or longer
// than an import allows: the row reader builds a whole row, and every cell
// of it, before handing the row over, and for one line of a million
// delimiters or one cell of several megabytes that costs many times the
// line's own size.
func newRows(source []byte, delimiter rune) (*rowReader, *Refusal) {
	if refusal := rowLimits(source, byte(delimiter)); refusal != nil {
		return nil, refusal
	}
	reader := csv.NewReader(&lineEndings{source: source})
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	return &rowReader{reader: reader}, nil
}

// lineEndings hands a delimited file to the row reader with every carriage
// return that stands alone turned into a line feed. The row reader ends a row
// at a line feed, with or without a carriage return before it, and takes a
// lone carriage return for text; a file saved with the old Macintosh line
// ending (one of the CSV choices a spreadsheet offers) would otherwise be one
// long header row and no tasks. Nothing is copied: the bytes are translated
// as they are read.
type lineEndings struct {
	source []byte
	offset int
}

func (l *lineEndings) Read(into []byte) (int, error) {
	if l.offset >= len(l.source) {
		return 0, io.EOF
	}
	count := copy(into, l.source[l.offset:])
	for index := 0; index < count; index++ {
		if into[index] == '\r' && !followedByLineFeed(l.source, l.offset+index) {
			into[index] = '\n'
		}
	}
	l.offset += count
	return count, nil
}

func followedByLineFeed(source []byte, index int) bool {
	return index+1 < len(source) && source[index+1] == '\n'
}

// firstLine is the text before the first line ending of any of the three kinds.
func firstLine(text []byte) []byte {
	if index := bytes.IndexAny(text, "\r\n"); index >= 0 {
		return text[:index]
	}
	return text
}

// rowLimits refuses the first row with more than MaxColumns cells or more
// than MaxRowBytes bytes. A delimiter or a line break inside quotes is text.
// Quotes are matched by parity, which agrees with the strict reader wherever
// the reader accepts the row at all. A row ends at a line feed, a carriage
// return and line feed, or a lone carriage return, and its length is counted
// without that ending.
func rowLimits(source []byte, delimiter byte) *Refusal {
	cells, line, start, begun, quoted := 1, 1, 1, 0, false
	long := func() *Refusal {
		return refuseAt(start, RefusalMalformed,
			"the row starting on line %d is longer than %d bytes (1 MiB); that is not a row of a task list", start, MaxRowBytes)
	}
	for index, char := range source {
		switch {
		case char == '"':
			quoted = !quoted
		case char == '\n' || (char == '\r' && !followedByLineFeed(source, index)):
			line++
			if !quoted {
				length := index - begun
				if char == '\n' && index > begun && source[index-1] == '\r' {
					length--
				}
				if length > MaxRowBytes {
					return long()
				}
				cells, start, begun = 1, line, index+1
			}
		case char == delimiter && !quoted:
			cells++
			if cells > MaxColumns {
				return refuseAt(start, RefusalMalformed,
					"line %d has more than %d columns; that is not a task list", start, MaxColumns)
			}
		}
	}
	if len(source)-begun > MaxRowBytes {
		return long()
	}
	return nil
}

// next returns the next row and the line it starts on, and false at the end.
func (r *rowReader) next() ([]string, int, bool, *Refusal) {
	row, err := r.reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, 0, false, nil
		}
		line := 0
		if parseErr, ok := err.(*csv.ParseError); ok {
			line = parseErr.StartLine
		}
		return nil, 0, false, refuseAt(line, RefusalMalformed, "the file is not readable as delimited text: %s", err.Error())
	}
	line, _ := r.reader.FieldPos(0)
	return row, line, true, nil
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
