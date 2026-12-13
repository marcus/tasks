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

func (p *parser) parseICS(text string) (*document, *Refusal) {
	doc := p.document(
		MappingNote{Source: "SUMMARY", Target: "title", Rule: "kept as the title"},
		MappingNote{Source: "DESCRIPTION", Target: "notes", Rule: "kept as the notes"},
		MappingNote{Source: "DUE", Target: "deadline", Rule: "a date stays a date; a time keeps its TZID zone, UTC stays UTC, and a time with neither stays floating"},
		MappingNote{Source: "DTSTART", Target: "start date", Rule: "kept as the date the task becomes available, with the same zone rules"},
		MappingNote{Source: "RRULE", Target: "repeat", Rule: "a rule with an exact equivalent keeps its schedule and lands on the next date still ahead"},
		MappingNote{Source: "PRIORITY", Target: "priority", Rule: "1–4 → A, 5 → B, 6–9 → C, 0 or absent → no priority"},
		MappingNote{Source: "STATUS and COMPLETED", Target: "state", Rule: "COMPLETED → DONE, CANCELLED → CANCELLED, anything else → open"},
		MappingNote{Source: "RELATED-TO", Target: "subtasks", Rule: "a to-do naming a parent becomes its subtask"},
		MappingNote{Source: "CATEGORIES", Target: "tags", Rule: "each category becomes a tag"},
		MappingNote{Source: "URL", Target: "links", Rule: "an http or https address becomes a link"},
	)
	reader := icsReader{lines: lineScanner{text: text}}

	todos := []*icsTodo{}
	skipped := map[string]int{}
	skippedOthers := 0
	var current *icsTodo
	// The properties a to-do holds once, and which of them it already has.
	var held map[string]bool
	var rules []rule
	moreRules := 0
	depth := []string{}
	alarms := 0
	read := 0
	for {
		property, more, refusal := reader.next()
		if refusal == nil {
			refusal = p.over()
		}
		if refusal != nil {
			return nil, refusal
		}
		if !more {
			break
		}
		read++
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
				current = &icsTodo{item: p.node(property.line)}
				rules, moreRules, alarms, held = nil, 0, 0, map[string]bool{}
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
				return nil, refuseAt(property.line, RefusalMalformed, "END:%s on line %d closes nothing that is open", quoted(component), property.line)
			}
			depth = depth[:len(depth)-1]
			if component == "VTODO" && current != nil {
				item := current.item
				if item.title == "" {
					item.setTitle("")
				}
				if alarms > 0 {
					item.lose(LostAlarm, "VALARM", strconv.Itoa(alarms)+" alarm(s)", LossDropped, "alarms are not imported; set a reminder after importing")
				}
				if (item.completed || item.cancelled) && item.closedOn == "" && !item.closedLost {
					item.warn(WarnCompletionDate, "COMPLETED", "", "the file does not say when this was finished; it is closed as of today")
				}
				if item.start != nil && item.due != nil {
					// iCalendar counts a repeat from DTSTART.
					item.repeatsFrom = "DTSTART"
				}
				// A rule that could not be read was reported where it was
				// read; only the readable ones are left to map.
				p.applyRules(item, "RRULE", rules, moreRules)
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
				item.lose(LostRepeatedProperty, property.name, property.value, LossDropped,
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
				item.lose(LostRepeatUnreadable, "RRULE", property.value, LossDropped, "the rule could not be read: "+err.Error())
				continue
			}
			// A task takes one repeat. Two are enough to say there are
			// several; the rest are only counted.
			if len(rules) < 2 {
				rules = append(rules, parsed)
			} else {
				moreRules++
			}
		case "PRIORITY":
			number, err := strconv.Atoi(strings.TrimSpace(property.value))
			switch {
			case err != nil || number < 0 || number > 9:
				item.lose(LostPriority, "PRIORITY", property.value, LossDropped, "iCalendar priorities run from 0 to 9")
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
				item.lose(LostStatus, "STATUS", status, LossChanged, "an in-progress status is not kept; the task is imported as open")
			default:
				item.lose(LostStatusUnknown, "STATUS", status, LossDropped, "it is not a known to-do status; the task is imported as open")
			}
		case "COMPLETED":
			item.completed = true
			if instant, ok := icsInstant(property.value); ok {
				p.closeOn(item, "COMPLETED", property.value, p.instantDate(instant))
			} else if len(property.value) >= 8 {
				if date, ok := temporal.ParseDate(property.value[0:4] + "-" + property.value[4:6] + "-" + property.value[6:8]); ok {
					p.closeOn(item, "COMPLETED", property.value, date.ISO())
				}
			}
		case "RELATED-TO":
			relation := strings.ToUpper(property.params["RELTYPE"])
			if relation == "" || relation == "PARENT" {
				current.parent = strings.TrimSpace(property.value)
			} else {
				item.lose(LostRelation, "RELATED-TO", relation+" "+property.value, LossDropped, "only a parent relation is imported; other relations are not kept")
			}
		case "CATEGORIES":
			icsList(property.value, func(category string) { item.addTag("CATEGORIES", category) })
		case "URL":
			item.addLink("URL", strings.TrimSpace(property.value), "")
		case "LOCATION":
			if strings.TrimSpace(value) != "" {
				item.addNotes("Location: " + cleanTitle(value))
				item.lose(LostLocation, "LOCATION", cleanTitle(value), LossChanged, "a location is not imported as a field; it is kept as a line in the notes")
			}
		case "CREATED":
			item.lose(LostCreatedDate, "CREATED", property.value, LossDropped, "the creation date is not imported; the notes record the day of the import")
		case "LAST-MODIFIED":
			item.lose(LostModifiedDate, "LAST-MODIFIED", property.value, LossDropped, "the modification date is not imported")
		default:
			if icsBookkeeping[property.name] || strings.HasPrefix(property.name, "X-") {
				continue
			}
			item.lose(LostUnsupportedProperty, property.name, property.value, LossDropped, "this iCalendar property is not imported")
		}
	}
	if read == 0 {
		return nil, refuse(RefusalMalformed, "the file is empty")
	}
	if len(depth) > 0 {
		return nil, refuse(RefusalMalformed, "the file ends inside %s; it looks cut off", quoted(depth[len(depth)-1]))
	}
	kinds := make([]string, 0, len(skipped))
	for component := range skipped {
		kinds = append(kinds, component)
	}
	sort.Strings(kinds)
	for _, component := range kinds {
		count := strconv.Itoa(skipped[component])
		doc.warn(WarnSkippedComponents, component, count,
			count+" "+quoted(component)+" component(s) are not to-dos and are not imported", 0)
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
	// A parent may come after its children in the file, so nesting is only
	// known now that every to-do is linked.
	for _, root := range doc.roots {
		p.deepen(root, 0)
	}
	return doc, p.over()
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

// icsReader unfolds the file and hands over one property at a time: its
// name, parameters and value. Nothing is kept between properties, so a file
// is never held as a list of lines and again as a list of properties.
type icsReader struct {
	lines lineScanner
	// held is a physical line read while looking for the end of the property
	// before it.
	held     string
	heldLine int
	holding  bool
}

func (r *icsReader) line() (string, int, bool) {
	if r.holding {
		r.holding = false
		return r.held, r.heldLine, true
	}
	return r.lines.next()
}

// next returns the next property, and false at the end of the file.
func (r *icsReader) next() (icsProperty, bool, *Refusal) {
	for {
		line, number, more := r.line()
		if !more {
			return icsProperty{}, false, nil
		}
		// A content line may be folded over any number of physical lines.
		// The common case has none and is used as it stands; a folded one is
		// gathered in a builder, which grows by doubling. Appending to a
		// string per continuation would copy the whole value each time.
		var folded *strings.Builder
		for {
			next, nextNumber, found := r.lines.next()
			if !found {
				break
			}
			if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
				r.held, r.heldLine, r.holding = next, nextNumber, true
				break
			}
			if folded == nil {
				folded = &strings.Builder{}
				folded.WriteString(line)
			}
			folded.WriteString(next[1:])
		}
		if folded != nil {
			line = folded.String()
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		head, value, found := icsSplit(line)
		if !found {
			return icsProperty{}, false, refuseAt(number, RefusalMalformed, "line %d is not an iCalendar property (it has no colon)", number)
		}
		name, parameters, _ := strings.Cut(head, ";")
		property := icsProperty{name: strings.ToUpper(strings.TrimSpace(name)), value: value, line: number}
		for parameters != "" {
			var parameter string
			parameter, parameters, _ = strings.Cut(parameters, ";")
			key, text, _ := strings.Cut(parameter, "=")
			if property.params == nil {
				property.params = map[string]string{}
			}
			property.params[strings.ToUpper(strings.TrimSpace(key))] = strings.Trim(text, `"`)
		}
		return property, true, nil
	}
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
	if !strings.Contains(value, `\`) {
		return value
	}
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

// icsList calls each for every entry of a comma-separated TEXT list,
// honouring escaped commas, without first building the list.
func icsList(value string, each func(string)) {
	if !strings.Contains(value, `\`) {
		eachPart(value, ",", each)
		return
	}
	var current strings.Builder
	for index := 0; index < len(value); index++ {
		switch {
		case value[index] == '\\' && index+1 < len(value):
			current.WriteByte(value[index])
			index++
			current.WriteByte(value[index])
		case value[index] == ',':
			each(icsText(current.String()))
			current.Reset()
		default:
			current.WriteByte(value[index])
		}
	}
	each(icsText(current.String()))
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
		item.lose(LostDateUnreadable, property.name, value, LossDropped, "it could not be read as an iCalendar date")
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
