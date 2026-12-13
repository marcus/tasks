package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/temporal"
)

// The `tasks-import/1` interchange document, specified in
// docs/import-format.md. It is validated strictly: an unknown member, a wrong
// type or a missing title refuses the whole document, because an app that
// produces it can be fixed and a half-read file cannot be trusted.

type xDocument struct {
	Format string          `json:"format"`
	Source json.RawMessage `json:"source"`
	Items  []xItem         `json:"items"`
}

type xSource struct {
	App        string `json:"app"`
	ExportedAt string `json:"exported_at"`
}

type xItem struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Notes       string   `json:"notes"`
	URL         string   `json:"url"`
	Links       []xLink  `json:"links"`
	List        string   `json:"list"`
	Priority    *int     `json:"priority"`
	Flagged     bool     `json:"flagged"`
	Tags        []string `json:"tags"`
	Start       *xWhen   `json:"start"`
	Due         *xWhen   `json:"due"`
	Completed   bool     `json:"completed"`
	CompletedAt string   `json:"completed_at"`
	CreatedAt   string   `json:"created_at"`
	ModifiedAt  string   `json:"modified_at"`
	Location    string   `json:"location"`
	Recurrence  []xRule  `json:"recurrence"`
	Alarms      []xAlarm `json:"alarms"`
	Checklist   []xCheck `json:"checklist"`
	Children    []xItem  `json:"children"`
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
}

var xWeekdays = map[string]string{
	"monday": "mon", "tuesday": "tue", "wednesday": "wed", "thursday": "thu",
	"friday": "fri", "saturday": "sat", "sunday": "sun",
}

// strictDecode reads one JSON value, refusing unknown members and anything
// after the value.
func strictDecode(raw []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("unexpected content after the document")
	}
	return nil
}

func (p *parser) parseInterchange(source []byte) (*document, *Refusal) {
	var input xDocument
	if err := strictDecode(source, &input); err != nil {
		return nil, refuse(RefusalMalformed, "the document is not valid %s JSON: %s", InterchangeVersion,
			strings.TrimPrefix(err.Error(), "json: "))
	}
	if input.Format != InterchangeVersion {
		return nil, refuse(RefusalUnsupportedFormat,
			"the document declares format %q; this build reads %q", input.Format, InterchangeVersion)
	}
	app := ""
	if input.Source != nil {
		var declared xSource
		if err := strictDecode(input.Source, &declared); err != nil {
			return nil, refuse(RefusalMalformed, "source: %s", strings.TrimPrefix(err.Error(), "json: "))
		}
		app = strings.TrimSpace(declared.App)
		if declared.ExportedAt != "" {
			if _, err := time.Parse(time.RFC3339, declared.ExportedAt); err != nil {
				return nil, refuse(RefusalMalformed, "source.exported_at must be an RFC 3339 timestamp")
			}
		}
	}
	if input.Items == nil {
		return nil, refuse(RefusalMalformed, "the document has no items array")
	}
	doc := &document{mapping: []MappingNote{
		{Source: "list", Target: "projects", Rule: "top-level tasks naming the same list are filed under one project with that name"},
		{Source: "kind project", Target: "projects", Rule: "a project item becomes a project; its children are filed in it"},
		{Source: "children and checklist", Target: "subtasks", Rule: "children become subtasks; checklist entries become subtasks as well"},
		{Source: "priority", Target: "priority", Rule: "the iCalendar scale: 1–4 → A, 5 → B, 6–9 → C, 0 or absent → no priority"},
		{Source: "due", Target: "deadline", Rule: "kept as the deadline, with its time and zone when it has them"},
		{Source: "start", Target: "start date", Rule: "kept as the date the task becomes available"},
		{Source: "recurrence", Target: "repeat", Rule: "a fixed schedule keeps its dates and lands on the next one still ahead; from_completion counts from completion"},
		{Source: "url and links", Target: "links", Rule: "http and https addresses become links; any other address is kept in the notes"},
	}}
	if app != "" {
		doc.mapping = append([]MappingNote{{Source: "source.app", Target: "none", Rule: "exported by " + app}}, doc.mapping...)
	}
	lists := map[string]*node{}
	for index, raw := range input.Items {
		path := "items[" + strconv.Itoa(index) + "]"
		item, refusal := p.interchangeItem(raw, path, true, 0)
		if refusal != nil {
			return nil, refusal
		}
		name := cleanTitle(raw.List)
		if name == "" {
			doc.roots = append(doc.roots, item)
			continue
		}
		key := normalTitle(name)
		project, exists := lists[key]
		if !exists {
			project = &node{project: true, title: name, line: index + 1}
			lists[key] = project
			doc.roots = append(doc.roots, project)
		}
		project.children = append(project.children, item)
	}
	return doc, nil
}

// interchangeNesting bounds recursion on a hostile document. The library's
// own nesting limit is applied afterwards and is far smaller.
const interchangeNesting = 64

func (p *parser) interchangeItem(raw xItem, path string, top bool, depth int) (*node, *Refusal) {
	fail := func(format string, args ...any) (*node, *Refusal) {
		return nil, refuse(RefusalMalformed, path+": "+format, args...)
	}
	if depth > interchangeNesting {
		return fail("items are nested more than %d levels deep", interchangeNesting)
	}
	if strings.TrimSpace(raw.Title) == "" {
		return fail("title is required")
	}
	item := &node{nativeID: strings.TrimSpace(raw.ID), line: 0}
	item.setTitle(raw.Title)
	item.addNotes(raw.Notes)
	switch raw.Kind {
	case "", "task":
	case "project":
		item.project = true
		if raw.URL != "" || len(raw.Links) > 0 || raw.List != "" || raw.Priority != nil || raw.Flagged ||
			len(raw.Tags) > 0 || raw.Start != nil || raw.Due != nil || raw.Completed || raw.CompletedAt != "" ||
			raw.Location != "" || len(raw.Recurrence) > 0 || len(raw.Alarms) > 0 || len(raw.Checklist) > 0 {
			return fail("a project carries only id, title, notes, created_at, modified_at and children")
		}
	default:
		return fail("kind must be \"task\" or \"project\"")
	}
	if raw.List != "" && !top {
		return fail("list is only valid on a top-level item")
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
		item.lose("created_at", raw.CreatedAt, LossDropped, "Tasks records the day a task was imported, not when it was first created")
	}
	if raw.ModifiedAt != "" {
		item.lose("modified_at", raw.ModifiedAt, LossDropped, "Tasks stamps a task when it changes here, not when it changed elsewhere")
	}

	if !item.project {
		if refusal := p.interchangeFields(item, raw, path); refusal != nil {
			return nil, refusal
		}
	}
	for index, entry := range raw.Checklist {
		if strings.TrimSpace(entry.Title) == "" {
			return fail("checklist[%d].title is required", index)
		}
		child := &node{completed: entry.Completed}
		child.setTitle(entry.Title)
		if entry.Completed {
			child.warn(WarnCompletionDate, "checklist", entry.Title,
				"the checklist entry has no completion date; it is closed as of today")
		}
		item.children = append(item.children, child)
	}
	if len(raw.Checklist) > 0 {
		item.lose("checklist", strconv.Itoa(len(raw.Checklist))+" entries", LossChanged,
			"Tasks has no checklists; each entry becomes a subtask")
	}
	for index, entry := range raw.Children {
		if entry.Kind == "project" && !item.project {
			return fail("children[%d]: a project cannot be nested under a task", index)
		}
		child, refusal := p.interchangeItem(entry, path+".children["+strconv.Itoa(index)+"]", false, depth+1)
		if refusal != nil {
			return nil, refusal
		}
		item.children = append(item.children, child)
	}
	return item, nil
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
		item.lose("flagged", "true", LossDropped, "Tasks has no flag; use a priority or a tag after importing")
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
	item.completed = raw.Completed
	if raw.CompletedAt != "" {
		if !raw.Completed {
			return fail("completed_at needs completed to be true")
		}
		if date, ok := temporal.ParseDate(raw.CompletedAt); ok {
			item.closedOn = date.ISO()
		} else if instant, err := time.Parse(time.RFC3339, raw.CompletedAt); err == nil {
			item.closedOn = p.instantDate(instant)
		} else {
			return fail("completed_at must be an RFC 3339 timestamp or a YYYY-MM-DD date")
		}
	} else if raw.Completed {
		item.warn(WarnCompletionDate, "completed_at", "", "the source does not say when this was completed; it is closed as of today")
	}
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
		item.lose("location", location, LossChanged, "Tasks has no location field; it is kept as a line in the notes")
	}
	for index, alarm := range raw.Alarms {
		described, problem := alarm.describe()
		if problem != "" {
			return fail("alarms[%d]: %s", index, problem)
		}
		item.lose("alarm", described, LossDropped, "Tasks does not send reminders or notifications")
	}
	rules := []rule{}
	for index, entry := range raw.Recurrence {
		converted, problem := entry.rule()
		if problem != "" {
			return fail("recurrence[%d]: %s", index, problem)
		}
		rules = append(rules, converted)
	}
	p.applyRules(item, "recurrence", rules)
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
