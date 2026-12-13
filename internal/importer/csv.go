package importer

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/temporal"
)

// Generic CSV: a header row and one task per row. The column mapping is
// explicit (given by the caller, or suggested from the header names and
// shown in the proposal), and every column that feeds no field is reported.

// CSVFields are the import fields a column can feed, in documentation order.
var CSVFields = []string{"title", "notes", "project", "tags", "priority", "start", "due", "completed", "url", "id"}

// csvSynonyms are the header names each field is suggested from, most
// specific first. Matching ignores case, spaces, hyphens and underscores.
var csvSynonyms = map[string][]string{
	"title":     {"title", "task", "task name", "name", "content", "summary", "subject", "todo", "to do", "item"},
	"notes":     {"notes", "note", "description", "details", "body", "comment", "comments"},
	"project":   {"project", "list", "folder", "section", "area", "category"},
	"tags":      {"tags", "tag", "labels", "label", "contexts", "context"},
	"priority":  {"priority", "importance"},
	"start":     {"start", "start date", "defer", "defer date", "defer until", "scheduled", "begin"},
	"due":       {"due", "due date", "deadline", "due on", "date"},
	"completed": {"completed", "done", "complete", "status", "completed date", "completion date", "completed at", "completed on"},
	"url":       {"url", "link"},
	"id":        {"id", "uid", "identifier"},
}

var csvHeaderNoise = regexp.MustCompile(`[\s_\-]+`)

func csvHeaderKey(header string) string {
	return strings.TrimSpace(csvHeaderNoise.ReplaceAllString(strings.ToLower(header), " "))
}

// csvDelimiter picks the delimiter the header row uses, or 0 when the row
// holds none of the three.
func csvDelimiter(header string) rune {
	best, count := rune(0), 0
	for _, candidate := range []rune{',', ';', '\t'} {
		found, quoted := 0, false
		for _, char := range header {
			switch {
			case char == '"':
				quoted = !quoted
			case char == candidate && !quoted:
				found++
			}
		}
		if found > count {
			best, count = candidate, found
		}
	}
	return best
}

// splitHeader reads the header row. A header wider or longer than an import
// allows is refused here as it is anywhere else, so detection can say so.
func splitHeader(header string, delimiter rune) ([]string, *Refusal) {
	rows, refusal := newRows([]byte(header), delimiter)
	if refusal != nil {
		return nil, refusal
	}
	row, _, _, _ := rows.next()
	return row, nil
}

// suggestColumn finds the header a field is usually called by.
func suggestColumn(headers []string, field string, taken ...int) (int, bool) {
	used := map[int]bool{}
	for _, index := range taken {
		used[index] = true
	}
	for _, synonym := range csvSynonyms[field] {
		for index, header := range headers {
			if !used[index] && csvHeaderKey(header) == synonym {
				return index, true
			}
		}
	}
	return -1, false
}

func (p *parser) parseCSV(source []byte) (*document, *Refusal) {
	delimiter := csvDelimiter(string(firstLine(source)))
	if delimiter == 0 {
		delimiter = ','
	}
	rows, refusal := newRows(source, delimiter)
	if refusal != nil {
		return nil, refusal
	}
	headers, headerLine, found, refusal := rows.next()
	if refusal != nil {
		return nil, refusal
	}
	if !found {
		return nil, refuse(RefusalMalformed, "the file is empty")
	}

	// Explicit choices first, then suggestions for whatever is left.
	column := map[string]int{}
	taken := []int{}
	explicit := make([]string, 0, len(p.options.Columns))
	for field := range p.options.Columns {
		explicit = append(explicit, field)
	}
	sort.Strings(explicit)
	unmapped := map[string]bool{}
	for _, field := range explicit {
		if _, known := csvSynonyms[field]; !known {
			return nil, refuse(RefusalInvalidOptions, "%q is not an import field. Fields: %s.", field, strings.Join(CSVFields, ", "))
		}
		wanted := strings.TrimSpace(p.options.Columns[field])
		if wanted == "-" {
			unmapped[field] = true
			continue
		}
		found := -1
		for index, header := range headers {
			if strings.EqualFold(strings.TrimSpace(header), wanted) {
				found = index
				break
			}
		}
		if found < 0 {
			return nil, refuse(RefusalInvalidOptions, "the file has no column named %q (for %s)", wanted, field)
		}
		for _, used := range taken {
			if used == found {
				return nil, refuse(RefusalInvalidOptions, "column %q is mapped to two fields", wanted)
			}
		}
		column[field] = found
		taken = append(taken, found)
	}
	for _, field := range CSVFields {
		if _, done := column[field]; done || unmapped[field] {
			continue
		}
		if index, found := suggestColumn(headers, field, taken...); found {
			column[field] = index
			taken = append(taken, index)
		}
	}
	if _, found := column["title"]; !found {
		return nil, refuseAt(headerLine, RefusalMalformed,
			"no column holds the task title. Name it with a column mapping, for example title=<header>.")
	}

	doc := p.document(
		MappingNote{Source: "priority", Target: "priority", Rule: "high, 1, p1, A or !!! → A; medium, 2, p2, B or !! → B; low, 3, p3, C or ! → C; anything else → no priority"},
		MappingNote{Source: "completed", Target: "state", Rule: "yes, true, 1, x, done or completed → DONE; a date → DONE on that day; empty, no, false, 0 or open → open"},
		MappingNote{Source: "tags", Target: "tags", Rule: "split on commas, semicolons and vertical bars"},
		MappingNote{Source: "project", Target: "projects", Rule: "rows naming the same project are filed under one project with that name"},
		MappingNote{Source: "due", Target: "deadline", Rule: "kept as the deadline"},
		MappingNote{Source: "start", Target: "start date", Rule: "kept as the date the task becomes available"},
	)
	fieldOf := map[int]string{}
	for field, index := range column {
		fieldOf[index] = field
	}
	for index, header := range headers {
		name := strings.TrimSpace(header)
		mapping := ColumnMapping{Column: name}
		if field, mapped := fieldOf[index]; mapped {
			mapping.Field = &field
		} else if name != "" {
			doc.warn(WarnUnknownColumn, name, "", "column \""+quoted(name)+"\" feeds no import field and is not imported", headerLine)
		}
		doc.columns = append(doc.columns, mapping)
	}
	get := func(row []string, field string) string {
		index, present := column[field]
		if !present {
			return ""
		}
		return cell(row, index)
	}
	header := func(field string) string { return strings.TrimSpace(headers[column[field]]) }

	projects := map[string]*node{}
	numericPriority := false
	for {
		row, line, more, refusal := rows.next()
		if refusal == nil {
			refusal = p.over()
		}
		if refusal != nil {
			return nil, refusal
		}
		if !more {
			break
		}
		if blankRow(row) {
			continue
		}
		item := p.node(line)
		item.nativeID = get(row, "id")
		item.setTitle(get(row, "title"))
		item.addNotes(get(row, "notes"))
		if tags := get(row, "tags"); tags != "" {
			eachPart(tags, ",;|", func(tag string) { item.addTag(header("tags"), tag) })
		}
		if priority := get(row, "priority"); priority != "" {
			mapped, known := csvPriority(priority)
			if !known {
				item.lose(LostPriority, header("priority"), priority, LossDropped, "it is not a recognised priority; the task is imported without one")
			}
			if _, err := strconv.Atoi(priority); err == nil {
				numericPriority = true
			}
			item.priority = mapped
		}
		for _, field := range []string{"start", "due"} {
			text := get(row, field)
			if text == "" {
				continue
			}
			when, ok := p.readDate(item, header(field), text)
			if !ok {
				item.lose(LostDateUnreadable, header(field), text, LossDropped, "it could not be read as a date")
				continue
			}
			when = p.settle(item, header(field), text, when)
			if field == "start" {
				item.start = when
			} else {
				item.due = when
			}
		}
		if completed := get(row, "completed"); completed != "" {
			p.csvCompleted(item, header("completed"), completed)
		}
		if link := get(row, "url"); link != "" {
			item.addLink(header("url"), link, "")
		}
		for position, value := range row {
			if _, mapped := fieldOf[position]; mapped || strings.TrimSpace(value) == "" || position >= len(headers) {
				continue
			}
			item.lose(LostUnmappedColumn, strings.TrimSpace(headers[position]), strings.TrimSpace(value), LossDropped, "the column feeds no import field")
		}
		name := cleanTitle(get(row, "project"))
		if name == "" {
			p.place(doc, nil, item)
			continue
		}
		key := normalTitle(name)
		project, exists := projects[key]
		if !exists {
			project = p.node(line)
			project.project, project.title = true, name
			projects[key] = project
			p.place(doc, nil, project)
		}
		p.place(doc, project, item)
	}
	if numericPriority {
		doc.warn(WarnPriorityScale, header("priority"), "",
			"numeric priorities were read with 1 as the highest; check a few tasks if your source counts the other way", headerLine)
	}
	return doc, p.over()
}

// csvPriority reads the common spellings of a three-level priority.
func csvPriority(text string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "a", "high", "h", "1", "p1", "!!!", "urgent", "highest":
		return "A", true
	case "b", "medium", "med", "m", "2", "p2", "!!", "normal":
		return "B", true
	case "c", "low", "l", "3", "p3", "!", "lowest":
		return "C", true
	case "none", "0", "4", "p4", "-", "no":
		return "", true
	}
	return "", false
}

// csvCompleted reads a completion cell: a yes/no word, or the day it was
// completed.
func (p *parser) csvCompleted(item *node, field, text string) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "yes", "y", "true", "1", "x", "done", "completed", "complete", "closed", "✓", "✔":
		item.completed = true
		item.warn(WarnCompletionDate, field, text, "the file does not say when this was completed; it is closed as of today")
		return
	case "no", "n", "false", "0", "open", "todo", "to do", "incomplete", "not started", "needs-action", "active", "pending":
		return
	case "cancelled", "canceled", "dropped":
		item.cancelled = true
		item.warn(WarnCompletionDate, field, text, "the file does not say when this was cancelled; it is closed as of today")
		return
	}
	probe := &node{line: item.line}
	if when, ok := p.readDate(probe, field, text); ok {
		if _, valid := temporal.ParseDate(when.Date); valid {
			item.completed = true
			p.closeOn(item, field, text, when.Date)
			item.warnings = append(item.warnings, probe.warnings...)
			return
		}
	}
	item.warn(WarnUnreadableValue, field, text, "\""+quoted(text)+"\" does not say whether the task is done; it is imported as open")
}
