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
func textStructured(source []byte) bool {
	for _, line := range strings.Split(string(source), "\n") {
		content := strings.TrimSpace(line)
		if textCheckbox.MatchString(content) || textBullet.MatchString(content) {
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

func (p *parser) parseText(source []byte) (*document, *Refusal) {
	doc := &document{mapping: []MappingNote{
		{Source: "- [ ] and - [x]", Target: "tasks", Rule: "a checkbox line is a task; [x] is DONE"},
		{Source: "indentation", Target: "subtasks", Rule: "a line indented under a task becomes its subtask"},
		{Source: "# headings and lines ending with a colon", Target: "projects", Rule: "each becomes a project; the tasks beneath are filed in it"},
		{Source: "other indented lines", Target: "notes", Rule: "text indented under a task that is not itself a task is kept as its notes"},
		{Source: "@due, @defer, @done, @tags", Target: "deadline, start date, state, tags", Rule: "the TaskPaper parameters OmniFocus exports are read; any other @word stays in the title"},
		{Source: "@repeat-rule", Target: "repeat", Rule: "an iCalendar rule with an exact Tasks equivalent is kept"},
	}}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(source), "\r\n", "\n"), "\r", "\n"), "\n")
	structured := textStructured(source)
	for _, line := range lines {
		content := strings.TrimSpace(line)
		if textHeading.MatchString(content) || textProjectLine(content) {
			structured = true
		}
	}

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
					"a project cannot sit under a task in Tasks; it is imported as a task with subtasks")
			}
			parent.children = append(parent.children, item)
		case len(headings) > 0:
			parent := headings[len(headings)-1]
			parent.children = append(parent.children, item)
		default:
			doc.roots = append(doc.roots, item)
		}
		open = append(open, textOpen{indent: indent, item: item})
	}

	for index, line := range lines {
		number := index + 1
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
			heading := &node{project: true, line: number}
			heading.setTitle(match[2])
			if len(headings) > 0 {
				parent := headings[len(headings)-1]
				parent.children = append(parent.children, heading)
			} else {
				doc.roots = append(doc.roots, heading)
			}
			headings, levels = append(headings, heading), append(levels, level)
			open = open[:0]
			continue
		}
		if match := textCheckbox.FindStringSubmatch(content); match != nil {
			item := &node{line: number, completed: match[1] != " "}
			p.textItem(item, match[2])
			attach(item, indent)
			continue
		}
		if match := textBullet.FindStringSubmatch(content); match != nil {
			item := &node{line: number}
			p.textItem(item, match[1])
			attach(item, indent)
			continue
		}
		if textProjectLine(content) {
			item := &node{project: true, line: number}
			p.textItem(item, strings.TrimSuffix(textStripParams(content), ":")+" "+textOnlyParams(content))
			attach(item, indent)
			continue
		}
		if !structured {
			item := &node{line: number}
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
		doc.losses = append(doc.losses, Loss{Field: "line " + strconv.Itoa(number), Value: content, Kind: LossDropped,
			Reason: "text that is not a task, a heading or a note under a task is not imported"})
	}
	return doc, nil
}

// textProjectLine reports a TaskPaper project: a line that ends with a colon
// once its trailing parameters are set aside, and is not a bullet.
func textProjectLine(content string) bool {
	if textBullet.MatchString(content) || textCheckbox.MatchString(content) {
		return false
	}
	bare := textStripParams(content)
	return strings.HasSuffix(bare, ":") && len(bare) > 1 && !strings.Contains(bare, "://")
}

// textStripParams removes the recognised parameters from a line.
func textStripParams(content string) string {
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
	for _, parts := range textParam.FindAllStringSubmatch(content, -1) {
		name := strings.ToLower(parts[2])
		if textParams[name] {
			params = append(params, param{name: name, value: strings.TrimSpace(parts[3])})
		}
	}
	item.setTitle(textStripParams(content))
	if item.completed {
		item.closedOn = ""
	}
	var rules []rule
	ruleText := ""
	fromCompletion := false
	done := false
	for _, entry := range params {
		field, value := "@"+entry.name, entry.value
		if item.project {
			switch {
			case entry.name == "parallel" && value != "false", entry.name == "autodone" && value != "true":
			default:
				item.lose(field, value, LossDropped, "a project in Tasks is a heading; it carries no dates, status or settings")
			}
			continue
		}
		switch entry.name {
		case "done":
			item.completed = true
			done = true
			if value != "" {
				if when, ok := p.readDate(item, field, value); ok {
					item.closedOn = when.Date
				} else {
					item.lose(field, value, LossChanged, "Tasks could not read the completion date; the task is closed as of today")
				}
			}
		case "due", "defer":
			when, ok := p.readDate(item, field, value)
			if !ok {
				item.lose(field, value, LossDropped, "Tasks could not read it as a date")
				continue
			}
			when = p.settle(item, field, value, when)
			if entry.name == "due" {
				item.due = when
			} else {
				item.start = when
			}
		case "planned":
			item.lose(field, value, LossDropped, "Tasks has a start date and a deadline, not a third planned date")
		case "flagged":
			item.lose(field, "true", LossDropped, "Tasks has no flag; use a priority or a tag after importing")
		case "estimate":
			item.lose(field, value, LossDropped, "Tasks has no duration field")
		case "tags":
			item.addTags(field, strings.Split(value, ",")...)
		case "parallel":
			if value == "false" {
				item.lose(field, value, LossDropped, "Tasks does not order subtasks one after another")
			}
		case "autodone":
			if value == "true" {
				item.lose(field, value, LossDropped, "Tasks does not complete a task when its subtasks are done")
			}
		case "repeat-rule":
			ruleText = value
			parsed, err := parseRRule(value)
			if err != nil {
				item.lose(field, value, LossDropped, "Tasks could not read the rule: "+err.Error())
				continue
			}
			rules = append(rules, parsed)
		case "repeat-method":
			fromCompletion = fromCompletion || value == "start-after-completion" || value == "due-after-completion"
		case "repeat-schedule-type":
			fromCompletion = fromCompletion || value == "from-completion"
		case "repeat-anchor-date":
			if value == "datePlanned" {
				item.lose(field, value, LossDropped, "Tasks repeats from the deadline or the start date, not a planned date")
			}
		}
	}
	if item.completed && item.closedOn == "" && !item.project {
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
		p.applyRules(item, "@repeat-rule", rules)
	} else if ruleText == "" && fromCompletion {
		item.lose("@repeat-method", "from completion", LossDropped, "there is no repeat rule for it to apply to")
	}
}
