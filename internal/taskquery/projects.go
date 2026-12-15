package taskquery

import (
	"github.com/marcus/tasks/internal/outline"
	"sort"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/query"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// ProjectView is the canonical project/area resource: a section rolled up over
// its open, non-deferred descendant tasks at any depth.
//
// Kind distinguishes a project (a section under the top-level "Projects"
// heading) from an area (any other top-level list that currently holds open
// work). Stuck flags a project with no open NEXT action — including one
// with zero open tasks. An area is never stuck. Line is the physical coordinate for adapters; like the
// task resource it never appears in the JSON, keeping reusable resources free
// of file positions. NextDate is the soonest deadline-or-scheduled date across
// the rolled-up open tasks, the key the listing sorts on (absent sorts last).
// HeldCount counts open descendant tasks excluded from the rollup because they
// are deferred or held (own or inherited hold); the archive refusal treats them
// as open work too, so a parked-but-open project cannot be swept by accident.
type ProjectView struct {
	ID          string
	Title       string
	ParentID    string
	HasParentID bool
	Kind        string
	Line        int
	OpenCount   int
	NextCount   int
	NextDate    temporal.Date
	HasNextDate bool
	NextTime    APITime
	HasNextTime bool
	NextAt      time.Time
	Stuck       bool
	Body        string
	HasBody     bool
	TaskIDs     []string
	HeldCount   int
	State       string
	Closed      string
	HasClosed   bool
}

// IsClosed reports whether the project section is closed (DONE or CANCELLED).
func (v ProjectView) IsClosed() bool { return v.HasClosed }

// Open reports whether the project is still open.
func (v ProjectView) Open() bool { return !v.HasClosed }

// Projects is every project and area as a rolled-up view.
//
// Projects are the section children of the top-level "Projects" heading, listed
// even when empty — an empty project is a commitment you have not started, and
// hiding it is how a project goes quietly missing. Areas are the other
// top-level lists that currently hold open, non-deferred work, excluding the
// reserved GTD lists (see reservedListTitles), the Projects heading itself, and
// everything inside its subtree (a nested sub-section rolls up into its project
// rather than listing beside it).
//
// Sorted projects before areas, then by soonest date (dateless last), then
// title, then file order.
func (q *Queries) Projects() []ProjectView {
	return q.ProjectsIncluding(false)
}

// ProjectsIncluding is Projects with an explicit closed filter. When
// includeClosed is false, closed projects are omitted — the default for every
// existing caller. When true, they are included.
func (q *Queries) ProjectsIncluding(includeClosed bool) []ProjectView {
	root, hasRoot := q.projectsRoot()
	views := []ProjectView{}
	for _, section := range q.liveSections() {
		if q.sectionKind(section) == outline.Project {
			view := q.buildProjectView(section, "project")
			if !includeClosed && view.HasClosed {
				continue
			}
			views = append(views, view)
		}
	}
	for _, section := range q.liveSections() {
		if !q.areaCandidate(section, root, hasRoot) {
			continue
		}
		view := q.buildProjectView(section, "area")
		if view.OpenCount > 0 || q.HoldsOpenProject(view.ID) {
			views = append(views, view)
		}
	}
	return sortProjects(views)
}

// ProjectsInFileOrder is every project, closed ones included, then every area,
// including one with no open work yet, each in file order: the order a person
// chose. Clients that show a person's own lists, such as a sidebar, use it;
// the Projects review listing keeps its urgency order.
func (q *Queries) ProjectsInFileOrder() []ProjectView {
	root, hasRoot := q.projectsRoot()
	projects, areas := []ProjectView{}, []ProjectView{}
	for _, section := range q.liveSections() {
		switch {
		case q.sectionKind(section) == outline.Project:
			projects = append(projects, q.buildProjectView(section, "project"))
		case q.areaCandidate(section, root, hasRoot):
			areas = append(areas, q.buildProjectView(section, "area"))
		}
	}
	return append(projects, areas...)
}

// ReservedLists is every addressable reserved GTD list — the top-level sections
// the Projects listing deliberately omits, minus Inbox, which stays
// unaddressable. Callers that resolve a section by ref use it to widen the
// listing's candidate set without widening the listing itself.
func (q *Queries) ReservedLists() []ProjectView {
	root, hasRoot := q.projectsRoot()
	views := []ProjectView{}
	for _, section := range q.liveSections() {
		title := stringOf(section, "title")
		if stringOf(section, "parent") != "" || !reservedList(title) || isInboxTitle(title) {
			continue
		}
		if hasRoot && stringOf(section, "id") == stringOf(root, "id") {
			continue
		}
		views = append(views, q.buildProjectView(section, "list"))
	}
	return views
}

// ProjectView is a single project, area or reserved GTD list by section id, or
// ok=false when the id is not such a section: a task, the Projects heading, a
// nested sub-section, or an area holding only finished work.
func (q *Queries) ProjectView(id string) (ProjectView, bool) {
	var section record.Record
	found := false
	for _, candidate := range q.liveSections() {
		if stringOf(candidate, "id") == id && id != "" {
			section, found = candidate, true
			break
		}
	}
	if !found {
		return ProjectView{}, false
	}
	root, hasRoot := q.projectsRoot()
	if q.sectionKind(section) == outline.Project {
		return q.buildProjectView(section, "project"), true
	}
	// A reserved GTD list is excluded from the LISTING, not from resolution: it
	// is still a real section a caller can name, rename, complete or archive,
	// and dropping it here would leave a heading the TUI can still act on but
	// no CLI or API caller can address. It resolves as kind "list".
	// Inbox is the one exception: it is the capture bucket, and renaming,
	// completing or archiving it would take the destination every unfiled task
	// lands in. It has always been unresolvable and stays so.
	if stringOf(section, "parent") == "" && reservedList(stringOf(section, "title")) &&
		!isInboxTitle(stringOf(section, "title")) &&
		!(hasRoot && stringOf(section, "id") == stringOf(root, "id")) {
		return q.buildProjectView(section, "list"), true
	}
	// An area with open work resolves, and so does an empty one, so a new
	// area can be named, filed into, renamed, moved or removed. One holding
	// only finished work, or closed itself, does not.
	if q.areaCandidate(section, root, hasRoot) {
		view := q.buildProjectView(section, "area")
		if view.OpenCount > 0 || q.HoldsOpenProject(view.ID) || (!view.HasClosed && q.SectionEmpty(stringOf(section, "id"))) {
			return view, true
		}
	}
	return ProjectView{}, false
}

// SectionView is a rolled-up view of ANY live section by id — not just the
// projects and areas the Projects listing admits. The outline renders every
// section as a selectable row, and the row's actions (rename, capture,
// complete, archive) all take a bare section id, so the view exists for
// sections the listing would exclude: Inbox, the Projects heading, nested
// sub-sections, and areas with no open work.
//
// Kind is resolved the same way the listing resolves it — "project" for a
// child of the Projects root, "area" for any other top-level section — and
// falls back to "list" for everything nested deeper.
func (q *Queries) SectionView(id string) (ProjectView, bool) {
	if id == "" {
		return ProjectView{}, false
	}
	for _, section := range q.liveSections() {
		if stringOf(section, "id") != id {
			continue
		}
		kind := "list"
		switch {
		case q.sectionKind(section) == outline.Project:
			kind = "project"
		case stringOf(section, "parent") == "" && !reservedList(stringOf(section, "title")):
			kind = "area"
		}
		return q.buildProjectView(section, kind), true
	}
	return ProjectView{}, false
}

// liveSections is the live file's section records in file order.
func (q *Queries) liveSections() []record.Record {
	if q.sections != nil {
		return q.sections
	}
	sections := []record.Record{}
	for _, parsed := range q.snapshot.LiveRecords() {
		if stringOf(parsed, "type") == "section" {
			sections = append(sections, parsed)
		}
	}
	q.sections = sections
	return sections
}

// projectsRoot is the top-level section titled "Projects" (case-insensitive).
// Its direct child sections are projects; its whole subtree is excluded from
// the area listing.
func (q *Queries) projectsRoot() (record.Record, bool) {
	if q.projectsRootReady {
		return q.projectsRootRecord, q.projectsRootFound
	}
	q.projectsRootReady = true
	for _, section := range q.liveSections() {
		if stringOf(section, "parent") != "" {
			continue
		}
		if strings.ToLower(strings.TrimSpace(stringOf(section, "title"))) == "projects" {
			q.projectsRootRecord, q.projectsRootFound = section, true
			return q.projectsRootRecord, true
		}
	}
	return record.Record{}, false
}

// areaCandidate is a top-level section that is neither Inbox nor the Projects
// heading. Being top-level already excludes every section inside the Projects
// subtree, whose members carry a parent.
func (q *Queries) areaCandidate(section, root record.Record, hasRoot bool) bool {
	if stringOf(section, "parent") != "" {
		return false
	}
	if hasRoot && stringOf(section, "id") == stringOf(root, "id") {
		return false
	}
	return !reservedList(stringOf(section, "title"))
}

// reservedListTitles are the top-level GTD lists that are NOT areas of
// responsibility: they are saved queries that happen to be spelled as parents.
//
// Membership in each is already derivable from a task's own fields — Next
// Actions is `state == NEXT`, Waiting For is `state == WAITING`, Someday /
// Maybe is the own defer marker that `tasks someday` sets WITHOUT moving the
// record. Listing them beside real projects says a task is committed work when
// the data says the opposite, so they resolve to kind "list" and the Projects
// listing skips them. They remain ordinary sections on disk, keep their tasks,
// and still render in the outline.
//
// Matching is by title because sections carry no role of their own yet; a
// `role` field on the section record is the durable fix.
var reservedListTitles = map[string]bool{
	"inbox": true, "next actions": true, "next": true,
	"waiting for": true, "waiting": true,
	"someday / maybe": true, "someday/maybe": true, "someday": true,
}

func reservedList(title string) bool {
	return reservedListTitles[strings.ToLower(strings.TrimSpace(title))]
}

// ReservedListTitle reports whether a top-level section title is one of the
// saved GTD lists whose membership is already expressed by task state. These
// lists remain addressable sections, but callers should not present them as a
// project or area label beside the task's own state.
func ReservedListTitle(title string) bool { return reservedList(title) }

func isInboxTitle(title string) bool {
	return strings.ToLower(strings.TrimSpace(title)) == "inbox"
}

// projectDescendants is the section's descendant TASKS at any depth, in DFS
// order, split into the rollup and the parked remainder. Deferral is effective
// (own or inherited hold), so a task under a deferred project drops out of the
// rollup too; a future-scheduled task still counts as open work, because it is
// committed, only not yet startable.
//
// An area's rollup stops at the projects inside it: their work belongs to the
// project, never to both (review ownership is disjoint).
func (q *Queries) projectDescendants(section record.Record, kind string) (open, held []store.Item) {
	node := q.tree.NodesByLine[section.Line]
	if node == nil {
		return nil, nil
	}
	var walk func(*Node)
	walk = func(current *Node) {
		if kind == "area" && current != node && current.Section() && q.kindOfID(current.ID) == outline.Project {
			return
		}
		if current.Item != nil && isOpen(current.Item.State) {
			if q.projectDeferred(*current.Item) {
				held = append(held, *current.Item)
			} else {
				open = append(open, *current.Item)
			}
		}
		for _, child := range current.Children {
			walk(child)
		}
	}
	walk(node)
	return open, held
}

// InSection reports whether a task sits anywhere inside the section with this
// id: filed directly in it, in a list or a project inside it, or as a subtask
// at any depth. It is "the tasks of project X" for a listing, and it is
// structural: a closed, held or proposed task inside the section is still
// inside it; the scope decides which of them a reader sees.
//
// It reads the tree and nothing else, so it does not ask what kind of section
// the id names. An area therefore holds the tasks of the projects inside it,
// which is what a listing of the area means. That is deliberately wider than
// the area's rollup (projectDescendants), which stops at those projects so a
// task is reviewed once: the rollup says who owns a task, this says where it
// is.
//
// An ARCHIVED task is placed by the parent it was swept from. The archive
// keeps its own tree, and only a detached root remembers where it came from
// (`archived_parent`, an id), so the climb follows the archive's parent links
// to that root and then carries on from the former parent wherever that
// record is NOW, in the live file, or in the archive when the parent was
// itself swept later. A parent that has since moved takes its archived
// children with it. A root swept from the top level belongs to no section,
// and so does a root that records no origin at all, or one whose former
// parent no longer exists anywhere: see Unplaceable.
func (q *Queries) InSection(item store.Item, sectionID string) bool {
	if sectionID == "" {
		return false
	}
	return q.climb(item, func(container string) bool { return container == sectionID }) == climbStopped
}

// Unplaceable reports an archived task whose place in the live tree cannot be
// known. Either the climb from it ends at an archive root that carries no
// `archived_parent` (sweeps began recording the origin in v1.20.0, so this is
// every task archived before then), or it reaches a former parent that no
// longer exists in either file, because it was deleted after the sweep. Such
// a task is inside no section, which a section-limited listing has to say
// rather than leave to look like "none".
func (q *Queries) Unplaceable(item store.Item) bool {
	if item.Source != store.SourceArchive {
		return false
	}
	end := q.climb(item, func(string) bool { return false })
	return end == climbUnrecorded || end == climbBroken
}

// ArchivedUnplaceable is the archived tasks a section-limited filter selects
// in every respect but the section, and cannot place: the rows the listing may
// be missing. It is empty when the filter names no section or its scope does
// not read the archive.
func (q *Queries) ArchivedUnplaceable(filter query.Filter) []store.Item {
	unplaced := []store.Item{}
	if filter.Project() == "" || !filter.IncludeArchive() {
		return unplaced
	}
	for _, item := range q.List(filter.InProject("")) {
		if q.Unplaceable(item) {
			unplaced = append(unplaced, item)
		}
	}
	return unplaced
}

// HiddenByAvailability counts the open tasks the default open listing leaves
// out because they cannot be worked now, held behind a start date, a hold, or
// an ancestor's, under the same section and filters. They are what
// `--unavailable` lists, and what separates "open and available now" from the
// `projects` rollup's open count. Zero for any filter that does not hide them.
func (q *Queries) HiddenByAvailability(filter query.Filter) int {
	if !filter.HidesUnavailable() {
		return 0
	}
	return len(q.List(filter.Unavailable()))
}

// climbEnd is how a climb from a task toward the top of the tree ended.
type climbEnd int

const (
	// climbStopped: the visitor accepted a container.
	climbStopped climbEnd = iota
	// climbTop: the top of the live file, or a root swept from the top level.
	climbTop
	// climbUnrecorded: an archive root that records no origin.
	climbUnrecorded
	// climbBroken: a parent id that names no record, or a parent loop.
	climbBroken
)

// climb walks from a task up through its containers, offering each container's
// id to visit until one is accepted or the walk runs out.
func (q *Queries) climb(item store.Item, visit func(container string) bool) climbEnd {
	current, found := q.Record(item)
	source := item.Source
	// Each hop moves to a different record, so the record count bounds the
	// climb: a malformed parent loop ends as broken rather than spinning.
	budget := len(q.records[store.SourceLive]) + q.snapshot.ArchiveRecordCount()
	for hops := 0; found && hops <= budget; hops++ {
		parent := stringOf(current, "parent")
		detached := false
		if parent == "" && source == store.SourceArchive {
			parent, detached = stringOf(current, "archived_parent"), true
			if parent == "" {
				return climbUnrecorded
			}
		}
		if parent == "" || (detached && parent == archivedFromRoot) {
			return climbTop
		}
		if visit(parent) {
			return climbStopped
		}
		if !detached {
			current, found = q.recordByID(source, parent)
			continue
		}
		// The former parent is looked for where it most likely still is.
		if current, found = q.recordByID(store.SourceLive, parent); found {
			source = store.SourceLive
			continue
		}
		current, found = q.recordByID(store.SourceArchive, parent)
	}
	return climbBroken
}

// archivedFromRoot is what `archived_parent` holds on a root that was swept
// from the top level of the live file rather than from under a parent.
const archivedFromRoot = "root"

// recordByID is the record carrying a stable id in one file. Where a malformed
// file repeats an id, the first record in file order answers, the same record
// every other by-id lookup settles on.
func (q *Queries) recordByID(source store.Source, id string) (record.Record, bool) {
	q.recordsByIDMu.Lock()
	defer q.recordsByIDMu.Unlock()
	if q.recordsByID == nil {
		q.recordsByID = map[store.Source]map[string]record.Record{}
	}
	index, built := q.recordsByID[source]
	if !built {
		index = map[string]record.Record{}
		for line, parsed := range q.recordsOf(source) {
			key := stringOf(parsed, "id")
			if key == "" {
				continue
			}
			if existing, taken := index[key]; !taken || line < existing.Line {
				index[key] = parsed
			}
		}
		q.recordsByID[source] = index
	}
	parsed, found := index[id]
	return parsed, found
}

func (q *Queries) projectDeferred(item store.Item) bool {
	reason := q.AvailabilityFor(item).Reason
	return reason == ReasonOnHold || reason == ReasonAncestorOnHold
}

func (q *Queries) buildProjectView(section record.Record, kind string) ProjectView {
	openItems, heldItems := q.projectDescendants(section, kind)
	nextCount := 0
	for _, item := range openItems {
		if item.State == "NEXT" {
			nextCount++
		}
	}

	// The soonest boundary across the rollup, first-in-file breaking ties —
	// Ruby's min_by keeps the first minimum, and the row this date labels has to
	// be reproducible.
	var nextItem store.Item
	var nextValue temporal.Value
	hasNext := false
	var nextKey time.Time
	for _, item := range openItems {
		value, ok := q.DeadlineValue(item)
		if !ok {
			value, ok = q.ScheduledValue(item)
		}
		if !ok {
			continue
		}
		key := q.agendaSortKey(item)
		if !hasNext || key.Before(nextKey) {
			nextItem, nextValue, nextKey, hasNext = item, value, key, true
		}
	}

	taskIDs := []string{}
	for _, item := range openItems {
		taskIDs = append(taskIDs, item.ID)
	}

	view := ProjectView{
		ID: stringOf(section, "id"), Title: stringOf(section, "title"),
		Kind: kind, Line: section.Line,
		OpenCount: len(openItems), NextCount: nextCount,
		Stuck: nextCount == 0, TaskIDs: taskIDs, HeldCount: len(heldItems),
	}
	if parent := stringOf(section, "parent"); parent != "" {
		view.ParentID, view.HasParentID = parent, true
	}
	if body := stringOf(section, "body"); body != "" {
		view.Body, view.HasBody = body, true
	}
	if hasNext {
		view.NextDate, view.HasNextDate = nextValue.Date, true
		view.NextTime, view.HasNextTime = q.APITimeFor(nextValue, true)
		view.NextAt = q.temporalBoundary(nextItem, nextValue).UTC()
	}
	if state := stringOf(section, "state"); state != "" {
		view.State = state
		if closed := stringOf(section, "closed"); closed != "" {
			view.Closed = closed
			view.HasClosed = true
		}
	}
	// A closed project is never stuck: no open NEXT is the point of a
	// commitment that is over.
	if view.HasClosed {
		view.Stuck = false
	}
	// An area is an ongoing responsibility, never stuck: its projects carry
	// their own next actions, and its loose tasks need none (design v2).
	if kind == "area" {
		view.Stuck = false
	}
	return view
}

// temporalBoundary is the instant a dated item's stamp names: a deadline stops
// being on time at its boundary, an available-from date opens at its release.
func (q *Queries) temporalBoundary(item store.Item, value temporal.Value) time.Time {
	if _, hasDeadline := q.DeadlineValue(item); hasDeadline {
		if boundary, err := q.dueBoundary(value); err == nil {
			return boundary
		}
		return time.Time{}
	}
	instant, err := value.ReleaseInstant(q.context)
	if err != nil {
		return time.Time{}
	}
	return instant
}

func sortProjects(views []ProjectView) []ProjectView {
	sorted := append([]ProjectView{}, views...)
	rank := func(kind string) int {
		if kind == "project" {
			return 0
		}
		return 1
	}
	sort.SliceStable(sorted, func(left, right int) bool {
		leftView, rightView := sorted[left], sorted[right]
		if rank(leftView.Kind) != rank(rightView.Kind) {
			return rank(leftView.Kind) < rank(rightView.Kind)
		}
		// Closed projects sort after open ones. A dormant tail keeps meaning "an
		// open project with nothing live under it", so closed rows never join it.
		if leftView.HasClosed != rightView.HasClosed {
			return !leftView.HasClosed
		}
		if leftView.HasNextDate != rightView.HasNextDate {
			return leftView.HasNextDate
		}
		if leftView.HasNextDate && !leftView.NextDate.Equal(rightView.NextDate) {
			return leftView.NextDate.Before(rightView.NextDate)
		}
		return leftView.Title < rightView.Title
	})
	return sorted
}

// SectionEmpty reports whether nothing at all, task or section, has the
// section as its parent: the only kind of section that may be removed.
func (q *Queries) SectionEmpty(id string) bool {
	for _, parsed := range q.snapshot.LiveRecords() {
		if stringOf(parsed, "parent") == id {
			return false
		}
	}
	return true
}

// ProjectList is every project and area, closed ones included, in the order
// the caller asked for: the review order (projects, then areas with open
// work, soonest first) or the file order a person chose (see
// ProjectsInFileOrder).
func (q *Queries) ProjectList(fileOrder bool) []ProjectView {
	if fileOrder {
		return q.ProjectsInFileOrder()
	}
	return q.ProjectsIncluding(true)
}

// FilterClosed keeps open views ("exclude"), every view ("include"), or only
// closed ones ("only").
func FilterClosed(views []ProjectView, closed string) []ProjectView {
	kept := []ProjectView{}
	for _, view := range views {
		if closed == "include" || (closed == "only") == view.HasClosed {
			kept = append(kept, view)
		}
	}
	return kept
}

// kindOfID is the classifier's kind for a live section id, or "".
func (q *Queries) kindOfID(id string) string {
	if q.sectionKinds == nil {
		q.sectionKinds = outline.Kinds(q.liveSections())
	}
	return q.sectionKinds[id]
}

// HoldsOpenProject reports an area holding an open project.
func (q *Queries) HoldsOpenProject(areaID string) bool {
	for _, id := range q.ProjectIDsIn(areaID) {
		for _, section := range q.liveSections() {
			if stringOf(section, "id") == id && stringOf(section, "state") == "" {
				return true
			}
		}
	}
	return false
}

// ProjectIDsIn is every live project inside a section, at any depth, in file
// order.
func (q *Queries) ProjectIDsIn(sectionID string) []string {
	parent := map[string]string{}
	for _, section := range q.liveSections() {
		parent[stringOf(section, "id")] = stringOf(section, "parent")
	}
	ids := []string{}
	for _, section := range q.liveSections() {
		id := stringOf(section, "id")
		if id == sectionID || q.kindOfID(id) != outline.Project {
			continue
		}
		for up, hops := parent[id], 0; up != "" && hops < 256; up, hops = parent[up], hops+1 {
			if up == sectionID {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids
}

// ReviewOwner is the section a node is reviewed under: its nearest enclosing
// project, else the top-level section it sits in (an area, the Inbox, a saved
// list, the Projects heading). Review ownership is disjoint: a task in an
// area's project belongs to that project, never also to the area. Nil when the
// node sits under no section.
func (q *Queries) ReviewOwner(node *Node) *Node {
	var top *Node
	for current := node.Parent; current != nil; current = current.Parent {
		if !current.Section() {
			continue
		}
		if q.kindOfID(current.ID) == outline.Project {
			return current
		}
		top = current
	}
	return top
}
