package importer

import (
	"strconv"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/temporal"
)

// iCalendar to-dos (RFC 5545 VTODO). Only VTODO components are tasks; events
// and journals in the same file are counted and reported, never imported.

type icsProperty struct {
	name   string
	params map[string]string
	value  string
	line   int
}

// icsBookkeeping is protocol housekeeping that says nothing about the task.
var icsBookkeeping = map[string]bool{
	"DTSTAMP": true, "SEQUENCE": true, "PRODID": true, "VERSION": true, "CALSCALE": true, "METHOD": true,
}

func (p *parser) parseICS(source []byte) (*document, *Refusal) {
	properties, refusal := icsLines(source)
	if refusal != nil {
		return nil, refusal
	}
	doc := &document{mapping: []MappingNote{
		{Source: "SUMMARY", Target: "title", Rule: "kept as the title"},
		{Source: "DESCRIPTION", Target: "notes", Rule: "kept as the notes"},
		{Source: "DUE", Target: "deadline", Rule: "a date stays a date; a time keeps its TZID zone, UTC stays UTC, and a time with neither stays floating"},
		{Source: "DTSTART", Target: "start date", Rule: "kept as the date the task becomes available, with the same zone rules"},
		{Source: "RRULE", Target: "repeat", Rule: "a rule with an exact Tasks equivalent keeps its schedule and lands on the next date still ahead"},
		{Source: "PRIORITY", Target: "priority", Rule: "1–4 → A, 5 → B, 6–9 → C, 0 or absent → no priority"},
		{Source: "STATUS and COMPLETED", Target: "state", Rule: "COMPLETED → DONE, CANCELLED → CANCELLED, anything else → open"},
		{Source: "RELATED-TO", Target: "subtasks", Rule: "a to-do naming a parent becomes its subtask"},
		{Source: "CATEGORIES", Target: "tags", Rule: "each category becomes a tag"},
		{Source: "URL", Target: "links", Rule: "an http or https address becomes a link"},
	}}

	todos := []*icsTodo{}
	skipped := map[string]int{}
	var current *icsTodo
	var rules []rule
	var ruleTexts []string
	depth := []string{}
	alarms := 0
	for _, property := range properties {
		switch property.name {
		case "BEGIN":
			component := strings.ToUpper(property.value)
			depth = append(depth, component)
			switch {
			case component == "VTODO" && current == nil:
				current = &icsTodo{item: &node{line: property.line}}
				rules, ruleTexts, alarms = nil, nil, 0
			case component == "VALARM" && current != nil:
				alarms++
			case current == nil && component != "VCALENDAR" && component != "VTIMEZONE" &&
				component != "STANDARD" && component != "DAYLIGHT" && component != "VALARM":
				skipped[component]++
			}
			continue
		case "END":
			component := strings.ToUpper(property.value)
			if len(depth) == 0 || depth[len(depth)-1] != component {
				return nil, refuseAt(property.line, RefusalMalformed, "END:%s on line %d closes nothing that is open", component, property.line)
			}
			depth = depth[:len(depth)-1]
			if component == "VTODO" && current != nil {
				item := current.item
				if item.title == "" {
					item.setTitle("")
				}
				if alarms > 0 {
					item.lose("VALARM", strconv.Itoa(alarms)+" alarm(s)", LossDropped, "Tasks does not send reminders or notifications")
				}
				if (item.completed || item.cancelled) && item.closedOn == "" {
					item.warn(WarnCompletionDate, "COMPLETED", "", "the file does not say when this was finished; it is closed as of today")
				}
				if len(rules) > 0 {
					p.applyRules(item, "RRULE", rules)
				} else if len(ruleTexts) > 0 {
					item.lose("RRULE", strings.Join(ruleTexts, " + "), LossDropped, "Tasks could not read the rule")
				}
				todos = append(todos, current)
				current = nil
			}
			continue
		}
		if current == nil || len(depth) == 0 || depth[len(depth)-1] != "VTODO" {
			continue
		}
		item := current.item
		value := icsText(property.value)
		switch property.name {
		case "UID":
			item.nativeID = strings.TrimSpace(property.value)
		case "SUMMARY":
			item.setTitle(value)
		case "DESCRIPTION":
			item.addNotes(value)
		case "DUE", "DTSTART":
			when := p.icsDate(item, property)
			if when == nil {
				continue
			}
			if property.name == "DUE" {
				item.due = when
			} else {
				item.start = when
			}
		case "RRULE":
			ruleTexts = append(ruleTexts, property.value)
			parsed, err := parseRRule(property.value)
			if err != nil {
				item.lose("RRULE", property.value, LossDropped, "Tasks could not read the rule: "+err.Error())
				continue
			}
			rules = append(rules, parsed)
		case "PRIORITY":
			number, err := strconv.Atoi(strings.TrimSpace(property.value))
			switch {
			case err != nil || number < 0 || number > 9:
				item.lose("PRIORITY", property.value, LossDropped, "iCalendar priorities run from 0 to 9")
			case number == 0:
			case number <= 4:
				item.priority = "A"
			case number == 5:
				item.priority = "B"
			default:
				item.priority = "C"
			}
		case "STATUS":
			switch status := strings.ToUpper(strings.TrimSpace(property.value)); status {
			case "COMPLETED":
				item.completed = true
			case "CANCELLED":
				item.cancelled = true
			case "NEEDS-ACTION", "":
			case "IN-PROCESS":
				item.lose("STATUS", status, LossChanged, "Tasks has no in-progress state; the task is imported as open")
			default:
				item.lose("STATUS", status, LossDropped, "it is not a to-do status Tasks knows; the task is imported as open")
			}
		case "COMPLETED":
			item.completed = true
			if instant, ok := icsInstant(property.value); ok {
				item.closedOn = p.instantDate(instant)
			} else if len(property.value) >= 8 {
				if date, ok := temporal.ParseDate(property.value[0:4] + "-" + property.value[4:6] + "-" + property.value[6:8]); ok {
					item.closedOn = date.ISO()
				}
			}
		case "RELATED-TO":
			relation := strings.ToUpper(property.params["RELTYPE"])
			if relation == "" || relation == "PARENT" {
				current.parent = strings.TrimSpace(property.value)
			} else {
				item.lose("RELATED-TO", relation+" "+property.value, LossDropped, "Tasks nests a task under one parent and keeps no other relation")
			}
		case "CATEGORIES":
			item.addTags("CATEGORIES", icsList(property.value)...)
		case "URL":
			item.addLink("URL", strings.TrimSpace(property.value), "")
		case "LOCATION":
			if strings.TrimSpace(value) != "" {
				item.addNotes("Location: " + cleanTitle(value))
				item.lose("LOCATION", cleanTitle(value), LossChanged, "Tasks has no location field; it is kept as a line in the notes")
			}
		case "CREATED":
			item.lose("CREATED", property.value, LossDropped, "Tasks records the day a task was imported, not when it was first created")
		case "LAST-MODIFIED":
			item.lose("LAST-MODIFIED", property.value, LossDropped, "Tasks stamps a task when it changes here, not when it changed elsewhere")
		default:
			if icsBookkeeping[property.name] || strings.HasPrefix(property.name, "X-") {
				continue
			}
			item.lose(property.name, property.value, LossDropped, "Tasks has no field for this iCalendar property")
		}
	}
	if len(depth) > 0 {
		return nil, refuse(RefusalMalformed, "the file ends inside %s; it looks cut off", depth[len(depth)-1])
	}
	for component, count := range skipped {
		doc.warn(WarnSkippedComponents, component, strconv.Itoa(count),
			strconv.Itoa(count)+" "+component+" component(s) are not to-dos and are not imported", 0)
	}
	sortWarnings(doc.warnings)

	byID := map[string]*icsTodo{}
	for _, entry := range todos {
		if entry.item.nativeID != "" {
			if _, seen := byID[entry.item.nativeID]; !seen {
				byID[entry.item.nativeID] = entry
			}
		}
	}
	for _, entry := range todos {
		parent, found := byID[entry.parent]
		switch {
		case entry.parent == "":
			doc.roots = append(doc.roots, entry.item)
		case !found || parent == entry:
			entry.item.warn(WarnStructure, "RELATED-TO", entry.parent,
				"the parent to-do is not in this file; the task is imported at the top level")
			doc.roots = append(doc.roots, entry.item)
		case icsLoops(byID, parent, entry):
			entry.item.warn(WarnStructure, "RELATED-TO", entry.parent,
				"the parent chain loops back to this to-do; the task is imported at the top level")
			entry.parent = ""
			doc.roots = append(doc.roots, entry.item)
		default:
			parent.item.children = append(parent.item.children, entry.item)
		}
	}
	return doc, nil
}

// icsTodo is one VTODO and the UID of the parent it names.
type icsTodo struct {
	item   *node
	parent string
}

// icsLoops reports whether following parents from start reaches target.
func icsLoops(byID map[string]*icsTodo, start, target *icsTodo) bool {
	current := start
	for hops := 0; hops <= len(byID); hops++ {
		if current == target {
			return true
		}
		next, found := byID[current.parent]
		if !found {
			return false
		}
		current = next
	}
	return true
}

// icsLines unfolds the file and splits each content line into its name,
// parameters and value.
func icsLines(source []byte) ([]icsProperty, *Refusal) {
	text := strings.ReplaceAll(strings.ReplaceAll(string(source), "\r\n", "\n"), "\r", "\n")
	properties := []icsProperty{}
	unfolded := []string{}
	lines := []int{}
	for index, line := range strings.Split(text, "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(unfolded) > 0 {
			unfolded[len(unfolded)-1] += line[1:]
			continue
		}
		unfolded = append(unfolded, line)
		lines = append(lines, index+1)
	}
	for index, line := range unfolded {
		if strings.TrimSpace(line) == "" {
			continue
		}
		head, value, found := icsSplit(line)
		if !found {
			return nil, refuseAt(lines[index], RefusalMalformed, "line %d is not an iCalendar property (it has no colon)", lines[index])
		}
		parts := strings.Split(head, ";")
		property := icsProperty{name: strings.ToUpper(strings.TrimSpace(parts[0])), params: map[string]string{}, value: value, line: lines[index]}
		for _, parameter := range parts[1:] {
			name, text, _ := strings.Cut(parameter, "=")
			property.params[strings.ToUpper(strings.TrimSpace(name))] = strings.Trim(text, `"`)
		}
		properties = append(properties, property)
	}
	if len(properties) == 0 {
		return nil, refuse(RefusalMalformed, "the file is empty")
	}
	return properties, nil
}

// icsSplit finds the colon that ends the name and parameters. A colon inside
// a quoted parameter value is part of that value.
func icsSplit(line string) (string, string, bool) {
	quoted := false
	for index, char := range line {
		switch {
		case char == '"':
			quoted = !quoted
		case char == ':' && !quoted:
			return line[:index], line[index+1:], true
		}
	}
	return "", "", false
}

// icsText undoes TEXT escaping.
func icsText(value string) string {
	var out strings.Builder
	for index := 0; index < len(value); index++ {
		if value[index] == '\\' && index+1 < len(value) {
			index++
			switch value[index] {
			case 'n', 'N':
				out.WriteByte('\n')
			default:
				out.WriteByte(value[index])
			}
			continue
		}
		out.WriteByte(value[index])
	}
	return out.String()
}

// icsList splits a comma-separated TEXT list, honouring escaped commas.
func icsList(value string) []string {
	items := []string{}
	var current strings.Builder
	for index := 0; index < len(value); index++ {
		switch {
		case value[index] == '\\' && index+1 < len(value):
			current.WriteByte(value[index])
			index++
			current.WriteByte(value[index])
		case value[index] == ',':
			items = append(items, icsText(current.String()))
			current.Reset()
		default:
			current.WriteByte(value[index])
		}
	}
	return append(items, icsText(current.String()))
}

// icsInstant reads a UTC date-time ("20261201T172205Z").
func icsInstant(value string) (time.Time, bool) {
	instant, err := time.Parse("20060102T150405Z", strings.TrimSpace(value))
	return instant, err == nil
}

// icsDate reads DUE or DTSTART. The three iCalendar shapes map one to one
// onto Tasks: a DATE is a day, a local DATE-TIME is a floating time, and a
// DATE-TIME with a TZID or a Z is a time fixed to that zone.
func (p *parser) icsDate(item *node, property icsProperty) *When {
	value := strings.TrimSpace(property.value)
	fail := func() *When {
		item.lose(property.name, value, LossDropped, "it is not an iCalendar date Tasks can read")
		return nil
	}
	if len(value) < 8 {
		return fail()
	}
	date, ok := temporal.ParseDate(value[0:4] + "-" + value[4:6] + "-" + value[6:8])
	if !ok {
		return fail()
	}
	when := &When{Date: date.ISO()}
	if len(value) == 8 {
		return when
	}
	if len(value) < 15 || value[8] != 'T' {
		return fail()
	}
	when.Time = value[9:11] + ":" + value[11:13]
	if !temporal.ValidLocal(when.Time) {
		return fail()
	}
	switch {
	case strings.HasSuffix(value, "Z"):
		when.Timezone = "UTC"
	case property.params["TZID"] != "":
		p.zone(item, property.name+" TZID", when, property.params["TZID"])
	}
	return p.settle(item, property.name, value, when)
}

func sortWarnings(warnings []Warning) {
	for index := 1; index < len(warnings); index++ {
		for position := index; position > 0 && warnings[position].Field < warnings[position-1].Field; position-- {
			warnings[position], warnings[position-1] = warnings[position-1], warnings[position]
		}
	}
}
