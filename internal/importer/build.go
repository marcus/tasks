package importer

import (
	"encoding/json"
	"github.com/marcus/tasks/internal/checklist"
	"strconv"
	"strings"

	sections "github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
)

// Selection is what the caller chose to apply from a proposal.
type Selection struct {
	// Refs are the proposal refs to import; nil means every item.
	Refs []string
	// Duplicates is "skip" (the default) or "keep". Projects are never
	// duplicated: an existing project of the same name takes the new tasks.
	Duplicates string
	// Completed is "include" (the default) or "exclude".
	Completed string
	// Ancestors is what happens to the parents of an imported item that are
	// not imported themselves. "carry" (the default) creates each one as an
	// open container, with its title only, so the item keeps its place.
	// "flat" files the item under the nearest parent that is imported or
	// already exists, and failing that at the destination.
	Ancestors string
}

// view is the selection with its defaults spelled out.
func (s Selection) view() SelectionView {
	view := SelectionView{Refs: s.Refs, Duplicates: "skip", Completed: "include", Ancestors: "carry"}
	if s.Duplicates != "" {
		view.Duplicates = s.Duplicates
	}
	if s.Completed != "" {
		view.Completed = s.Completed
	}
	if s.Ancestors != "" {
		view.Ancestors = s.Ancestors
	}
	return view
}

// Created is one record an import wrote. ParentID is the record it is filed
// under and ParentRef the proposal item that record came from, when it is
// one of this import's. Carried marks a parent that was not imported as
// itself and was created, open and with its title only, to hold an imported
// item; CarriedFor is why it was not imported as itself. Detached marks an
// item filed away from its parent in the source.
type Created struct {
	Ref        string  `json:"ref"`
	ID         string  `json:"id"`
	Kind       string  `json:"kind"`
	ParentID   string  `json:"parent_id"`
	ParentRef  *string `json:"parent_ref"`
	Carried    bool    `json:"carried"`
	CarriedFor string  `json:"carried_for,omitempty"`
	Detached   bool    `json:"detached"`
}

// Filled is one container an import filled in: a parent an earlier import
// brought along with its title only, given the fields of its own item now.
// Sets and Kept are the proposal item's, as previewed.
type Filled struct {
	Ref  string   `json:"ref"`
	ID   string   `json:"id"`
	Kind string   `json:"kind"`
	Sets []string `json:"sets"`
	Kept []string `json:"kept"`
}

// Skipped is one proposal item an import did not write, and why.
type Skipped struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// The reasons an item is skipped.
const (
	SkipNotSelected = "not_selected"
	SkipDuplicate   = "duplicate"
	SkipCompleted   = "completed"
	SkipMerged      = "merged_into_existing_project"
	SkipEmpty       = "empty_project"
)

// CreatedHeading is a destination heading the import had to create.
type CreatedHeading struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Build is the outcome of applying a selection to a plan: the complete new
// live record list and the account of what was created and skipped.
type Build struct {
	Records  []record.Record
	Created  []Created
	Filled   []Filled
	Skipped  []Skipped
	Headings []CreatedHeading
}

// Build turns the plan and a selection into the records one write installs.
// `live` must be the records the plan was made against; `mint` returns an id
// not used anywhere in the library or earlier in this build.
//
// A skipped item never drops its descendants, and an imported item keeps its
// place. A new task whose parent is not imported is filed under what that
// parent stands for (the existing task or project it duplicates). A parent
// that stands for nothing is carried: created as an open container with its
// title only, and reported as carried. Only a selection that asks for "flat"
// files the task under the nearest ancestor that is imported or exists, and
// finally under the destination; those items are reported as detached.
//
// An item the library holds a carried container for is neither created nor
// skipped as a copy: when it is chosen, the container is filled in where it
// stands, in the same record list, and reported as filled.
func (p *Plan) Build(selection Selection, live []record.Record, mint func() string) (*Build, *Refusal) {
	switch selection.Duplicates {
	case "", "skip", "keep":
	default:
		return nil, refuse(RefusalInvalidOptions, "duplicates must be skip or keep")
	}
	switch selection.Completed {
	case "", "include", "exclude":
	default:
		return nil, refuse(RefusalInvalidOptions, "completed must be include or exclude")
	}
	switch selection.Ancestors {
	case "", "carry", "flat":
	default:
		return nil, refuse(RefusalInvalidOptions, "ancestors must be carry or flat")
	}
	var chosen map[string]bool
	if selection.Refs != nil {
		chosen = map[string]bool{}
		known := map[string]bool{}
		for _, current := range p.entries {
			known[current.ref] = true
		}
		for _, ref := range selection.Refs {
			if !known[ref] {
				return nil, refuse(RefusalInvalidOptions, "%q is not an item of this proposal", ref)
			}
			chosen[ref] = true
		}
	}

	// Decide every item, tasks first so a project knows whether anything
	// under it is being created.
	//
	// An item that fills a container is given the action as its reason. It
	// is not created, so everything below that asks "is this one created"
	// passes it by, and it stands for the container it fills.
	reasons := make([]string, len(p.entries))
	for index, current := range p.entries {
		item := current.node
		switch {
		case chosen != nil && !chosen[current.ref]:
			reasons[index] = SkipNotSelected
		case item.project && (item.completed || item.cancelled) && selection.Completed == "exclude":
			// Not created or filled in as itself, so a container stays
			// open; open work beneath it is carried under an open
			// container, as for any parent that is not imported.
			reasons[index] = SkipCompleted
		case item.project && current.fill != nil:
			reasons[index] = ActionFill
		case item.project && current.duplicate:
			reasons[index] = SkipMerged
		case item.project:
		case (item.completed || item.cancelled) && selection.Completed == "exclude":
			reasons[index] = SkipCompleted
		case current.fill != nil:
			// Whatever is asked of duplicates: the container is a
			// placeholder for this very item, not a copy of it.
			reasons[index] = ActionFill
		case current.duplicate && selection.Duplicates != "keep":
			reasons[index] = SkipDuplicate
		}
	}
	// A project is created only if the source had it empty or something
	// beneath it is created. Walking backwards visits children first.
	creates := make([]bool, len(p.entries))
	hadChildren := make([]bool, len(p.entries))
	for index := len(p.entries) - 1; index >= 0; index-- {
		current := p.entries[index]
		if reasons[index] == "" && current.node.project && hadChildren[index] && !creates[index] {
			reasons[index] = SkipEmpty
		}
		if current.parent != nil {
			hadChildren[current.parent.index] = true
			if reasons[index] == "" || creates[index] {
				creates[current.parent.index] = true
			}
		}
	}

	// An item that is being created needs its parent. A parent that is not
	// created itself either stands for something (an existing record, or an
	// earlier item of the file it repeats) or is carried. Walking backwards
	// settles a child before its parent, so a chain of parents is carried
	// from the item up.
	carried := make([]string, len(p.entries)) // why a carried entry was not imported as itself
	needed := make([]bool, len(p.entries))
	for index := len(p.entries) - 1; index >= 0; index-- {
		current := p.entries[index]
		if needed[index] && reasons[index] != "" {
			switch {
			case current.host != "":
			case current.twin != nil:
				needed[current.twin.index] = true
			case selection.Ancestors != "flat":
				carried[index], reasons[index] = reasons[index], ""
			}
		}
		if reasons[index] == "" && current.parent != nil {
			needed[current.parent.index] = true
		}
	}

	index := indexLibrary(Library{Live: live})
	build := &Build{Created: []Created{}, Filled: []Filled{}, Skipped: []Skipped{}, Headings: []CreatedHeading{}}
	ids := make([]string, len(p.entries)) // new id of a created entry
	newDepth := map[string]int{}          // task depth of a created record, by id
	rows := make([]record.Record, len(p.entries))
	parents := make([]string, len(p.entries)) // the id each created record is filed under
	headings := map[string]string{}           // heading title → new id
	heading := func(title string) string {
		if id, made := headings[title]; made {
			return id
		}
		id := mint()
		headings[title] = id
		build.Headings = append(build.Headings, CreatedHeading{ID: id, Title: title})
		return id
	}

	// stands resolves what an ancestor stands for: the record created for
	// it, the earlier item of the file it repeats, or the existing record it
	// duplicates. That holds whether or not the ancestor was chosen: an item
	// under a task that already exists belongs under that task.
	var stands func(current *entry) (string, bool)
	stands = func(current *entry) (string, bool) {
		switch {
		case ids[current.index] != "":
			return ids[current.index], true
		case current.twin != nil:
			return stands(current.twin)
		case current.host != "":
			return current.host, true
		}
		return "", false
	}
	detached := make([]bool, len(p.entries))
	// A project the source names as one (kind "project") is marked when it
	// lands where a project lives: inside an area, or under the Projects
	// heading. Anywhere else (a project --into a list) it stays a plain list.
	rootID := sections.RootID(live)
	newAreas := map[string]bool{}
	holdsProjects := func(parentID string) bool {
		if parentID == "" {
			return false
		}
		if newAreas[parentID] || headings["Projects"] == parentID {
			return true
		}
		row, isLive := index.byID[parentID]
		if !isLive || row.String("type") != "section" || row.Truthy("parent") {
			return false
		}
		kind := sections.TopKind(row, rootID)
		return kind == sections.Area || kind == sections.ProjectsRoot
	}

	for position, current := range p.entries {
		if reasons[position] != "" {
			continue
		}
		item := current.node
		parentID, parentDepth := "", 0
		for ancestor := current.parent; ancestor != nil; ancestor = ancestor.parent {
			id, found := stands(ancestor)
			if !found {
				continue
			}
			if item.project {
				// A project is filed only under a section.
				if created := ids[ancestor.index] != ""; created && !ancestor.node.project {
					continue
				}
				if row, isLive := index.byID[id]; isLive && row.String("type") != "section" {
					continue
				}
			}
			parentID = id
			if _, isLive := index.byID[id]; isLive {
				parentDepth = index.taskDepth(id)
			} else {
				parentDepth = newDepth[id]
			}
			detached[position] = ancestor != current.parent
			break
		}
		if parentID == "" && current.parent != nil {
			detached[position] = true
		}
		// An unfiled top-level task (Things' Anytime or Someday with no area)
		// belongs at the library root, not in Inbox (daymark GH #6).
		root := parentID == "" && current.parent == nil && (item.unfiled || item.area) && p.rootAllowed
		if parentID == "" && !root {
			switch {
			case item.project && p.projects != "":
				parentID = p.projects
			case item.project:
				parentID = heading("Projects")
			case p.tasks != "":
				parentID = p.tasks
			default:
				parentID = heading("Inbox")
			}
		}
		depth := parentDepth
		if !item.project {
			depth = parentDepth + 1
			if depth > 1 && depth > p.env.MaxDepth {
				return nil, refuseAt(item.line, RefusalTooDeep,
					"\"%s\" would be nested %d tasks deep and this library allows %d (max_depth). Raise the limit or choose a different selection; nothing was imported.",
					quoted(item.title), depth, p.env.MaxDepth)
			}
		}
		id := mint()
		ids[position], parents[position] = id, parentID
		newDepth[id] = depth
		if carried[position] != "" {
			rows[position] = p.container(current, id, parentID)
		} else {
			rows[position] = p.record(current, id, parentID)
		}
		if item.area {
			newAreas[id] = true
		}
		if item.explicitProject && holdsProjects(parentID) {
			rows[position].SetString(sections.RoleKey, sections.Project)
		}
	}

	// A project whose new tasks were all filed elsewhere, under the existing
	// tasks they belong to, would be left empty, and so would a heading made
	// only for it. Neither is created. Walking backwards settles an inner
	// project before the one that holds it.
	filed := map[string]int{}
	for position := range p.entries {
		if ids[position] != "" {
			filed[parents[position]]++
		}
	}
	for position := len(p.entries) - 1; position >= 0; position-- {
		if ids[position] == "" || !p.entries[position].node.project || !hadChildren[position] || filed[ids[position]] > 0 {
			continue
		}
		filed[parents[position]]--
		ids[position], reasons[position] = "", SkipEmpty
		if carried[position] != "" {
			// A container made for nothing goes back to why it was skipped.
			reasons[position] = carried[position]
		}
	}
	owners := map[string]int{} // new id → the entry it was created for
	for position := range p.entries {
		if ids[position] != "" {
			owners[ids[position]] = position
		}
	}
	kept := build.Headings[:0]
	for _, made := range build.Headings {
		if filed[made.ID] > 0 {
			kept = append(kept, made)
		}
	}
	build.Headings = kept
	filled := map[string]record.Record{} // container id → the record as filled in
	for position, current := range p.entries {
		kind := "task"
		if current.node.project {
			kind = "project"
		}
		if ids[position] == "" && reasons[position] == ActionFill {
			filled[current.fill.id] = current.fill.row
			build.Filled = append(build.Filled, Filled{Ref: current.ref, ID: current.fill.id, Kind: kind,
				Sets: current.fill.sets, Kept: current.fill.kept})
			continue
		}
		if ids[position] == "" {
			build.Skipped = append(build.Skipped, Skipped{Ref: current.ref, Reason: reasons[position]})
			continue
		}
		created := Created{Ref: current.ref, ID: ids[position], Kind: kind, ParentID: parents[position],
			Carried: carried[position] != "", CarriedFor: carried[position], Detached: detached[position]}
		if owner, isNew := owners[parents[position]]; isNew {
			created.ParentRef = &p.entries[owner].ref
		}
		build.Created = append(build.Created, created)
	}

	// Group the new records by the id they are filed under, in proposal
	// order, then emit each existing record followed, once its own subtree
	// ends, by the new subtrees appended to it.
	children := map[string][]int{}
	for position := range p.entries {
		if ids[position] != "" {
			children[parents[position]] = append(children[parents[position]], position)
		}
	}
	out := make([]record.Record, 0, len(live)+len(build.Created)+len(build.Headings)+1)
	var emit func(parent string)
	emit = func(parent string) {
		for _, position := range children[parent] {
			out = append(out, rows[position])
			emit(ids[position])
		}
	}
	if len(live) == 0 {
		out = append(out, record.Record{Fields: []record.Field{
			{Key: "type", Value: record.RawString("meta")},
			{Key: "version", Value: record.RawInt(2)},
		}})
	}
	open := []string{}
	closeTo := func(parent string) {
		for len(open) > 0 && open[len(open)-1] != parent {
			emit(open[len(open)-1])
			open = open[:len(open)-1]
		}
	}
	for _, row := range live {
		kind := row.String("type")
		if kind != "task" && kind != "section" {
			out = append(out, row)
			continue
		}
		closeTo(row.String("parent"))
		if replacement, isFilled := filled[row.String("id")]; isFilled {
			row = replacement
		}
		out = append(out, row)
		open = append(open, row.String("id"))
	}
	closeTo("")
	emit("") // new root-level tasks, after the existing top level
	for _, made := range build.Headings {
		out = append(out, record.Record{Fields: []record.Field{
			{Key: "type", Value: record.RawString("section")},
			{Key: "id", Value: record.RawString(made.ID)},
			{Key: "title", Value: record.RawString(made.Title)},
		}})
		emit(made.ID)
	}
	build.Records = out
	return build, nil
}

// record is the stored form of one created item. Key order does not matter
// here: emission writes every record in the canonical order.
func (p *Plan) record(current *entry, id, parentID string) record.Record {
	item := current.node
	row := record.Record{}
	if item.project {
		row.SetString("type", "section")
		row.SetString("id", id)
		if parentID != "" { // an area sits at the top level
			row.SetString("parent", parentID)
		}
		row.SetString("title", item.title)
		if len(item.notes) > 0 {
			row.SetString("body", strings.Join(item.notes, "\n"))
		}
		// A finished project is stamped as `project complete` or `project
		// drop` stamps it. Its tasks carry their own states.
		if item.completed || item.cancelled {
			row.SetString("state", p.state(current))
			row.SetString("closed", p.closed(item))
		}
		return row
	}
	row.SetString("type", "task")
	row.SetString("id", id)
	if parentID != "" {
		row.SetString("parent", parentID)
	}
	row.SetString("state", p.state(current))
	if item.priority != "" {
		row.SetString("priority", item.priority)
	}
	row.SetString("title", item.title)
	tags := item.effectiveTags()
	if len(tags) > 0 {
		row.Set("tags", record.RawStrings(tags))
	}
	writeWhen(&row, "scheduled", item.start)
	writeWhen(&row, "deadline", item.due)
	if item.recur != nil {
		row.SetString("recur", item.recur.cookie)
		if item.recur.anchor != "" {
			row.SetString("recur_anchor", item.recur.anchor)
		}
	}
	if item.completed || item.cancelled {
		row.SetString("closed", p.closed(item))
	}
	if len(item.links) > 0 {
		if raw, err := json.Marshal(item.links); err == nil {
			row.Set("links", raw)
		}
	}
	if raw := checklist.Encode(item.checklist); raw != nil {
		row.Set("checklist", raw)
	}
	body := []string{SourceLine(p.env.Today.ISO(), p.format, current.sourceKey)}
	row.SetString("body", strings.Join(append(body, item.notes...), "\n"))
	return row
}

// container is the stored form of a carried parent: an open item with the
// source's title and nothing else of its own. Its notes are one line that
// says it is a container, so a later import of its own item finds it, files
// the rest under it and fills it in.
func (p *Plan) container(current *entry, id, parentID string) record.Record {
	item := current.node
	row := record.Record{}
	if item.project {
		row.SetString("type", "section")
		row.SetString("id", id)
		if parentID != "" {
			row.SetString("parent", parentID)
		}
		row.SetString("title", item.title)
		row.SetString("body", ProjectContainerLine(p.env.Today.ISO(), p.format))
		return row
	}
	row.SetString("type", "task")
	row.SetString("id", id)
	if parentID != "" {
		row.SetString("parent", parentID)
	}
	row.SetString("state", p.containerState(current))
	row.SetString("title", item.title)
	row.SetString("body", ContainerLine(p.env.Today.ISO(), p.format, current.sourceKey))
	return row
}

// SourceLine is the body line that records where an imported task came from.
// It is what finds the same source item again on a later import, after the
// task has been renamed or moved.
func SourceLine(today, format, key string) string {
	return "Imported [" + today + "] from " + format + " (source " + key + ")."
}

// ContainerLine is the source line of a task that was brought along as a
// container: the same line, saying so before its full stop. A build that
// reads only the plain line does not take it for a source line at all, and
// falls back to matching by title.
func ContainerLine(today, format, key string) string {
	return "Imported [" + today + "] from " + format + " (source " + key + ")" + containerEnding + "."
}

// ProjectContainerLine is the one line of notes a project that was brought
// along is created with. A project has no source identifier (it is found by
// its name), so the line names only the format it came from.
func ProjectContainerLine(today, format string) string {
	return "Imported [" + today + "] from " + format + containerEnding + "."
}

// fill is a container and the record it becomes when its own item is
// imported. It is worked out once, when the item is placed against the
// library, so a preview names exactly the fields an apply sets.
type fill struct {
	id     string
	row    record.Record
	sets   []string
	kept   []string
	losses []Loss
}

func (f *fill) set(field string) { f.sets = append(f.sets, field) }

// keep records a value of the file that is not applied because the container
// holds one of its own. A container is created with a title and nothing
// else, so whatever else it holds now, a person put there.
func (f *fill) keep(field, value, reason string) {
	f.kept = append(f.kept, field)
	f.losses = append(f.losses, Loss{Code: LostKept, Field: field, Value: quoted(value), Kind: LossDropped, Reason: reason})
}

const sinceBroughtAlong = "after it was brought along; that is kept and the file's value is not applied"

// fillTask is a carried task given the fields of its own item. Each field is
// set only where the container has none. A field it has was set by a person
// since, and is kept: the file's value for it is reported, never written
// over. The source line loses its container ending, so the task is from then
// on an imported task like any other.
func (p *Plan) fillTask(current *entry, existing record.Record) *fill {
	item := current.node
	out := &fill{id: existing.String("id"), sets: []string{}, kept: []string{},
		row: record.Record{Fields: append([]record.Field{}, existing.Fields...)}}
	row := &out.row

	// The title was the file's when the container was made. A different
	// one now is a rename, and it stays.
	if held := existing.String("title"); held != item.title {
		out.keep("title", item.title, "the task was renamed to \""+quoted(held)+"\" after it was brought along; that is kept and the file's title is not applied")
	}
	if item.priority != "" {
		switch held := existing.String("priority"); {
		case held == "":
			row.SetString("priority", item.priority)
			out.set("priority")
		case held != item.priority:
			out.keep("priority", item.priority, "the task was given priority "+held+" "+sinceBroughtAlong)
		}
	}
	if tags := item.effectiveTags(); len(tags) > 0 {
		held, _ := existing.Get("tags")
		switch {
		case record.Absent(held):
			row.Set("tags", record.RawStrings(tags))
			out.set("tags")
		case string(held) != string(record.RawStrings(tags)):
			out.keep("tags", strings.Join(tags, " "), "the task was given tags of its own "+sinceBroughtAlong)
		}
	}
	// A repeat is counted from the task's dates, so the file's repeat is
	// set only on a task that has no date and no repeat of its own.
	ownDates := existing.Truthy("scheduled") || existing.Truthy("deadline")
	for _, date := range []struct {
		key, field string
		when       *When
	}{{"scheduled", "scheduled", item.start}, {"deadline", "deadline", item.due}} {
		if date.when == nil {
			continue
		}
		wanted := record.Record{}
		writeWhen(&wanted, date.key, date.when)
		if !existing.Truthy(date.key) && existing.Truthy("lead") {
			// A lead time stands beside one date and says when the task
			// comes into view; a record cannot hold it beside two.
			out.keep(date.field, strings.TrimSpace(date.when.Date+" "+date.when.Time+" "+date.when.Timezone),
				"the task was given a date with a lead time after it was brought along, which a second date would contradict; the file's value is not applied")
			continue
		}
		if !existing.Truthy(date.key) {
			row.Delete(date.key + "_time")
			writeWhen(row, date.key, date.when)
			out.set(date.field)
			continue
		}
		heldTime, _ := existing.Get(date.key + "_time")
		wantedTime, _ := wanted.Get(date.key + "_time")
		if existing.String(date.key) != date.when.Date || string(heldTime) != string(wantedTime) {
			out.keep(date.field, strings.TrimSpace(date.when.Date+" "+date.when.Time+" "+date.when.Timezone),
				"the task was given a date of its own ("+existing.String(date.key)+") "+sinceBroughtAlong)
		}
	}
	if item.recur != nil {
		switch held := existing.String("recur"); {
		case held == "" && !ownDates:
			row.SetString("recur", item.recur.cookie)
			if item.recur.anchor != "" {
				row.SetString("recur_anchor", item.recur.anchor)
			}
			out.set("recurrence")
		case held == "":
			out.keep("recurrence", item.recur.source,
				"the task was given a date of its own after it was brought along, and a repeat is counted from the task's dates; the file's repeat is not applied")
		case held != item.recur.cookie || existing.String("recur_anchor") != item.recur.anchor:
			out.keep("recurrence", item.recur.source, "the task was given a repeat or anchor of its own ("+held+") "+sinceBroughtAlong)
		}
	}
	if len(item.links) > 0 {
		wanted, _ := json.Marshal(item.links)
		held, _ := existing.Get("links")
		switch {
		case record.Absent(held):
			row.Set("links", wanted)
			out.set("links")
		case string(held) != string(wanted):
			addresses := make([]string, 0, len(item.links))
			for _, link := range item.links {
				addresses = append(addresses, link.URL)
			}
			out.keep("links", strings.Join(addresses, " "), "the task was given links of its own "+sinceBroughtAlong)
		}
	}
	// The checklist (ADR 0018) is filled in the same way: the file's, unless
	// the task was given one of its own after it was brought along.
	if wanted := checklist.Encode(item.checklist); wanted != nil {
		held, _ := existing.Get("checklist")
		switch {
		case record.Absent(held):
			row.Set("checklist", wanted)
			out.set("checklist")
		case string(checklist.Encode(mustItems(held))) != string(wanted):
			out.keep("checklist", strconv.Itoa(len(item.checklist))+" entries", "the task was given a checklist of its own "+sinceBroughtAlong)
		}
	}

	// The state follows the file only from the two states a container is
	// created in. Any other state is one a person chose, and a task a
	// person handed to someone is not closed under them.
	state := existing.String("state")
	untouched := state == "INBOX" || state == "TODO"
	switch {
	case (item.completed || item.cancelled) && untouched && !existing.Truthy("delegation"):
		row.SetString("state", p.state(current))
		row.SetString("closed", p.closed(item))
		out.sets = append([]string{"state"}, out.sets...)
	case (item.completed || item.cancelled) && untouched:
		out.keep("state", p.state(current), "the task was handed to someone after it was brought along; it is left open")
	case item.completed || item.cancelled:
		out.keep("state", p.state(current), "the task was moved to "+state+" after it was brought along; it is left open")
	case state == "INBOX" && (row.Truthy("scheduled") || row.Truthy("deadline")):
		// A date on an Inbox item is what processing it means.
		row.SetString("state", "TODO")
		out.sets = append([]string{"state"}, out.sets...)
	}

	// The notes: the source line, as a plain one from now on, then the
	// file's notes, unless a person has written notes of their own beneath it.
	_, own, _ := strings.Cut(existing.String("body"), "\n")
	body := []string{SourceLine(p.env.Today.ISO(), p.format, current.sourceKey)}
	wanted := strings.Join(item.notes, "\n")
	switch {
	case own == "" && wanted != "":
		body = append(body, wanted)
		out.set("notes")
	case own != "":
		body = append(body, own)
		if wanted != "" && wanted != own {
			out.keep("notes", wanted, "the task was given notes of its own "+sinceBroughtAlong)
		}
	}
	row.SetString("body", strings.Join(body, "\n"))
	return out
}

// fillProject is a carried project given its notes, which is all a project
// has besides its name. The line that marked it as a container goes.
func (p *Plan) fillProject(current *entry, existing record.Record) *fill {
	item := current.node
	out := &fill{id: existing.String("id"), sets: []string{}, kept: []string{},
		row: record.Record{Fields: append([]record.Field{}, existing.Fields...)}}
	_, own, _ := strings.Cut(existing.String("body"), "\n")
	wanted := strings.Join(item.notes, "\n")
	switch {
	case own == "" && wanted == "":
		out.row.Delete("body")
	case own == "":
		out.row.SetString("body", wanted)
		out.set("notes")
	default:
		out.row.SetString("body", own)
		if wanted != "" && wanted != own {
			out.keep("notes", wanted, "the project was given notes of its own "+sinceBroughtAlong)
		}
	}
	// A container is created open. A finished project closes it, unless a
	// person closed it already, which is their decision.
	if item.completed || item.cancelled {
		if existing.Truthy("state") || existing.Truthy("closed") {
			out.keep("state", p.state(current), "the project was closed "+sinceBroughtAlong)
		} else {
			out.row.SetString("state", p.state(current))
			out.row.SetString("closed", p.closed(item))
			out.sets = append([]string{"state"}, out.sets...)
		}
	}
	return out
}

func writeWhen(row *record.Record, key string, when *When) {
	if when == nil {
		return
	}
	row.SetString(key, when.Date)
	if when.Time == "" {
		return
	}
	text := `{"local":` + string(record.RawString(when.Time))
	if when.Timezone != "" {
		text += `,"timezone":` + string(record.RawString(when.Timezone))
	}
	row.Set(key+"_time", json.RawMessage(text+"}"))
}

// mustItems is a stored checklist's items, or none when it doesn't parse.
func mustItems(raw json.RawMessage) []checklist.Item {
	items, _ := checklist.Parse(raw)
	return items
}

// MarshalJSON writes a root-level creation's parent as null, not "", so the
// wire keeps parent_id to an id or nothing (OpenAPI ImportCreated).
func (c Created) MarshalJSON() ([]byte, error) {
	type plain Created
	var parent *string
	if c.ParentID != "" {
		parent = &c.ParentID
	}
	return json.Marshal(struct {
		plain
		ParentID *string `json:"parent_id"`
	}{plain(c), parent})
}

// effectiveTags are the tags an item is written with: its own, plus the On
// Hold marker for a Someday item. Preview, creation and fill all use them.
func (n *node) effectiveTags() []string {
	if !n.someday {
		return n.tags
	}
	for _, tag := range n.tags {
		if tag == deferTag {
			return n.tags
		}
	}
	return append(append([]string{}, n.tags...), deferTag)
}
