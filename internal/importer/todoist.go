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

var todoistWords = strings.NewReplacer("every other ", "every 2 ", "every workday", "every weekday")

var (
	todoistLabel     = regexp.MustCompile(`(^|\s)@([^\s@]+)`)
	todoistRecurring = regexp.MustCompile(`\A(?:every!?|ev!?|after|daily|weekly|monthly|yearly|annually|quarterly|biweekly|fortnightly|everyday)(?:\s|\z)`)
	todoistClause    = regexp.MustCompile(`\s+(at|starting|from|ending|until|for)\s+`)
)

func (p *parser) parseTodoist(source []byte) (*document, *Refusal) {
	rows, refusal := newRows(source, ',')
	if refusal != nil {
		return nil, refusal
	}
	header, headerLine, found, refusal := rows.next()
	if refusal != nil {
		return nil, refusal
	}
	if !found {
		return nil, refuse(RefusalMalformed, "the file is empty")
	}
	column := map[string]int{}
	doc := p.document(
		MappingNote{Source: "section rows", Target: "projects", Rule: "each section becomes a project; tasks before the first section are filed directly"},
		MappingNote{Source: "INDENT", Target: "subtasks", Rule: "an indented task becomes a subtask of the task above it"},
		MappingNote{Source: "PRIORITY", Target: "priority", Rule: "1 → A, 2 → B, 3 → C, 4 or empty → no priority"},
		MappingNote{Source: "DATE", Target: "deadline", Rule: "the date becomes the deadline; when the row also has a DEADLINE, DATE becomes the start date"},
		MappingNote{Source: "DEADLINE", Target: "deadline", Rule: "kept as the deadline"},
		MappingNote{Source: "recurring DATE", Target: "repeat", Rule: "\"every …\" keeps its schedule and lands on the next date still ahead; \"every! …\" and \"after …\" count from completion"},
		MappingNote{Source: "@label in CONTENT", Target: "tags", Rule: "each label becomes a tag and is removed from the title"},
		MappingNote{Source: "note rows and DESCRIPTION", Target: "notes", Rule: "kept as text in the task notes"},
	)
	for index, name := range header {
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
			doc.warn(WarnUnknownColumn, name, "", "column \""+quoted(strings.TrimSpace(name))+"\" is not part of the Todoist export and is not imported", headerLine)
			continue
		}
		if _, seen := column[key]; !seen {
			column[key] = index
		}
	}
	for _, required := range []string{"TYPE", "CONTENT"} {
		if _, present := column[required]; !present {
			return nil, refuseAt(headerLine, RefusalMalformed, "the header row has no %s column, so this is not a Todoist CSV export", required)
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
			p.place(doc, levels[indent-2], item)
		case section != nil:
			p.place(doc, section, item)
		default:
			p.place(doc, nil, item)
		}
		levels = append(levels, item)
	}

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
		kind := strings.ToLower(get(row, "TYPE"))
		content := get(row, "CONTENT")
		switch kind {
		case "section":
			section = p.node(line)
			section.project = true
			section.setTitle(content)
			section.addNotes(get(row, "DESCRIPTION"))
			if strings.EqualFold(get(row, "IS_COLLAPSED"), "true") {
				section.lose(LostViewSetting, "IS_COLLAPSED", "TRUE", LossDropped, "whether a project is collapsed is not imported")
			}
			p.place(doc, nil, section)
			levels = levels[:0]
			last = section
		case "task":
			item := p.node(line)
			title := todoistLabel.ReplaceAllStringFunc(content, func(match string) string {
				item.addTag("@label", strings.TrimSpace(match)[1:])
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
				item.lose(LostPriority, "PRIORITY", priority, LossDropped, "Todoist priorities run from 1 to 4")
			}
			indent := 1
			if text := get(row, "INDENT"); text != "" {
				parsed, err := strconv.Atoi(text)
				if err != nil || parsed < 1 {
					return nil, refuseAt(line, RefusalMalformed, "row %d has INDENT %q; expected a level from 1 up", line, quoted(text))
				}
				indent = parsed
			}
			p.todoistDates(item, row, get)
			if author := get(row, "AUTHOR"); author != "" {
				item.lose(LostAuthor, "AUTHOR", author, LossDropped, "who created a task is not imported")
			}
			if responsible := get(row, "RESPONSIBLE"); responsible != "" {
				item.lose(LostAssignee, "RESPONSIBLE", responsible, LossDropped,
					"an assignee is not imported; hand the task to a person after importing")
			}
			if duration := get(row, "DURATION"); duration != "" && !strings.EqualFold(get(row, "DURATION_UNIT"), "none") {
				item.lose(LostDuration, "DURATION", strings.TrimSpace(duration+" "+get(row, "DURATION_UNIT")), LossDropped, "duration is not imported")
			}
			file(item, indent)
			last = item
		case "note":
			if strings.TrimSpace(content) == "" {
				continue
			}
			if last == nil {
				doc.lose(LostOrphanComment, "note", content, LossDropped, "a comment on the project itself has no task to attach to", line)
				continue
			}
			last.addNotes(content)
			last.lose(LostComment, "note", content, LossChanged, "a Todoist comment is kept as text in the notes")
		case "meta":
			doc.lose(LostViewSetting, "meta", content, LossDropped, "project view settings are not imported", line)
		default:
			doc.warn(WarnStructure, "TYPE", get(row, "TYPE"),
				"row "+strconv.Itoa(line)+" has TYPE \""+quoted(get(row, "TYPE"))+"\", which is not task, section or note; the row is not imported", line)
			doc.lose(LostUnknownRow, "TYPE", get(row, "TYPE")+": "+content, LossDropped, "only task, section and note rows are imported", line)
		}
		if meta := get(row, "META"); meta != "" && kind != "meta" {
			doc.lose(LostViewSetting, "meta", meta, LossDropped, "project view settings are not imported", line)
		}
	}
	if len(p.assumedZones) > 0 {
		zones := p.assumedZones
		named := strings.Join(zones, ", ")
		if len(zones) > 5 {
			named = strings.Join(zones[:5], ", ") + " and " + strconv.Itoa(len(zones)-5) + " more"
		}
		doc.mapping = append(doc.mapping, MappingNote{Source: "TIMEZONE", Target: "time zone",
			Rule: "assumed, not stated by the file: TIMEZONE is the zone of the Todoist account (" + named +
				"), and every timed date is read as a time in it; a task meant for another zone, or for no zone, will be off"})
	}
	return doc, p.over()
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
			item.lose(LostDateUnreadable, "DEADLINE", deadlineText, LossDropped, "it could not be read as a date")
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
		code, reason := LostDateUnreadable, "it could not be read as a date"
		if !english {
			code, reason = LostDateLanguage, "it is written in "+quoted(get(row, "DATE_LANG"))+", and only dates written in English or as numbers are read"
		}
		item.lose(code, "DATE", text, LossDropped, reason)
		item.due = deadline
		return
	}
	pinned := p.accountZone(item, when, get(row, "TIMEZONE"))
	when = p.settle(item, "DATE", text, when)
	p.zoneAssumed(item, when, pinned)
	place(when)
}

// accountZone pins a timed date to the export's TIMEZONE, and reports
// whether it did. TIMEZONE is the zone of the Todoist account that made the
// export, not of the task: Todoist exports no zone per task, so a task set to
// a floating time or made while travelling is not told apart. The time is
// still pinned, because that is right for most tasks, but it is an
// assumption, and zoneAssumed says so.
func (p *parser) accountZone(item *node, when *When, zone string) bool {
	if when == nil || when.Timezone != "" {
		return false
	}
	p.zone(item, "TIMEZONE", when, zone)
	return when.Timezone != ""
}

// zoneAssumed states the assumption on the item whose time was pinned, once
// the time is known to be kept, and remembers the zone for the mapping.
func (p *parser) zoneAssumed(item *node, when *When, pinned bool) {
	if !pinned || when == nil || when.Timezone == "" {
		return
	}
	item.warn(WarnTimezoneAssumed, "TIMEZONE", when.Timezone,
		when.Time+" is assumed to be a time in "+when.Timezone+
			": TIMEZONE is the zone of the Todoist account, and the export gives no zone for each task")
	for _, seen := range p.assumedZones {
		if seen == when.Timezone {
			return
		}
	}
	p.assumedZones = append(p.assumedZones, when.Timezone)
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
	// A phrase has a handful of clauses. The matches are capped so a cell of
	// nothing but clause words is not listed whole; whatever follows the
	// last one read stays in it and is reported with it.
	if spans := todoistClause.FindAllStringSubmatchIndex(lower, 8); len(spans) > 0 {
		phrase = lower[:spans[0][0]]
		for index, span := range spans {
			end := len(lower)
			if index+1 < len(spans) {
				end = spans[index+1][0]
			}
			clauses[lower[span[2]:span[3]]] = strings.TrimSpace(lower[span[1]:end])
		}
	}
	phrase = todoistWords.Replace(phrase)

	prefix := "++"
	if fromCompletion {
		prefix = ".+"
	}
	parsed := recur.Parse(phrase, prefix)
	code, reason := LostRepeatUnsupported, ""
	switch {
	case parsed.Error != "" || parsed.Canonical == "off":
		reason = "this repeat has no exact equivalent"
	case fromCompletion && recur.Calendar(parsed.Canonical):
		reason = "a repeat counted from completion can only be a plain interval"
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
			code, reason = LostRepeatOutOfRange, "no next date can be reached for it"
		} else if ok {
			when = &When{Date: first.ISO()}
			item.warn(WarnRecurrenceStart, "DATE", original,
				"the export does not say when \""+quoted(original)+"\" is next due; it starts on "+when.Date)
		}
	}
	pinned := false
	if when != nil {
		if at := clauses["at"]; at != "" {
			value, err := temporal.ParseExpression("2000-01-01 "+at, temporal.ParseOptions{Today: p.env.Today})
			if err != nil || value.LocalTime == "" {
				item.lose(LostTimeUnreadable, "DATE time", at, LossDropped, "it could not be read as one time of day")
			} else {
				when.Time = value.LocalTime
				pinned = p.accountZone(item, when, zone)
			}
		}
		when = p.settle(item, "DATE", original, when)
		p.zoneAssumed(item, when, pinned)
	}
	if when != nil {
		place(when)
	}
	if reason != "" {
		kept := "the task is imported without a date"
		if when != nil {
			kept = "the task is imported once, on " + when.Date
		}
		item.lose(code, "DATE", original, LossDropped, reason+"; "+kept)
		return
	}
	if item.start != nil && item.due != nil {
		// With a DEADLINE as well, DATE is the start date, and it is DATE
		// that Todoist repeats.
		item.repeatsFrom = "DATE"
	}
	if !p.setRecurrence(item, "DATE", original, parsed.Canonical) {
		return
	}
	for _, key := range []string{"ending", "until", "for"} {
		if clauses[key] != "" {
			item.lose(LostRepeatEnd, "DATE end", key+" "+clauses[key], LossDropped,
				"the end of a repeat is not kept; this one keeps repeating until you stop it")
		}
	}
}
