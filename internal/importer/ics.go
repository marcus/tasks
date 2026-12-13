package importer

import (
	"regexp"
	"sort"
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

// icsKindsNamed is how many kinds of component that are not to-dos a proposal
// names one by one. A file may invent any number of kinds, so the rest are
// counted together.
const icsKindsNamed = 20

var icsDateTime = regexp.MustCompile(`\A(\d{4})(\d{2})(\d{2})(?:T(\d{2})(\d{2})(\d{2})(Z?))?\z`)

// icsSingle is the properties a to-do may hold only once.
var icsSingle = map[string]bool{
	"UID": true, "SUMMARY": true, "DUE": true, "DTSTART": true, "PRIORITY": true, "STATUS": true, "COMPLETED": true,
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
	skippedOthers := 0
	var current *icsTodo
	// The properties a to-do holds once, and which of them it already has.
	var held map[string]bool
	var rules []rule
	depth := []string{}
	alarms := 0
	for _, property := range properties {
		switch property.name {
		case "BEGIN":
			component := strings.ToUpper(property.value)
			depth = append(depth, component)
			switch {
			case component == "VTODO" && current != nil:
				// RFC 5545 does not nest components of the same kind. Reading
				// on would let the inner to-do overwrite the outer one's
				// fields without a word, so the file is refused instead.
				return nil, refuseAt(property.line, RefusalMalformed,
					"line %d opens a VTODO inside another VTODO; iCalendar does not nest to-dos", property.line)
			case component == "VTODO":
				if len(todos) >= MaxItems {
					return nil, tooManyItems()
				}
				current = &icsTodo{item: &node{line: property.line}}
				rules, alarms, held = nil, 0, map[string]bool{}
			case component == "VALARM" && current != nil:
				alarms++
			case current == nil && component != "VCALENDAR" && component != "VTIMEZONE" &&
				component != "STANDARD" && component != "DAYLIGHT" && component != "VALARM":
				// Only so many kinds are named: a file can invent a new
				// one on every line.
				if _, named := skipped[component]; named || len(skipped) < icsKindsNamed {
					skipped[component]++
				} else {
					skippedOthers++
				}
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
				// A rule that could not be read was reported where it was
				// read; only the readable ones are left to map.
				p.applyRules(item, "RRULE", rules)
				todos = append(todos, current)
				current = nil
			}
			continue
		}
		if current == nil || len(depth) == 0 || depth[len(depth)-1] != "VTODO" {
			continue
		}
		item := current.item
		if icsSingle[property.name] {
			// RFC 5545 allows these once. The first is kept; reading on
			// would let a later one replace it without a word.
			if held[property.name] {
				item.lose(property.name, property.value, LossDropped,
					"the to-do already has a "+property.name+"; this one is not used")
				continue
			}
			held[property.name] = true
		}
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
	kinds := make([]string, 0, len(skipped))
	for component := range skipped {
		kinds = append(kinds, component)
	}
	sort.Strings(kinds)
	for _, component := range kinds {
		count := strconv.Itoa(skipped[component])
		doc.warn(WarnSkippedComponents, component, count,
			count+" "+component+" component(s) are not to-dos and are not imported", 0)
	}
	if skippedOthers > 0 {
		count := strconv.Itoa(skippedOthers)
		doc.warn(WarnSkippedComponents, "", count,
			count+" more component(s) of other kinds are not to-dos and are not imported", 0)
	}

	byID := map[string]*icsTodo{}
	for _, entry := range todos {
		if entry.item.nativeID != "" {
			if _, seen := byID[entry.item.nativeID]; !seen {
				byID[entry.item.nativeID] = entry
			}
		}
	}
	breaks := icsLoopBreaks(todos, byID)
	for _, entry := range todos {
		parent, found := byID[entry.parent]
		switch {
		case entry.parent == "":
			doc.roots = append(doc.roots, entry.item)
		case parent == entry:
			entry.item.warn(WarnStructure, "RELATED-TO", entry.parent,
				"the to-do names itself as its parent; the task is imported at the top level")
			doc.roots = append(doc.roots, entry.item)
		case !found:
			entry.item.warn(WarnStructure, "RELATED-TO", entry.parent,
				"the parent to-do is not in this file; the task is imported at the top level")
			doc.roots = append(doc.roots, entry.item)
		case breaks[entry]:
			entry.item.warn(WarnStructure, "RELATED-TO", entry.parent,
				"the parent chain loops back to this to-do; the task is imported at the top level")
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

// icsLoopBreaks finds every parent chain that loops and names the to-do it is
// broken at: the member of the loop that comes first in the file, which then
// sits at the top level while the rest of the loop nests under it. Each to-do
// is visited once, so a file of long chains costs no more than a flat one.
func icsLoopBreaks(todos []*icsTodo, byID map[string]*icsTodo) map[*icsTodo]bool {
	const (
		unseen = iota
		walking
		settled
	)
	state := make(map[*icsTodo]int, len(todos))
	order := make(map[*icsTodo]int, len(todos))
	for index, entry := range todos {
		order[entry] = index
	}
	breaks := map[*icsTodo]bool{}
	for _, start := range todos {
		path := []*icsTodo{}
		current := start
		for state[current] == unseen {
			state[current] = walking
			path = append(path, current)
			next, found := byID[current.parent]
			if !found || next == current {
				// The chain ends at the top level, at a parent that is not
				// in the file, or at a to-do naming itself: no loop.
				current = nil
				break
			}
			current = next
		}
		if current != nil && state[current] == walking {
			// The walk came back to a to-do on its own path: from there to
			// the end of the path is one loop.
			first := current
			for index := len(path) - 1; index >= 0 && path[index] != current; index-- {
				if order[path[index]] < order[first] {
					first = path[index]
				}
			}
			breaks[first] = true
		}
		for _, entry := range path {
			state[entry] = settled
		}
	}
	return breaks
}

// icsLines unfolds the file and splits each content line into its name,
// parameters and value.
func icsLines(source []byte) ([]icsProperty, *Refusal) {
	text := strings.ReplaceAll(strings.ReplaceAll(string(source), "\r\n", "\n"), "\r", "\n")
	properties := []icsProperty{}
	unfolded := []string{}
	lines := []int{}
	// A content line may be folded over any number of physical lines. The
	// pieces are gathered and joined once: appending to a string per
	// continuation copies the whole value each time, which is quadratic in
	// the length of one folded property.
	var pieces []string
	flush := func() {
		if len(pieces) > 0 {
			unfolded = append(unfolded, strings.Join(pieces, ""))
			pieces = pieces[:0]
		}
	}
	for index, line := range strings.Split(text, "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(pieces) > 0 {
			pieces = append(pieces, line[1:])
			continue
		}
		flush()
		pieces = append(pieces, line)
		lines = append(lines, index+1)
	}
	flush()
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
	// Exactly YYYYMMDD, or YYYYMMDDTHHMMSS with an optional Z. Anything else
	// is not a date: reading the part that fits would import a damaged value
	// as if it were whole.
	match := icsDateTime.FindStringSubmatch(value)
	if match == nil {
		return fail()
	}
	date, ok := temporal.ParseDate(match[1] + "-" + match[2] + "-" + match[3])
	if !ok {
		return fail()
	}
	when := &When{Date: date.ISO()}
	if match[4] == "" {
		return when
	}
	when.Time = match[4] + ":" + match[5]
	if !temporal.ValidLocal(when.Time) || match[6] > "60" {
		return fail()
	}
	if match[6] != "00" {
		dropSeconds(item, property.name, value)
	}
	switch {
	case match[7] == "Z":
		when.Timezone = "UTC"
	case property.params["TZID"] != "":
		p.zone(item, property.name+" TZID", when, property.params["TZID"])
	}
	return p.settle(item, property.name, value, when)
}
