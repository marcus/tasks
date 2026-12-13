package importer

import (
	"encoding/json"
	"strings"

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
	reasons := make([]string, len(p.entries))
	for index, current := range p.entries {
		item := current.node
		switch {
		case chosen != nil && !chosen[current.ref]:
			reasons[index] = SkipNotSelected
		case item.project && current.duplicate:
			reasons[index] = SkipMerged
		case item.project:
		case (item.completed || item.cancelled) && selection.Completed == "exclude":
			reasons[index] = SkipCompleted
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
	build := &Build{Created: []Created{}, Skipped: []Skipped{}, Headings: []CreatedHeading{}}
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
		if parentID == "" {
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
	}

	// A project whose new tasks were all filed elsewhere — under the existing
	// tasks they belong to — would be left empty, and so would a heading made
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
	for position, current := range p.entries {
		if ids[position] == "" {
			build.Skipped = append(build.Skipped, Skipped{Ref: current.ref, Reason: reasons[position]})
			continue
		}
		kind := "task"
		if current.node.project {
			kind = "project"
		}
		created := Created{Ref: current.ref, ID: ids[position], Kind: kind, ParentID: parents[position],
			Carried: carried[position] != "", CarriedFor: carried[position], Detached: detached[position]}
		if owner, isNew := owners[parents[position]]; isNew {
			created.ParentRef = &p.entries[owner].ref
		}
		build.Created = append(build.Created, created)
	}

	// Group the new records by the id they are filed under, in proposal
	// order, then emit each existing record followed — once its own subtree
	// ends — by the new subtrees appended to it.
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
		out = append(out, row)
		open = append(open, row.String("id"))
	}
	closeTo("")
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
		row.SetString("parent", parentID)
		row.SetString("title", item.title)
		if len(item.notes) > 0 {
			row.SetString("body", strings.Join(item.notes, "\n"))
		}
		return row
	}
	row.SetString("type", "task")
	row.SetString("id", id)
	row.SetString("parent", parentID)
	row.SetString("state", p.state(current))
	if item.priority != "" {
		row.SetString("priority", item.priority)
	}
	row.SetString("title", item.title)
	if len(item.tags) > 0 {
		row.Set("tags", record.RawStrings(item.tags))
	}
	writeWhen(&row, "scheduled", item.start)
	writeWhen(&row, "deadline", item.due)
	if item.recur != nil {
		row.SetString("recur", item.recur.cookie)
	}
	if item.completed || item.cancelled {
		row.SetString("closed", p.closed(item))
	}
	if len(item.links) > 0 {
		if raw, err := json.Marshal(item.links); err == nil {
			row.Set("links", raw)
		}
	}
	body := []string{SourceLine(p.env.Today.ISO(), p.format, current.sourceKey)}
	row.SetString("body", strings.Join(append(body, item.notes...), "\n"))
	return row
}

// container is the stored form of a carried parent: an open item with the
// source's title and nothing else of its own. It keeps the source line, so a
// later import of the whole file finds it and files the rest under it.
func (p *Plan) container(current *entry, id, parentID string) record.Record {
	item := current.node
	row := record.Record{}
	if item.project {
		row.SetString("type", "section")
		row.SetString("id", id)
		row.SetString("parent", parentID)
		row.SetString("title", item.title)
		return row
	}
	state := "TODO"
	if p.inbox && current.parent == nil {
		state = "INBOX"
	}
	row.SetString("type", "task")
	row.SetString("id", id)
	row.SetString("parent", parentID)
	row.SetString("state", state)
	row.SetString("title", item.title)
	row.SetString("body", SourceLine(p.env.Today.ISO(), p.format, current.sourceKey))
	return row
}

// SourceLine is the body line that records where an imported task came from.
// It is what finds the same source item again on a later import, after the
// task has been renamed or moved.
func SourceLine(today, format, key string) string {
	return "Imported [" + today + "] from " + format + " (source " + key + ")."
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
