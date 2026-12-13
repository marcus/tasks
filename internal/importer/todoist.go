package importer

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/temporal"
)

// The Todoist project export: one row per task, section or comment, with the
// columns Todoist documents for its CSV templates. See
// testdata/fixtures/import/README.md for the vendor documentation this follows.

var todoistColumns = []string{
	"TYPE", "CONTENT", "DESCRIPTION", "PRIORITY", "INDENT", "AUTHOR", "RESPONSIBLE",
	"DATE", "DATE_LANG", "TIMEZONE", "DURATION", "DURATION_UNIT", "DEADLINE",
	"DEADLINE_LANG", "META", "IS_COLLAPSED",
}

var (
	todoistLabel     = regexp.MustCompile(`(^|\s)@([^\s@]+)`)
	todoistRecurring = regexp.MustCompile(`\A(?:every!?|ev!?|after|daily|weekly|monthly|yearly|annually|quarterly|biweekly|fortnightly|everyday)(?:\s|\z)`)
	todoistClause    = regexp.MustCompile(`\s+(at|starting|from|ending|until|for)\s+`)
)

func (p *parser) parseTodoist(source []byte) (*document, *Refusal) {
	rows, lines, refusal := readRows(source, ',')
	if refusal != nil {
		return nil, refusal
	}
	if len(rows) == 0 {
		return nil, refuse(RefusalMalformed, "the file is empty")
	}
	column := map[string]int{}
	doc := &document{mapping: []MappingNote{
		{Source: "section rows", Target: "projects", Rule: "each section becomes a project; tasks before the first section are filed directly"},
		{Source: "INDENT", Target: "subtasks", Rule: "an indented task becomes a subtask of the task above it"},
		{Source: "PRIORITY", Target: "priority", Rule: "1 → A, 2 → B, 3 → C, 4 or empty → no priority"},
		{Source: "DATE", Target: "deadline", Rule: "the date becomes the deadline; when the row also has a DEADLINE, DATE becomes the start date"},
		{Source: "DEADLINE", Target: "deadline", Rule: "kept as the deadline"},
		{Source: "recurring DATE", Target: "repeat", Rule: "\"every …\" keeps its schedule and lands on the next date still ahead; \"every! …\" and \"after …\" count from completion"},
		{Source: "@label in CONTENT", Target: "tags", Rule: "each label becomes a tag and is removed from the title"},
		{Source: "note rows and DESCRIPTION", Target: "notes", Rule: "kept as text in the task notes"},
	}}
	for index, name := range rows[0] {
		key := strings.ToUpper(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		known := false
		for _, candidate := range todoistColumns {
			if candidate == key {
				known = true
				break
			}
		}
		if !known {
			doc.warn(WarnUnknownColumn, name, "", "column \""+strings.TrimSpace(name)+"\" is not part of the Todoist export and is not imported", lines[0])
			continue
		}
		if _, seen := column[key]; !seen {
			column[key] = index
		}
	}
	for _, required := range []string{"TYPE", "CONTENT"} {
		if _, present := column[required]; !present {
			return nil, refuseAt(lines[0], RefusalMalformed, "the header row has no %s column, so this is not a Todoist CSV export", required)
		}
	}
	get := func(row []string, name string) string {
		index, present := column[name]
		if !present {
			return ""
		}
		return cell(row, index)
	}

	var section *node   // the project later tasks belong to
	var last *node      // the task or section a note row attaches to
	levels := []*node{} // the open task at each indent level
	file := func(item *node, indent int) {
		if indent > len(levels)+1 {
			item.warn(WarnStructure, "INDENT", strconv.Itoa(indent),
				"indent "+strconv.Itoa(indent)+" skips a level; the task is nested one level under the task above it")
			indent = len(levels) + 1
		}
		levels = levels[:indent-1]
		switch {
		case indent > 1:
			parent := levels[indent-2]
			parent.children = append(parent.children, item)
		case section != nil:
			section.children = append(section.children, item)
		default:
			doc.roots = append(doc.roots, item)
		}
		levels = append(levels, item)
	}

	for index := 1; index < len(rows); index++ {
		row, line := rows[index], lines[index]
		if blankRow(row) {
			continue
		}
		kind := strings.ToLower(get(row, "TYPE"))
		content := get(row, "CONTENT")
		switch kind {
		case "section":
			section = &node{project: true, line: line}
			section.setTitle(content)
			section.addNotes(get(row, "DESCRIPTION"))
			if strings.EqualFold(get(row, "IS_COLLAPSED"), "true") {
				section.lose("IS_COLLAPSED", "TRUE", LossDropped, "Tasks does not remember whether a project is collapsed")
			}
			doc.roots = append(doc.roots, section)
			levels = levels[:0]
			last = section
		case "task":
			item := &node{line: line}
			title := todoistLabel.ReplaceAllStringFunc(content, func(match string) string {
				item.addTags("@label", strings.TrimSpace(match)[1:])
				return " "
			})
			item.setTitle(title)
			item.addNotes(get(row, "DESCRIPTION"))
			switch priority := get(row, "PRIORITY"); priority {
			case "1":
				item.priority = "A"
			case "2":
				item.priority = "B"
			case "3":
				item.priority = "C"
			case "4", "":
			default:
				item.lose("PRIORITY", priority, LossDropped, "Todoist priorities run from 1 to 4")
			}
			indent := 1
			if text := get(row, "INDENT"); text != "" {
				parsed, err := strconv.Atoi(text)
				if err != nil || parsed < 1 {
					return nil, refuseAt(line, RefusalMalformed, "row %d has INDENT %q; expected a level from 1 up", line, text)
				}
				indent = parsed
			}
			p.todoistDates(item, row, get)
			if author := get(row, "AUTHOR"); author != "" {
				item.lose("AUTHOR", author, LossDropped, "Tasks does not record who created a task")
			}
			if responsible := get(row, "RESPONSIBLE"); responsible != "" {
				item.lose("RESPONSIBLE", responsible, LossDropped,
					"a Todoist assignee is a user name; delegate the task in Tasks to hand it to a person")
			}
			if duration := get(row, "DURATION"); duration != "" && !strings.EqualFold(get(row, "DURATION_UNIT"), "none") {
				item.lose("DURATION", strings.TrimSpace(duration+" "+get(row, "DURATION_UNIT")), LossDropped, "Tasks has no duration field")
			}
			file(item, indent)
			last = item
		case "note":
			if strings.TrimSpace(content) == "" {
				continue
			}
			if last == nil {
				doc.losses = append(doc.losses, Loss{Field: "note", Value: content, Kind: LossDropped,
					Reason: "a comment on the project itself has no task to attach to"})
				continue
			}
			last.addNotes(content)
			last.lose("note", content, LossChanged, "a Todoist comment is kept as text in the notes")
		case "meta":
			doc.losses = append(doc.losses, Loss{Field: "meta", Value: content, Kind: LossDropped,
				Reason: "project view settings are not imported"})
		default:
			doc.warn(WarnStructure, "TYPE", get(row, "TYPE"),
				"row "+strconv.Itoa(line)+" has TYPE \""+get(row, "TYPE")+"\", which is not task, section or note; the row is not imported", line)
			doc.losses = append(doc.losses, Loss{Field: "TYPE " + get(row, "TYPE"), Value: content, Kind: LossDropped,
				Reason: "only task, section and note rows are imported"})
		}
		if meta := get(row, "META"); meta != "" && kind != "meta" {
			doc.losses = append(doc.losses, Loss{Field: "meta", Value: meta, Kind: LossDropped,
				Reason: "project view settings are not imported"})
		}
	}
	return doc, nil
}

// todoistDates reads DATE and DEADLINE. DATE is free text in the language
// DATE_LANG names; only English is read as words, and anything not understood
// is reported with its original text rather than approximated.
func (p *parser) todoistDates(item *node, row []string, get func([]string, string) string) {
	deadlineText := get(row, "DEADLINE")
	var deadline *When
	if deadlineText != "" {
		if when, ok := p.readDate(item, "DEADLINE", deadlineText); ok {
			deadline = p.settle(item, "DEADLINE", deadlineText, when)
		} else {
			item.lose("DEADLINE", deadlineText, LossDropped, "Tasks could not read it as a date")
		}
	}
	text := get(row, "DATE")
	if text == "" {
		item.due = deadline
		return
	}
	place := func(when *When) {
		if deadline != nil {
			item.start, item.due = when, deadline
			return
		}
		item.due = when
	}
	english := get(row, "DATE_LANG") == "" || strings.HasPrefix(strings.ToLower(get(row, "DATE_LANG")), "en")
	lower := strings.ToLower(cleanTitle(text))
	if english && todoistRecurring.MatchString(lower) {
		item.due = deadline
		p.todoistRecurring(item, text, lower, get(row, "TIMEZONE"), place)
		return
	}
	when, ok := p.readDate(item, "DATE", text)
	if !ok {
		reason := "Tasks could not read it as a date"
		if !english {
			reason = "it is written in " + get(row, "DATE_LANG") + ", and Tasks reads dates written in English or as numbers"
		}
		item.lose("DATE", text, LossDropped, reason)
		item.due = deadline
		return
	}
	p.zone(item, "TIMEZONE", when, get(row, "TIMEZONE"))
	place(p.settle(item, "DATE", text, when))
}

// todoistRecurring reads "every …" text. The schedule itself goes through
// the engine's recurrence parser; this only separates the parts Todoist
// writes around it: a time, a start date and an end.
func (p *parser) todoistRecurring(item *node, original, lower, zone string, place func(*When)) {
	fromCompletion := false
	for _, prefix := range []string{"every!", "ev!"} {
		if strings.HasPrefix(lower, prefix) {
			fromCompletion = true
			lower = "every" + lower[len(prefix):]
		}
	}
	switch {
	case strings.HasPrefix(lower, "after "):
		fromCompletion = true
		lower = "every " + lower[len("after "):]
	case strings.HasPrefix(lower, "ev "):
		lower = "every " + lower[len("ev "):]
	case lower == "everyday":
		lower = "every day"
	}

	clauses := map[string]string{}
	phrase := lower
	if spans := todoistClause.FindAllStringSubmatchIndex(lower, -1); len(spans) > 0 {
		phrase = lower[:spans[0][0]]
		for index, span := range spans {
			end := len(lower)
			if index+1 < len(spans) {
				end = spans[index+1][0]
			}
			clauses[lower[span[2]:span[3]]] = strings.TrimSpace(lower[span[1]:end])
		}
	}
	phrase = strings.NewReplacer("every other ", "every 2 ", "every workday", "every weekday").Replace(phrase)

	prefix := "++"
	if fromCompletion {
		prefix = ".+"
	}
	parsed := recur.Parse(phrase, prefix)
	reason := ""
	switch {
	case parsed.Error != "" || parsed.Canonical == "off":
		reason = "no exact equivalent in Tasks repeats"
	case fromCompletion && recur.Calendar(parsed.Canonical):
		reason = "a repeat counted from completion can only be a plain interval in Tasks"
	}

	// The start of the series: Todoist exports the schedule without its next
	// date unless the text says "starting".
	var when *When
	startText := clauses["starting"]
	if startText == "" {
		startText = clauses["from"]
	}
	if startText != "" {
		if start, ok := p.readDate(item, "DATE", startText); ok {
			when = start
		}
	}
	if when == nil && parsed.Error == "" && parsed.Canonical != "off" {
		first, ok := firstOccurrence(parsed.Canonical, p.env.Today)
		if !ok && reason == "" {
			reason = "Tasks cannot reach a next date for it"
		} else if ok {
			when = &When{Date: first.ISO()}
			item.warn(WarnRecurrenceStart, "DATE", original,
				"the export does not say when \""+original+"\" is next due; Tasks starts it on "+when.Date)
		}
	}
	if when != nil {
		if at := clauses["at"]; at != "" {
			value, err := temporal.ParseExpression("2000-01-01 "+at, temporal.ParseOptions{Today: p.env.Today})
			if err != nil || value.LocalTime == "" {
				item.lose("DATE time", at, LossDropped, "Tasks could not read it as one time of day")
			} else {
				when.Time = value.LocalTime
				p.zone(item, "TIMEZONE", when, zone)
			}
		}
		when = p.settle(item, "DATE", original, when)
	}
	if when != nil {
		place(when)
	}
	if reason != "" {
		kept := "the task is imported without a date"
		if when != nil {
			kept = "the task is imported once, on " + when.Date
		}
		item.lose("DATE", original, LossDropped, reason+"; "+kept)
		return
	}
	if !p.setRecurrence(item, "DATE", original, parsed.Canonical) {
		return
	}
	for _, key := range []string{"ending", "until", "for"} {
		if clauses[key] != "" {
			item.lose("DATE end", key+" "+clauses[key], LossDropped,
				"Tasks repeats have no end; this one keeps repeating until you stop it")
		}
	}
}
