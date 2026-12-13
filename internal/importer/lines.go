package importer

import "strings"

// lineScanner walks a text one line at a time without copying it. A line ends
// at a line feed, a carriage return and line feed, or a lone carriage return,
// and lines are numbered from 1. Splitting a whole file into a slice of lines
// costs sixteen bytes a line before the first one is read, which for a file
// of short lines is several times the file itself.
type lineScanner struct {
	text   string
	offset int
	number int
}

// next returns the next line and its number, and false at the end.
func (s *lineScanner) next() (string, int, bool) {
	if s.offset > len(s.text) {
		return "", 0, false
	}
	rest := s.text[s.offset:]
	s.number++
	end := strings.IndexAny(rest, "\r\n")
	if end < 0 {
		s.offset = len(s.text) + 1
		if rest == "" {
			return "", 0, false
		}
		return rest, s.number, true
	}
	s.offset += end + 1
	if rest[end] == '\r' && end+1 < len(rest) && rest[end+1] == '\n' {
		s.offset++
	}
	return rest[:end], s.number, true
}
