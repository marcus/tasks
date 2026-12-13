package importer

import (
	"regexp"
	"strconv"
	"strings"
)

// Text checklists: Markdown task lists, plain bulleted or unmarked lists, and
// TaskPaper outlines with the parameters OmniFocus documents for its
// TaskPaper export. Indentation is nesting in all three.

var (
	textCheckbox = regexp.MustCompile(`\A(?:(?:[-*+•]|\d+[.)])\s+)?\[( |x|X)\]\s+(.*)\z`)
	textBullet   = regexp.MustCompile(`\A(?:[-*+•]|\d+[.)])\s+(.*)\z`)
	textHeading  = regexp.MustCompile(`\A(#{1,6})\s+(.*?)\s*#*\z`)
	textParam    = regexp.MustCompile(`(^|\s)@([A-Za-z][A-Za-z-]*)(?:\(([^)]*)\))?`)
)

// textParams are the parameters read from an item line. Any other "@word"
// stays in the title: in a Markdown list it is ordinary text.
var textParams = map[string]bool{
	"autodone": true, "defer": true, "done": true, "due": true, "estimate": true,
	"flagged": true, "parallel": true, "planned": true, "repeat-anchor-date": true,
	"repeat-method": true, "repeat-rule": true, "repeat-schedule-type": true, "tags": true,
}

// textStructured reports whether any line is a checkbox or a bullet, which is
// what lets the format be detected rather than declared.
func textStructured(text string) bool {
	lines := lineScanner{text: text}
	for line, _, more := lines.next(); more; line, _, more = lines.next() {
		content := strings.TrimSpace(line)
		if textCheckbox.MatchString(content) || textBullet.MatchString(content) {
			return true
		}
	}
	return false
}

// textOutlined reports whether any line is a heading or a TaskPaper project,
// which also makes the unmarked lines around it notes rather than tasks.
func textOutlined(text string) bool {
	lines := lineScanner{text: text}
	for line, _, more := lines.next(); more; line, _, more = lines.next() {
		content := strings.TrimSpace(line)
		if textHeading.MatchString(content) || textProjectLine(content) {
			return true
		}
	}
	return false
}

// textIndent is the column a line starts at, a tab counting as four.
func textIndent(line string) int {
	width := 0
	for _, char := range line {
		switch char {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width
		}
	}
	return width
}

type textOpen struct {
	indent int
	item   *node
}

func (p *parser) parseText(text string) (*document, *Refusal) {
	doc := p.document(
		MappingNote{Source: "- [ ] and - [x]", Target: "tasks", Rule: "a checkbox line is a task; [x] is DONE"},
		MappingNote{Source: "indentation", Target: "subtasks", Rule: "a line indented under a task becomes its subtask"},
		MappingNote{Source: "# headings and lines ending with a colon", Target: "projects", Rule: "each becomes a project; the tasks beneath are filed in it"},
		MappingNote{Source: "other indented lines", Target: "notes", Rule: "text indented under a task that is not itself a task is kept as its notes"},
		MappingNote{Source: "@due, @defer, @done, @tags", Target: "deadline, start date, state, tags", Rule: "the TaskPaper parameters OmniFocus exports are read; any other @word stays in the title"},
		MappingNote{Source: "@repeat-rule", Target: "repeat", Rule: "an iCalendar rule with an exact equivalent is kept"},
	)
	// Whether the file is an outline decides what an unmarked line is, so it
	// is settled before the first line is read. Both passes walk the text in
	// place; neither keeps anything.
	structured := textStructured(text) || textOutlined(text)

	headings := []*node{} // open Markdown headings, by level
	levels := []int{}
	open := []textOpen{}
	attach := func(item *node, indent int) {
		for len(open) > 0 && open[len(open)-1].indent >= indent {
			open = open[:len(open)-1]
		}
		switch {
		case len(open) > 0:
			parent := open[len(open)-1].item
			if item.project && !parent.project {
				item.project = false
				item.warn(WarnStructure, "project", item.title,
					"a project cannot sit under a task; it is imported as a task with subtasks")
			}
			p.place(doc, parent, item)
		case len(headings) > 0:
			p.place(doc, headings[len(headings)-1], item)
		default:
			p.place(doc, nil, item)
		}
		open = append(open, textOpen{indent: indent, item: item})
	}

	lines := lineScanner{text: text}
	for line, number, more := lines.next(); more; line, number, more = lines.next() {
		if refusal := p.over(); refusal != nil {
			return nil, refusal
		}
		content := strings.TrimSpace(line)
		if content == "" {
			continue
		}
		indent := textIndent(line)
		if match := textHeading.FindStringSubmatch(content); match != nil && indent == 0 {
			level := len(match[1])
			for len(levels) > 0 && levels[len(levels)-1] >= level {
				levels, headings = levels[:len(levels)-1], headings[:len(headings)-1]
			}
			heading := p.node(number)
			heading.project = true
			heading.setTitle(match[2])
			if len(headings) > 0 {
				p.place(doc, headings[len(headings)-1], heading)
			} else {
				p.place(doc, nil, heading)
			}
			headings, levels = append(headings, heading), append(levels, level)
			open = open[:0]
			continue
		}
		if match := textCheckbox.FindStringSubmatch(content); match != nil {
			item := p.node(number)
			item.completed = match[1] != " "
			p.textItem(item, match[2])
			attach(item, indent)
			continue
		}
		if match := textBullet.FindStringSubmatch(content); match != nil {
			item := p.node(number)
			p.textItem(item, match[1])
			attach(item, indent)
			continue
		}
		if textProjectLine(content) {
			item := p.node(number)
			item.project = true
			p.textItem(item, strings.TrimSuffix(textStripParams(content), ":")+" "+textOnlyParams(content))
			attach(item, indent)
			continue
		}
		if !structured {
			item := p.node(number)
			p.textItem(item, content)
			attach(item, indent)
			continue
		}
		// An unmarked line in a structured file is a note of the item it is
		// indented under, and nothing else: prose between lists is not a task.
		if len(open) > 0 && indent > open[len(open)-1].indent {
			open[len(open)-1].item.addNotes(content)
			continue
		}
		doc.warn(WarnStructure, "line", content,
			"line "+strconv.Itoa(number)+" is neither a task nor a note under one; it is not imported", number)
		doc.lose(LostLooseText, "line", content, LossDropped,
			"text that is not a task, a heading or a note under a task is not imported", number)
	}
	return doc, p.over()
}

// textProjectLine reports a TaskPaper project: a line that ends with a colon
// once its trailing parameters are set aside, and is not a bullet.
func textProjectLine(content string) bool {
	if textBullet.MatchString(content) || textCheckbox.MatchString(content) {
		return false
	}
	if !strings.Contains(content, ":") {
		return false
	}
	bare := textStripParams(content)
	return strings.HasSuffix(bare, ":") && len(bare) > 1 && !strings.Contains(bare, "://")
}

// textMaxParams is the most "@" signs a line may hold and still be read for
// parameters. Listing the matches of a line of a million of them would cost
// many times the line; such a line is kept whole as its title.
const textMaxParams = 200

func textCrowded(content string) bool { return strings.Count(content, "@") > textMaxParams }

// textStripParams removes the recognised parameters from a line.
func textStripParams(content string) string {
	if textCrowded(content) {
		return strings.TrimSpace(content)
	}
	return strings.TrimSpace(textParam.ReplaceAllStringFunc(content, func(match string) string {
		parts := textParam.FindStringSubmatch(match)
		if textParams[strings.ToLower(parts[2])] {
			return " "
		}
		return match
	}))
}

// textOnlyParams keeps just the recognised parameters of a line.
func textOnlyParams(content string) string {
	kept := []string{}
	if textCrowded(content) {
		return ""
	}
	for _, parts := range textParam.FindAllStringSubmatch(content, -1) {
		if textParams[strings.ToLower(parts[2])] {
			kept = append(kept, strings.TrimSpace(parts[0]))
		}
	}
	return strings.Join(kept, " ")
}

// textItem reads one item line: the title and the TaskPaper parameters.
func (p *parser) textItem(item *node, content string) {
	type param struct{ name, value string }
	params := []param{}
	if textCrowded(content) {
		item.warn(WarnUnreadableValue, "@", "",
			"the line holds more than "+strconv.Itoa(textMaxParams)+" @ signs; none was read as a parameter and the whole line is the title")
	} else {
		for _, parts := range textParam.FindAllStringSubmatch(content, -1) {
			name := strings.ToLower(parts[2])
			if textParams[name] {
				params = append(params, param{name: name, value: strings.TrimSpace(parts[3])})
			}
		}
	}
	item.setTitle(textStripParams(content))
	if item.completed {
		item.closedOn = ""
	}
	var rules []rule
	moreRules := 0
	ruleText := ""
	fromCompletion := false
	done := false
	for _, entry := range params {
		field, value := "@"+entry.name, entry.value
		if item.project {
			switch {
			case entry.name == "parallel" && value != "false", entry.name == "autodone" && value != "true":
			default:
				item.lose(LostProjectField, field, value, LossDropped, "a project is imported as a heading; its dates, status and settings are not kept")
			}
			continue
		}
		switch entry.name {
		case "done":
			item.completed = true
			done = true
			if value != "" {
				if when, ok := p.readDate(item, field, value); ok {
					p.closeOn(item, field, value, when.Date)
				} else {
					item.lose(LostCompletionDate, field, value, LossChanged, "the completion date could not be read; the task is closed as of today")
				}
			}
		case "due", "defer":
			when, ok := p.readDate(item, field, value)
			if !ok {
				item.lose(LostDateUnreadable, field, value, LossDropped, "it could not be read as a date")
				continue
			}
			when = p.settle(item, field, value, when)
			if entry.name == "due" {
				item.due = when
			} else {
				item.start = when
			}
		case "planned":
			item.lose(LostPlannedDate, field, value, LossDropped, "a start date and a deadline are imported; a third, planned date is not")
		case "flagged":
			item.lose(LostFlag, field, "true", LossDropped, "a flag is not imported; use a priority or a tag after importing")
		case "estimate":
			item.lose(LostDuration, field, value, LossDropped, "duration is not imported")
		case "tags":
			eachPart(value, ",", func(tag string) { item.addTag(field, tag) })
		case "parallel":
			if value == "false" {
				item.lose(LostSequential, field, value, LossDropped, "the order in which subtasks must be done is not imported")
			}
		case "autodone":
			if value == "true" {
				item.lose(LostAutoComplete, field, value, LossDropped, "completing a task when its subtasks are done is not imported")
			}
		case "repeat-rule":
			ruleText = value
			parsed, err := parseRRule(value)
			if err != nil {
				item.lose(LostRepeatUnreadable, field, value, LossDropped, "the rule could not be read: "+err.Error())
				continue
			}
			if len(rules) < 2 {
				rules = append(rules, parsed)
			} else {
				moreRules++
			}
		case "repeat-method":
			fromCompletion = fromCompletion || value == "start-after-completion" || value == "due-after-completion"
		case "repeat-schedule-type":
			fromCompletion = fromCompletion || value == "from-completion"
		case "repeat-anchor-date":
			switch value {
			case "datePlanned":
				item.lose(LostRepeatUnsupported, field, value, LossDropped, "a repeat is counted from the deadline or the start date; one counted from a planned date is not imported")
			case "dateToStart":
				// Tasks repeats from the deadline when there is one. Where
				// that gives other dates, the repeat itself reports it.
				item.repeatsFrom = "@defer"
			}
		}
	}
	if item.completed && item.closedOn == "" && !item.closedLost && !item.project {
		field := "[x]"
		if done {
			field = "@done"
		}
		item.warn(WarnCompletionDate, field, "", "the file does not say when this was completed; it is closed as of today")
	}
	if item.project && item.completed {
		item.completed = false
	}
	if len(rules) > 0 {
		for index := range rules {
			rules[index].fromCompletion = fromCompletion
		}
		p.applyRules(item, "@repeat-rule", rules, moreRules)
	} else if ruleText == "" && fromCompletion {
		item.lose(LostRepeatWithoutRule, "@repeat-method", "from completion", LossDropped, "there is no repeat rule for it to apply to")
	}
}
