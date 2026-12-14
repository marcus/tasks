package importer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/marcus/tasks/internal/checklist"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/temporal"
)

// The `tasks-import/1` interchange document, specified in
// docs/import-format.md. It is validated strictly: an unknown member or a
// wrong type refuses the whole document, because an app that produces it can
// be fixed and a half-read file cannot be trusted. An item with no title is
// not such a fault. The stores these documents are made from allow one (a
// reminder with an empty title), so it is left out, reported and counted.

type xSource struct {
	App        string `json:"app"`
	ExportedAt string `json:"exported_at"`
}

// xItem is one item as the document spells it. The children are not here:
// they are read as items of their own, one at a time, as the document is
// walked.
type xItem struct {
	ID          string
	Kind        string
	Title       string
	Notes       string
	URL         string
	Links       []xLink
	List        string
	Priority    *int
	Flagged     bool
	Tags        []string
	Start       *xWhen
	Due         *xWhen
	Completed   bool
	CompletedAt string
	// Cancelled closes the item as dropped, on completed_at's day; Someday
	// holds it indefinitely (On Hold). Both are for converters such as Things.
	Cancelled bool
	Someday   bool
	// Unfiled puts a top-level task at the library root rather than Inbox.
	Unfiled     bool
	CreatedAt   string
	ModifiedAt  string
	Location    string
	RecurAnchor string
	Recurrence  []xRule
	Alarms      []xAlarm
	Checklist   []xCheck
}

type xLink struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

type xWhen struct {
	Date     string `json:"date"`
	Time     string `json:"time"`
	Timezone string `json:"timezone"`
}

type xRule struct {
	Frequency      string     `json:"frequency"`
	Interval       *int       `json:"interval"`
	DaysOfWeek     []xWeekday `json:"days_of_week"`
	DaysOfMonth    []int      `json:"days_of_month"`
	MonthsOfYear   []int      `json:"months_of_year"`
	WeeksOfYear    []int      `json:"weeks_of_year"`
	DaysOfYear     []int      `json:"days_of_year"`
	SetPositions   []int      `json:"set_positions"`
	FirstDayOfWeek string     `json:"first_day_of_week"`
	End            *xRuleEnd  `json:"end"`
	FromCompletion bool       `json:"from_completion"`
}

type xWeekday struct {
	Day  string `json:"day"`
	Week int    `json:"week"`
}

type xRuleEnd struct {
	Count int    `json:"count"`
	Until string `json:"until"`
}

type xAlarm struct {
	OffsetSeconds *int       `json:"offset_seconds"`
	At            string     `json:"at"`
	Location      *xLocation `json:"location"`
	Proximity     string     `json:"proximity"`
}

type xLocation struct {
	Title     string   `json:"title"`
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	Radius    *float64 `json:"radius"`
}

type xCheck struct {
	Title     string `json:"title"`
	Completed bool   `json:"completed"`
	// present names the members the entry spelled, exactly, once each.
	present map[string]bool
	// Note is the entry's own detail; Heading makes the item a heading that
	// groups the entries after it (ADR 0018).
	Note    string `json:"note"`
	Heading string `json:"heading"`
	// Cancelled marks the entry dropped (daymark GH #36); not with completed.
	Cancelled bool `json:"cancelled"`
}

var xWeekdays = map[string]string{
	"monday": "mon", "tuesday": "tue", "wednesday": "wed", "thursday": "thu",
	"friday": "fri", "saturday": "sat", "sunday": "sun",
}

// The most entries one item's list may hold. An app that exports more than
// this in one task is exporting something else; reading it anyway would cost
// memory in proportion to the list before any of it could be judged.
const (
	xMaxList      = 1000
	xMaxRuleBytes = 4096
)

// xReader walks the document one token at a time. An item's own fields are
// read into a small struct and checked when the item ends; its children are
// read as items of their own and counted as they are made. The document is
// therefore never decoded whole: a file with more items than an import
// allows is refused at the item that passes the limit.
type xReader struct {
	decoder *json.Decoder
	p       *parser
}

func invalidJSON(err error) *Refusal {
	return refuse(RefusalMalformed, "the document is not valid %s JSON: %s", InterchangeVersion,
		strings.TrimPrefix(err.Error(), "json: "))
}

// open reads the start of an object or an array. It reports false, with no
// refusal, for a null.
func (x *xReader) open(delimiter json.Delim, what string) (bool, *Refusal) {
	token, err := x.decoder.Token()
	if err != nil {
		return false, invalidJSON(err)
	}
	if token == nil {
		return false, nil
	}
	if found, isDelimiter := token.(json.Delim); !isDelimiter || found != delimiter {
		kind := "an object"
		if delimiter == '[' {
			kind = "an array"
		}
		return false, refuse(RefusalMalformed, "%s must be %s", what, kind)
	}
	return true, nil
}

// close reads the end of an object or an array.
func (x *xReader) close() *Refusal {
	if _, err := x.decoder.Token(); err != nil {
		return invalidJSON(err)
	}
	return nil
}

// key reads the next member name of an object.
func (x *xReader) key() (string, *Refusal) {
	token, err := x.decoder.Token()
	if err != nil {
		return "", invalidJSON(err)
	}
	name, _ := token.(string)
	return name, nil
}

// value reads one whole value into a typed target. Members the target does
// not have are refused, as everywhere in this document.
func (x *xReader) value(what string, target any) *Refusal {
	if err := x.decoder.Decode(target); err != nil {
		text := strings.TrimPrefix(err.Error(), "json: ")
		if _, wrongType := err.(*json.UnmarshalTypeError); wrongType {
			return refuse(RefusalMalformed, "%s has the wrong type: %s", what, text)
		}
		return invalidJSON(err)
	}
	return nil
}

// list reads an array one entry at a time, up to the most a list may hold.
func (x *xReader) list(what string, each func(index int) *Refusal) *Refusal {
	found, refusal := x.open('[', what)
	if refusal != nil || !found {
		return refusal
	}
	for index := 0; x.decoder.More(); index++ {
		if index >= xMaxList {
			return refuse(RefusalMalformed, "%s holds more than %d entries", what, xMaxList)
		}
		if refusal := each(index); refusal != nil {
			return refusal
		}
	}
	return x.close()
}

func (p *parser) parseInterchange(source []byte) (*document, *Refusal) {
	decoder := json.NewDecoder(bytes.NewReader(source))
	decoder.DisallowUnknownFields()
	x := &xReader{decoder: decoder, p: p}
	doc := p.document(
		MappingNote{Source: "list", Target: "projects", Rule: "top-level tasks naming the same list are filed under one project with that name"},
		MappingNote{Source: "kind project", Target: "projects", Rule: "a project item becomes a project; its children are filed in it"},
		MappingNote{Source: "children", Target: "subtasks", Rule: "children become subtasks"},
		MappingNote{Source: "checklist", Target: "checklist", Rule: "entries, with completed and note, and headings become the task's own checklist"},
		MappingNote{Source: "priority", Target: "priority", Rule: "the iCalendar scale: 1–4 → A, 5 → B, 6–9 → C, 0 or absent → no priority"},
		MappingNote{Source: "due", Target: "deadline", Rule: "kept as the deadline, with its time and zone when it has them"},
		MappingNote{Source: "start", Target: "start date", Rule: "kept as the date the task becomes available"},
		MappingNote{Source: "recurrence", Target: "repeat", Rule: "a fixed schedule keeps its dates and lands on the next one still ahead; from_completion counts from completion"},
		MappingNote{Source: "url and links", Target: "links", Rule: "http and https addresses become links; any other address is kept in the notes"},
	)
	if found, refusal := x.open('{', "the document"); refusal != nil {
		return nil, refusal
	} else if !found {
		return nil, refuse(RefusalMalformed, "the document must be an object")
	}
	format, app := "", ""
	seen := map[string]bool{}
	lists := map[string]*node{}
	for decoder.More() {
		name, refusal := x.key()
		if refusal != nil {
			return nil, refusal
		}
		if seen[name] {
			return nil, refuse(RefusalMalformed, "the document names %q twice", quoted(name))
		}
		seen[name] = true
		switch name {
		case "format":
			refusal = x.value("format", &format)
		case "source":
			var declared *xSource
			if refusal = x.value("source", &declared); refusal == nil && declared != nil {
				app = strings.TrimSpace(declared.App)
				if declared.ExportedAt != "" {
					if _, err := time.Parse(time.RFC3339, declared.ExportedAt); err != nil {
						refusal = refuse(RefusalMalformed, "source.exported_at must be an RFC 3339 timestamp")
					}
				}
			}
		case "items":
			var found bool
			if found, refusal = x.open('[', "items"); refusal != nil || !found {
				seen[name] = found
				break
			}
			for index := 0; decoder.More(); index++ {
				item, list, refusal := x.item("items["+strconv.Itoa(index)+"]", true, 0)
				if refusal == nil {
					refusal = p.over()
				}
				if refusal != nil {
					return nil, refusal
				}
				if item == nil {
					continue // it has nothing in it; see skipEmpty
				}
				name := cleanTitle(list)
				if name == "" {
					p.place(doc, nil, item)
					continue
				}
				key := normalTitle(name)
				project, exists := lists[key]
				if !exists {
					project = p.node(index + 1)
					project.project, project.title = true, name
					lists[key] = project
					p.place(doc, nil, project)
				}
				p.place(doc, project, item)
			}
			refusal = x.close()
		default:
			refusal = refuse(RefusalMalformed, "the document is not valid %s JSON: unknown field %q", InterchangeVersion, quoted(name))
		}
		if refusal != nil {
			return nil, refusal
		}
	}
	if refusal := x.close(); refusal != nil {
		return nil, refusal
	}
	// One token past the end, not one value: a value would be decoded whole.
	if _, err := decoder.Token(); err != io.EOF {
		return nil, refuse(RefusalMalformed, "the document is not valid %s JSON: unexpected content after the document", InterchangeVersion)
	}
	if format != InterchangeVersion {
		return nil, refuse(RefusalUnsupportedFormat,
			"the document declares format %q; this build reads %q", format, InterchangeVersion)
	}
	if !seen["items"] {
		return nil, refuse(RefusalMalformed, "the document has no items array")
	}
	if app != "" {
		doc.mapping = append([]MappingNote{{Source: "source.app", Target: "none", Rule: "exported by " + app}}, doc.mapping...)
	}
	if p.empty > 0 {
		count := strconv.Itoa(p.empty)
		message := count + " items have nothing in them and are not imported: "
		if p.empty == 1 {
			message = "1 item has nothing in it and is not imported: "
		}
		message += strings.Join(p.emptyPaths, ", ")
		if more := p.empty - len(p.emptyPaths); more > 0 {
			message += " and " + strconv.Itoa(more) + " more"
		}
		doc.warn(WarnEmptyItemSkipped, "", count, message, 0)
		doc.empty = p.empty
	}
	return doc, p.over()
}

// interchangeNesting bounds recursion on a hostile document. The library's
// own nesting limit is applied as each top-level item is placed and is far
// smaller.
const interchangeNesting = 64

// item reads one item and everything under it, and returns it with the list
// it names. Its members may come in any order, so the item is judged when
// its object ends.
func (x *xReader) item(path string, top bool, depth int) (*node, string, *Refusal) {
	fail := func(format string, args ...any) (*node, string, *Refusal) {
		return nil, "", refuse(RefusalMalformed, path+": "+format, args...)
	}
	if found, refusal := x.open('{', path); refusal != nil {
		return nil, "", refusal
	} else if !found {
		return fail("must be an object")
	}
	var raw xItem
	children := []*node{}
	projectChild := -1
	seen := map[string]bool{}
	for x.decoder.More() {
		name, refusal := x.key()
		if refusal != nil {
			return nil, "", refusal
		}
		if seen[name] {
			return fail("names %q twice", quoted(name))
		}
		seen[name] = true
		what := path + "." + name
		switch name {
		case "id":
			refusal = x.value(what, &raw.ID)
		case "kind":
			refusal = x.value(what, &raw.Kind)
		case "title":
			refusal = x.value(what, &raw.Title)
		case "notes":
			refusal = x.value(what, &raw.Notes)
		case "url":
			refusal = x.value(what, &raw.URL)
		case "list":
			refusal = x.value(what, &raw.List)
		case "priority":
			refusal = x.value(what, &raw.Priority)
		case "flagged":
			refusal = x.value(what, &raw.Flagged)
		case "start":
			refusal = x.value(what, &raw.Start)
		case "due":
			refusal = x.value(what, &raw.Due)
		case "completed":
			refusal = x.value(what, &raw.Completed)
		case "completed_at":
			refusal = x.value(what, &raw.CompletedAt)
		case "cancelled", "someday", "unfiled":
			// These are true or false, never null.
			var flag *bool
			if refusal = x.value(what, &flag); refusal == nil {
				if flag == nil {
					refusal = refuse(RefusalMalformed, "%s must be true or false", what)
				} else {
					switch name {
					case "cancelled":
						raw.Cancelled = *flag
					case "someday":
						raw.Someday = *flag
					default:
						raw.Unfiled = *flag
					}
				}
			}
		case "created_at":
			refusal = x.value(what, &raw.CreatedAt)
		case "modified_at":
			refusal = x.value(what, &raw.ModifiedAt)
		case "location":
			refusal = x.value(what, &raw.Location)
		case "tags":
			refusal = x.list(what, func(int) *Refusal {
				var tag string
				raw.Tags = append(raw.Tags, "")
				if refusal := x.value(what, &tag); refusal != nil {
					return refusal
				}
				raw.Tags[len(raw.Tags)-1] = tag
				return nil
			})
		case "links":
			refusal = x.list(what, func(int) *Refusal {
				raw.Links = append(raw.Links, xLink{})
				return x.value(what, &raw.Links[len(raw.Links)-1])
			})
		case "alarms":
			refusal = x.list(what, func(int) *Refusal {
				raw.Alarms = append(raw.Alarms, xAlarm{})
				return x.value(what, &raw.Alarms[len(raw.Alarms)-1])
			})
		case "recur_anchor":
			refusal = x.value(what, &raw.RecurAnchor)
			if refusal == nil && raw.RecurAnchor != "scheduled" {
				return fail("recur_anchor must be scheduled")
			}
		case "recurrence":
			refusal = x.list(what, func(index int) *Refusal {
				// A rule holds lists of its own, so its size is checked
				// before it is decoded.
				var text json.RawMessage
				if refusal := x.value(what, &text); refusal != nil {
					return refusal
				}
				if len(text) > xMaxRuleBytes {
					return refuse(RefusalMalformed, "%s[%d] is %d bytes; a repeat rule is far smaller", what, index, len(text))
				}
				var rule xRule
				rules := json.NewDecoder(bytes.NewReader(text))
				rules.DisallowUnknownFields()
				if err := rules.Decode(&rule); err != nil {
					return invalidJSON(err)
				}
				raw.Recurrence = append(raw.Recurrence, rule)
				return nil
			})
		case "checklist":
			found, opened := x.open('[', what)
			if refusal = opened; refusal != nil || !found {
				break
			}
			// Checklist entries are the task's own checklist (ADR 0018), not
			// items. One item may hold no more than a file may hold items,
			// wherever it stands in the file; past 500 they are reported.
			for x.decoder.More() && refusal == nil {
				raw.Checklist = append(raw.Checklist, xCheck{})
				if refusal = x.value(what, &raw.Checklist[len(raw.Checklist)-1]); refusal == nil && len(raw.Checklist) > MaxItems {
					refusal = tooManyItems()
				}
			}
			if refusal == nil {
				refusal = x.close()
			}
		case "children":
			found, opened := x.open('[', what)
			if refusal = opened; refusal != nil || !found {
				break
			}
			if depth+1 > interchangeNesting {
				return fail("items are nested more than %d levels deep", interchangeNesting)
			}
			for index := 0; x.decoder.More(); index++ {
				child, _, refusal := x.item(path+".children["+strconv.Itoa(index)+"]", false, depth+1)
				if refusal == nil {
					refusal = x.p.over()
				}
				if refusal != nil {
					return nil, "", refusal
				}
				if child == nil {
					continue // it has nothing in it; see skipEmpty
				}
				if child.project && projectChild < 0 {
					projectChild = index
				}
				children = append(children, child)
			}
			refusal = x.close()
		default:
			return nil, "", refuse(RefusalMalformed, "the document is not valid %s JSON: %s: unknown field %q", InterchangeVersion, path, quoted(name))
		}
		if refusal != nil {
			return nil, "", refusal
		}
	}
	if refusal := x.close(); refusal != nil {
		return nil, "", refusal
	}
	item, refusal := x.p.interchangeItem(raw, path, top, children, projectChild)
	return item, raw.List, refusal
}

// interchangeItem judges one item whose members have all been read, and
// turns it into a node with its checklist entries and its children under it.
func (p *parser) interchangeItem(raw xItem, path string, top bool, children []*node, projectChild int) (*node, *Refusal) {
	fail := func(format string, args ...any) (*node, *Refusal) {
		return nil, refuse(RefusalMalformed, path+": "+format, args...)
	}
	// An item with nothing in it is read and judged like any other, so a
	// document that is wrong is still refused, and is then left out. An item
	// that only lacks a title is kept and named, as in every other format.
	empty := raw.nothing() && len(children) == 0
	for _, entry := range raw.Checklist {
		empty = empty && strings.TrimSpace(entry.Title) == "" && strings.TrimSpace(entry.Heading) == ""
	}
	if raw.RecurAnchor != "" && len(raw.Recurrence) == 0 {
		return fail("recur_anchor requires recurrence")
	}
	item := p.node(0)
	if raw.RecurAnchor == "scheduled" {
		item.repeatsFrom = "start"
	}
	item.nativeID = strings.TrimSpace(raw.ID)
	if !empty {
		item.setTitle(raw.Title)
	}
	item.addNotes(raw.Notes)
	switch raw.Kind {
	case "", "task":
	case "project", "heading", "area":
		// A heading groups a project's to-dos (Things): a section inside the
		// project, carrying the same members a project does. An area is a
		// top-level section (daymark GH #4, #6); a project inside one comes
		// across as a list inside the area.
		if raw.Kind == "heading" && top {
			return fail("a heading belongs inside a project")
		}
		if raw.Kind == "area" && !top {
			return fail("an area is a top-level item")
		}
		if raw.Kind == "area" {
			switch normalTitle(raw.Title) {
			case "inbox", "projects", "next", "next actions", "waiting", "waiting for", "someday", "someday / maybe", "someday/maybe":
				return fail("an area can't be called %q: that name is one of the built-in lists", strings.TrimSpace(raw.Title))
			}
		}
		item.project = true
		item.area = raw.Kind == "area"
		item.heading = raw.Kind == "heading"
		item.explicitProject = raw.Kind == "project"
		if raw.URL != "" || len(raw.Links) > 0 || raw.List != "" || raw.Priority != nil || raw.Flagged ||
			len(raw.Tags) > 0 || raw.Start != nil || raw.Due != nil || raw.Someday || raw.Unfiled ||
			raw.Location != "" || len(raw.Recurrence) > 0 || len(raw.Alarms) > 0 || len(raw.Checklist) > 0 {
			return fail("a project, heading or area carries only id, title, notes, created_at, modified_at and children, and a project may be completed or cancelled")
		}
		// A finished project (Things' Logbook) closes like `project complete`
		// or `project drop`: the section is stamped. A heading or an area is
		// never closed on its own.
		if raw.Kind != "project" && (raw.Completed || raw.CompletedAt != "" || raw.Cancelled) {
			return fail("only a task or a project can be completed or cancelled")
		}
	default:
		return fail("kind must be \"task\", \"project\", \"heading\" or \"area\"")
	}
	if raw.List != "" && !top {
		return fail("list is only valid on a top-level item")
	}
	if raw.Unfiled && (!top || raw.List != "") {
		return fail("unfiled is for a top-level item without a list")
	}
	for _, stamp := range []struct{ name, value string }{{"created_at", raw.CreatedAt}, {"modified_at", raw.ModifiedAt}} {
		if stamp.value == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339, stamp.value); err != nil {
			return fail("%s must be an RFC 3339 timestamp", stamp.name)
		}
	}
	if raw.CreatedAt != "" {
		item.lose(LostCreatedDate, "created_at", raw.CreatedAt, LossDropped, "the creation date is not imported; the notes record the day of the import")
	}
	if raw.ModifiedAt != "" {
		item.lose(LostModifiedDate, "modified_at", raw.ModifiedAt, LossDropped, "the modification date is not imported")
	}

	if !item.project {
		if refusal := p.interchangeFields(item, raw, path); refusal != nil {
			return nil, refusal
		}
	}
	if refusal := p.interchangeClose(item, raw, path); refusal != nil {
		return nil, refusal
	}
	// The checklist is the task's own (ADR 0018), not subtasks.
	for index, entry := range raw.Checklist {
		at := path + ".checklist[" + strconv.Itoa(index) + "]"
		heading, title := strings.TrimSpace(entry.Heading), strings.TrimSpace(entry.Title)
		switch {
		case entry.Completed && entry.Cancelled:
			return fail("checklist[%d] is completed or cancelled, not both", index)
		case heading != "" && (entry.present["title"] || entry.present["completed"] || entry.present["cancelled"] || entry.present["note"]):
			return fail("checklist[%d] is a heading or an entry, not both", index)
		case heading != "":
			next := checklist.Item{Heading: singleLine(entry.Heading)}
			if _, problems := checklist.Parse(checklist.Encode([]checklist.Item{next})); len(problems.Errors) > 0 {
				item.lose(LostChecklist, "checklist", entry.Heading, LossDropped,
					"a checklist heading this long can't be kept; it is left out")
				continue
			}
			item.checklist = append(item.checklist, next)
		case title == "":
			p.skipEmpty(at)
		default:
			next := checklist.Item{Title: singleLine(entry.Title), Done: entry.Completed, Cancelled: entry.Cancelled, Note: strings.TrimSpace(entry.Note)}
			if _, problems := checklist.Parse(checklist.Encode([]checklist.Item{next})); len(problems.Errors) > 0 {
				item.lose(LostChecklist, "checklist", entry.Title, LossDropped,
					"a checklist entry this long can't be kept; it is left out")
				continue
			}
			item.checklist = append(item.checklist, next)
		}
	}
	if len(item.checklist) > checklist.MaxItems {
		item.lose(LostChecklist, "checklist", strconv.Itoa(len(item.checklist))+" entries", LossDropped,
			"a checklist keeps at most "+strconv.Itoa(checklist.MaxItems)+" entries; the rest are left out")
		item.checklist = item.checklist[:checklist.MaxItems]
	}
	for index, child := range children {
		if child.heading && raw.Kind != "project" {
			return fail("children[%d]: a heading belongs directly inside a project", index)
		}
	}
	if projectChild >= 0 && !item.project {
		return fail("children[%d]: a project cannot be nested under a task", projectChild)
	}
	// A project lives under the Projects heading or directly inside an area;
	// one inside another project would land as a plain list.
	for index, child := range children {
		if child.explicitProject && raw.Kind != "area" {
			return fail("children[%d]: a project belongs at the top level or directly inside an area", index)
		}
	}
	item.children = append(item.children, children...)
	if empty {
		p.skipEmpty(path)
		return nil, nil
	}
	return item, nil
}

// nothing reports whether an item says nothing a task could hold: no title,
// notes, address, priority, flag, tag, start or due date, place, repeat or
// alarm. What only describes the item (its id, its kind, its list, whether
// and when it was completed, when it was created or changed) does not count,
// because an exporter stamps those on a blank line as on any other. Its
// checklist and its children are judged by the caller, which has read them.
func (raw xItem) nothing() bool {
	return strings.TrimSpace(raw.Title) == "" && strings.TrimSpace(raw.Notes) == "" && raw.URL == "" && len(raw.Links) == 0 &&
		(raw.Priority == nil || *raw.Priority == 0) && !raw.Flagged && len(raw.Tags) == 0 && raw.Start == nil && raw.Due == nil &&
		strings.TrimSpace(raw.Location) == "" && len(raw.Recurrence) == 0 && len(raw.Alarms) == 0
}

// emptyPathsShown is how many skipped items the warning names before it
// counts the rest.
const emptyPathsShown = 5

// skipEmpty records an item or a checklist entry that has nothing in it and
// is not imported. The stores these documents are made from allow one: a
// blank line left in a list of reminders. Nothing is lost with it, so the
// file says so once, with a count, and not once for each.
func (p *parser) skipEmpty(path string) {
	p.empty++
	if len(p.emptyPaths) < emptyPathsShown {
		p.emptyPaths = append(p.emptyPaths, path)
	}
}

// interchangeClose reads completed, cancelled and completed_at, for a task
// or a project.
func (p *parser) interchangeClose(item *node, raw xItem, path string) *Refusal {
	fail := func(format string, args ...any) *Refusal {
		return refuse(RefusalMalformed, path+": "+format, args...)
	}
	if raw.Completed && raw.Cancelled {
		return fail("an item is completed or cancelled, not both")
	}
	item.completed = raw.Completed
	item.cancelled = raw.Cancelled
	if raw.CompletedAt != "" {
		if !raw.Completed && !raw.Cancelled {
			return fail("completed_at needs completed or cancelled to be true")
		}
		if date, ok := temporal.ParseDate(raw.CompletedAt); ok {
			p.closeOn(item, "completed_at", raw.CompletedAt, date.ISO())
		} else if instant, err := time.Parse(time.RFC3339, raw.CompletedAt); err == nil {
			p.closeOn(item, "completed_at", raw.CompletedAt, p.instantDate(instant))
		} else {
			return fail("completed_at must be an RFC 3339 timestamp or a YYYY-MM-DD date")
		}
	} else if raw.Completed || raw.Cancelled {
		item.warn(WarnCompletionDate, "completed_at", "", "the source does not say when this was closed; it is closed as of today")
	}
	return nil
}

func (p *parser) interchangeFields(item *node, raw xItem, path string) *Refusal {
	fail := func(format string, args ...any) *Refusal {
		return refuse(RefusalMalformed, path+": "+format, args...)
	}
	if raw.Priority != nil {
		switch value := *raw.Priority; {
		case value < 0 || value > 9:
			return fail("priority must be a whole number from 0 to 9")
		case value == 0:
		case value <= 4:
			item.priority = "A"
		case value == 5:
			item.priority = "B"
		default:
			item.priority = "C"
		}
	}
	if raw.Flagged {
		item.lose(LostFlag, "flagged", "true", LossDropped, "a flag is not imported; use a priority or a tag after importing")
	}
	item.addTags("tags", raw.Tags...)
	for _, date := range []struct {
		name  string
		value *xWhen
	}{{"start", raw.Start}, {"due", raw.Due}} {
		name, value := date.name, date.value
		if value == nil {
			continue
		}
		if _, ok := temporal.ParseDate(value.Date); !ok {
			return fail("%s.date must be a real YYYY-MM-DD date", name)
		}
		if value.Time != "" && !temporal.ValidLocal(value.Time) {
			return fail("%s.time must be HH:MM on a 24-hour clock", name)
		}
		if value.Timezone != "" && value.Time == "" {
			return fail("%s.timezone needs a time", name)
		}
		when := &When{Date: value.Date, Time: value.Time}
		original := strings.TrimSpace(value.Date + " " + value.Time + " " + value.Timezone)
		p.zone(item, name+".timezone", when, value.Timezone)
		when = p.settle(item, name, original, when)
		if name == "start" {
			item.start = when
		} else {
			item.due = when
		}
	}
	if raw.Someday && (raw.Completed || raw.Cancelled) {
		return fail("someday is for open items")
	}
	item.someday = raw.Someday
	item.unfiled = raw.Unfiled
	if raw.URL != "" {
		item.addLink("url", raw.URL, "")
	}
	for index, link := range raw.Links {
		if strings.TrimSpace(link.URL) == "" {
			return fail("links[%d].url is required", index)
		}
		item.addLink("links", link.URL, link.Label)
	}
	if location := strings.TrimSpace(raw.Location); location != "" {
		item.addNotes("Location: " + location)
		item.lose(LostLocation, "location", location, LossChanged, "a location is not imported as a field; it is kept as a line in the notes")
	}
	for index, alarm := range raw.Alarms {
		described, problem := alarm.describe()
		if problem != "" {
			return fail("alarms[%d]: %s", index, problem)
		}
		item.lose(LostAlarm, "alarm", described, LossDropped, "alarms are not imported; set a reminder after importing")
	}
	rules := []rule{}
	for index, entry := range raw.Recurrence {
		converted, problem := entry.rule()
		if problem != "" {
			return fail("recurrence[%d]: %s", index, problem)
		}
		rules = append(rules, converted)
	}
	kept := rules
	if _, merged := mergedYearly(rules); len(kept) > 2 && !merged {
		kept = kept[:2]
	}
	p.applyRules(item, "recurrence", kept, len(rules)-len(kept))
	return nil
}

// describe is the alarm in words, for the loss report.
func (a xAlarm) describe() (string, string) {
	set := 0
	for _, present := range []bool{a.OffsetSeconds != nil, a.At != "", a.Location != nil} {
		if present {
			set++
		}
	}
	if set != 1 {
		return "", "give exactly one of offset_seconds, at or location"
	}
	switch {
	case a.OffsetSeconds != nil:
		if a.Proximity != "" {
			return "", "proximity belongs to a location alarm"
		}
		seconds := *a.OffsetSeconds
		direction := "before"
		if seconds > 0 {
			direction = "after"
		}
		if seconds < 0 {
			seconds = -seconds
		}
		if seconds == 0 {
			return "at the due time", ""
		}
		return (time.Duration(seconds) * time.Second).String() + " " + direction, ""
	case a.At != "":
		if a.Proximity != "" {
			return "", "proximity belongs to a location alarm"
		}
		if _, err := time.Parse(time.RFC3339, a.At); err != nil {
			return "", "at must be an RFC 3339 timestamp"
		}
		return "at " + a.At, ""
	default:
		switch a.Proximity {
		case "", "enter", "leave":
		default:
			return "", "proximity must be \"enter\" or \"leave\""
		}
		place := strings.TrimSpace(a.Location.Title)
		if place == "" && a.Location.Latitude != nil && a.Location.Longitude != nil {
			place = strconv.FormatFloat(*a.Location.Latitude, 'f', -1, 64) + "," + strconv.FormatFloat(*a.Location.Longitude, 'f', -1, 64)
		}
		if place == "" {
			return "", "a location alarm needs a title or a latitude and longitude"
		}
		when := "at"
		switch a.Proximity {
		case "enter":
			when = "arriving at"
		case "leave":
			when = "leaving"
		}
		return when + " " + place, ""
	}
}

// rule converts the EventKit-shaped recurrence into the shared rule.
func (x xRule) rule() (rule, string) {
	converted := rule{interval: 1, fromCompletion: x.FromCompletion}
	switch x.Frequency {
	case "daily", "weekly", "monthly", "yearly":
		converted.frequency = x.Frequency
	default:
		return rule{}, "frequency must be daily, weekly, monthly or yearly"
	}
	if x.Interval != nil {
		if *x.Interval < 1 {
			return rule{}, "interval must be 1 or more"
		}
		converted.interval = *x.Interval
	}
	for _, entry := range x.DaysOfWeek {
		day, known := xWeekdays[entry.Day]
		if !known {
			return rule{}, "days_of_week.day must be a lowercase English weekday such as \"monday\""
		}
		if entry.Week < -53 || entry.Week > 53 {
			return rule{}, "days_of_week.week must be between -53 and 53"
		}
		converted.byDay = append(converted.byDay, ruleDay{ordinal: entry.Week, day: day})
	}
	for _, list := range []struct {
		name        string
		values      []int
		low, high   int
		destination *[]int
	}{
		{"days_of_month", x.DaysOfMonth, -31, 31, &converted.byMonthDay},
		{"months_of_year", x.MonthsOfYear, 1, 12, &converted.byMonth},
		{"set_positions", x.SetPositions, -366, 366, &converted.bySetPos},
	} {
		for _, value := range list.values {
			if value == 0 || value < list.low || value > list.high {
				return rule{}, fmt.Sprintf("%s holds %d, outside %d to %d", list.name, value, list.low, list.high)
			}
			*list.destination = append(*list.destination, value)
		}
	}
	for _, list := range []struct {
		name   string
		values []int
	}{{"weeks_of_year", x.WeeksOfYear}, {"days_of_year", x.DaysOfYear}} {
		if len(list.values) > 0 {
			texts := []string{}
			for _, value := range list.values {
				texts = append(texts, strconv.Itoa(value))
			}
			converted.other = append(converted.other, list.name+"="+strings.Join(texts, ","))
		}
	}
	if x.FirstDayOfWeek != "" {
		day, known := xWeekdays[x.FirstDayOfWeek]
		if !known {
			return rule{}, "first_day_of_week must be a lowercase English weekday"
		}
		converted.weekStart = strings.ToUpper(day[:2])
	}
	if x.End != nil {
		switch {
		case x.End.Count > 0 && x.End.Until == "":
			converted.count = x.End.Count
		case x.End.Count == 0 && x.End.Until != "":
			date, ok := temporal.ParseDate(x.End.Until)
			if !ok {
				return rule{}, "end.until must be a real YYYY-MM-DD date"
			}
			converted.until = date.ISO()
		default:
			return rule{}, "end needs exactly one of a positive count or an until date"
		}
	}
	return converted, ""
}

// singleLine folds a checklist line's breaks into spaces, as a title is one line.
func singleLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// UnmarshalJSON reads a checklist entry strictly: exact member names, each
// once, booleans true or false (never null), so a mistyped or repeated member
// is refused rather than guessed at.
func (c *xCheck) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return errors.New("must be an object")
	}
	fields = map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if _, seen := fields[key]; seen {
			return fmt.Errorf("names %q twice", key)
		}
		fields[key] = value
	}
	c.present = map[string]bool{}
	for key, value := range fields {
		c.present[key] = true
		var target any
		switch key {
		case "title":
			target = &c.Title
		case "note":
			target = &c.Note
		case "heading":
			target = &c.Heading
		case "completed", "cancelled":
			if string(value) != "true" && string(value) != "false" {
				return fmt.Errorf("%s must be true or false", key)
			}
			if key == "completed" {
				c.Completed = string(value) == "true"
			} else {
				c.Cancelled = string(value) == "true"
			}
			continue
		default:
			return fmt.Errorf("unknown field %q", key)
		}
		if err := json.Unmarshal(value, target); err != nil {
			return fmt.Errorf("%s must be text", key)
		}
	}
	return nil
}
