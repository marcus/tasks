package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/marcus/tasks/internal/checklist"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/links"
	sections "github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/recur"
)

// Library is the part of the store a plan is made against: both files'
// records and the revision of the bytes they were parsed from.
type Library struct {
	Live     []record.Record
	Archive  []record.Record
	Revision string
}

// Place is one destination heading. ID is nil, and Exists false, when the
// heading is not in the library yet; applying the import creates it.
type Place struct {
	ID     *string `json:"id"`
	Title  string  `json:"title"`
	Exists bool    `json:"exists"`
}

// Destination says where things land. With the default destination tasks go
// to Inbox and source lists become projects under Projects; with a chosen
// section both are that section.
type Destination struct {
	Default  bool  `json:"default"`
	Tasks    Place `json:"tasks"`
	Projects Place `json:"projects"`
}

// Counts are the totals a person reads before deciding.
type Counts struct {
	Items     int `json:"items"`
	Tasks     int `json:"tasks"`
	Projects  int `json:"projects"`
	Completed int `json:"completed"`
	// Duplicates is every likely duplicate: DuplicateTasks plus
	// DuplicateProjects, and also DuplicatesInLibrary plus DuplicatesInFile.
	// A project that matches an existing one is counted because it is not
	// created; its tasks are counted for themselves.
	Duplicates          int `json:"duplicates"`
	DuplicateTasks      int `json:"duplicate_tasks"`
	DuplicateProjects   int `json:"duplicate_projects"`
	DuplicatesInLibrary int `json:"duplicates_in_library"`
	DuplicatesInFile    int `json:"duplicates_in_file"`
	// UntitledSkipped is how many items of the file are not in the proposal
	// because they had nothing in them: no title and nothing else. An item
	// that only lacks a title is imported as "Untitled" and is not counted.
	UntitledSkipped int `json:"untitled_skipped"`
	ItemsWithLosses int `json:"items_with_losses"`
	Losses          int `json:"losses"`
	Warnings        int `json:"warnings"`
	// WillCreate is how many records applying the previewed selection
	// creates, carried parents included. With no selection that is every
	// item, completed ones included, duplicates skipped.
	WillCreate int `json:"will_create"`
	// WillCarry is how many of those are parents that were not chosen
	// themselves and are created only to hold a chosen item.
	WillCarry int `json:"will_carry"`
	// WillDetach is how many items would be filed away from their parent
	// in the source, which only happens when the selection asks for it.
	WillDetach int `json:"will_detach"`
	// WillFill is how many containers an earlier import brought along with
	// their titles only are given the rest of their item by this one. They
	// are changed, not created, and are not part of WillCreate.
	WillFill int `json:"will_fill"`
	// WillShowInInbox is how many of the tasks the apply writes (created,
	// carried or filled in) are in the state INBOX afterwards.
	// WillShowByDate is how many are open and have a start date or a
	// deadline. A task filed in the Inbox with a date is TODO, not INBOX:
	// it shows by its date, not among the unprocessed items.
	WillShowInInbox int `json:"will_show_in_inbox"`
	WillShowByDate  int `json:"will_show_by_date"`
}

// Duplicate says what an item is a likely copy of: a task already in the
// library, or an earlier item in the same file.
//
// Container is set when the matched task is a container an earlier import
// brought along with its title only, and it is no longer filled in because of
// what was done with it since: "closed", "archived", or "unavailable" when it
// or something above it is closed, proposed, or part of a chain or a flow.
// Such an item is a duplicate like any other, and its own fields stay out.
type Duplicate struct {
	Of         string  `json:"of"`
	Reason     string  `json:"reason"`
	MatchedID  *string `json:"matched_id"`
	MatchedIn  *string `json:"matched_in"`
	MatchedRef *string `json:"matched_ref"`
	Container  *string `json:"container"`
}

// The reasons a container that was brought along is not filled in.
const (
	ContainerClosed      = "closed"
	ContainerArchived    = "archived"
	ContainerUnavailable = "unavailable"
)

// Fill says that an item is the rest of a container the library already
// holds: a parent an earlier import brought along, open and with its title
// only, to hold what was chosen then. Importing the item itself fills the
// container in instead of creating a second task.
//
// Sets names the fields the container is given, by their names on an item:
// state, priority, tags, scheduled, deadline, recurrence, links, notes. Kept
// names the fields the file has a value for that are not applied, because
// the container was given one of its own since it was brought along (title
// among them, when the task was renamed); each is also one of the item's
// losses, with the file's value and the reason.
type Fill struct {
	ID   string   `json:"id"`
	Sets []string `json:"sets"`
	Kept []string `json:"kept"`
}

// RecurrenceView is a repeat as the source wrote it, as Tasks stores it, and
// the next dates the engine itself rolls it to.
//
// A repeat counted from completion has no dates of its own: FromCompletion
// is true and NextAssumption says what the dates in Next take for granted.
type RecurrenceView struct {
	Source         string   `json:"source"`
	Rule           string   `json:"rule"`
	Anchor         string   `json:"recur_anchor,omitempty"`
	Description    string   `json:"description"`
	Next           []string `json:"next"`
	FromCompletion bool     `json:"from_completion"`
	NextAssumption *string  `json:"next_assumption"`
}

// NextAssumesOnTime is what the next dates of a repeat counted from
// completion take for granted.
const NextAssumesOnTime = "these dates assume the task is completed on the day each one comes due, the first of them today; completing it earlier or later moves every date after it"

// Item is one task or project the import would create.
type Item struct {
	Ref        string             `json:"ref"`
	ParentRef  *string            `json:"parent_ref"`
	Kind       string             `json:"kind"`
	Title      string             `json:"title"`
	State      *string            `json:"state"`
	Priority   *string            `json:"priority"`
	Tags       []string           `json:"tags"`
	Scheduled  *When              `json:"scheduled"`
	Deadline   *When              `json:"deadline"`
	Recurrence *RecurrenceView    `json:"recurrence"`
	Notes      string             `json:"notes"`
	Links      []links.FormalLink `json:"links"`
	// Checklist is the task's own checklist (ADR 0018), absent when empty.
	Checklist json.RawMessage `json:"checklist,omitempty"`
	Completed bool            `json:"completed"`
	Closed    *string         `json:"closed"`
	SourceID  *string         `json:"source_id"`
	Line      int             `json:"line"`
	Depth     int             `json:"depth"`
	Losses    []Loss          `json:"losses"`
	Warnings  []Warning       `json:"warnings"`
	Duplicate *Duplicate      `json:"duplicate"`
	// Fills is set when the item is the rest of a container an earlier
	// import brought along. It does not depend on the selection; whether the
	// container is filled in does, and the outcome says.
	Fills *Fill `json:"fills"`
	// Outcome is what applying the previewed selection does with the item.
	Outcome Outcome `json:"outcome"`
}

// The four things an apply does with a proposal item.
const (
	ActionCreate = "create"
	ActionCarry  = "carry"
	ActionFill   = "fill"
	ActionSkip   = "skip"
)

// Outcome is what applying a selection does with one item, and where the
// item lands. It is worked out by the same code that applies the import, so
// a preview states the placement a person would otherwise only find after.
//
// Action is "create", "skip", "carry" or "fill". Carry: the item was not
// chosen itself (or is finished and finished items are excluded, or is a
// duplicate) but holds an item that is being imported, so it is created as an
// open container with its title only. Fill: the library already holds such a
// container for this item, and the fields the item names under Fills are set
// on it; nothing is created. Reason says why a skipped or carried item is
// not imported as itself. Under is where a created or carried item is filed.
// Detached is true when that is not under its parent in the source, nor
// under what that parent stands for in the library.
//
// State is the state the task has once the import is applied. It is the
// item's own state for a created task, the open state a carried container is
// created in, and what a filled container ends in; it is nil for a project
// and for a skipped item. A carried item's own state, dates, priority, tags,
// notes and repeat are not written, whatever the item shows.
type Outcome struct {
	Action   string  `json:"action"`
	Reason   *string `json:"reason"`
	Under    *Under  `json:"under"`
	Detached bool    `json:"detached"`
	State    *string `json:"state"`
	// Dated is true when the task is open and has a start date or a
	// deadline once the selection is applied.
	Dated bool `json:"dated"`
}

// Under is what a created item is filed under: another item of the proposal
// ("item", with its ref), a record already in the library ("existing", with
// its id) or a destination heading the import creates ("heading").
type Under struct {
	Kind  string  `json:"kind"`
	Ref   *string `json:"ref"`
	ID    *string `json:"id"`
	Title string  `json:"title"`
}

// LossSummary is every loss of one field counted together. Reasons lists
// each distinct reason the field was lost for, with its own count and an
// example, in the order the file gave them.
type LossSummary struct {
	Field   string       `json:"field"`
	Kind    string       `json:"kind"`
	Count   int          `json:"count"`
	Reasons []LossReason `json:"reasons"`
}

// LossReason is one reason a field was lost and how often. Code is the
// reason's stable name; two sentences may share one when they differ only in
// what they quote.
type LossReason struct {
	Code    string `json:"code"`
	Reason  string `json:"reason"`
	Count   int    `json:"count"`
	Example string `json:"example"`
}

// SelectionView is the selection a proposal's outcomes describe, with its
// defaults spelled out. Refs is nil when every item is chosen.
type SelectionView struct {
	Refs       []string `json:"refs"`
	Duplicates string   `json:"duplicates"`
	Completed  string   `json:"completed"`
	Ancestors  string   `json:"ancestors"`
}

// Limits are the refusals a caller can state before choosing a file.
type Limits struct {
	MaxBytes int `json:"max_bytes"`
	MaxItems int `json:"max_items"`
	MaxDepth int `json:"max_depth"`
}

// Proposal is the whole preview: what would be created, what would be lost,
// what looks like a duplicate, and the token that binds it.
type Proposal struct {
	Token          string          `json:"token"`
	Format         string          `json:"format"`
	FormatDetected bool            `json:"format_detected"`
	Destination    Destination     `json:"destination"`
	Selection      SelectionView   `json:"selection"`
	Counts         Counts          `json:"counts"`
	Limits         Limits          `json:"limits"`
	Mapping        []MappingNote   `json:"mapping"`
	Columns        []ColumnMapping `json:"columns"`
	Items          []Item          `json:"items"`
	Losses         []LossSummary   `json:"losses"`
	FileLosses     []Loss          `json:"file_losses"`
	Warnings       []Warning       `json:"warnings"`
}

// entry is one node placed against the library.
type entry struct {
	node   *node
	ref    string
	parent *entry
	index  int
	// host is the live record this item duplicates AND can take children:
	// a skipped duplicate's new children are filed under it.
	host string
	// twin is the earlier item in the file this one repeats.
	twin      *entry
	duplicate bool
	// fill is the container this item is the rest of, and what filling it in
	// writes.
	fill      *fill
	sourceKey string
	depth     int
}

// Plan is a proposal plus what Build needs to turn it into records.
type Plan struct {
	// rootAllowed: areas and unfiled tasks go to the library root (only when
	// the import has no chosen destination).
	rootAllowed bool
	Proposal    Proposal
	entries     []*entry
	env         Environment
	format      string
	tasks       string // id of the tasks destination, "" when it must be created
	projects    string
	inbox       bool // the tasks destination is the Inbox
}

// The source line of a task, and the line a project that was brought along
// carries. A task's line ends "as a container, with its title only" while the
// task is a parent an import brought along and nothing has filled it in; the
// line of every other imported task, and every line written before containers
// were marked, has no such ending and reads as it always did.
var (
	sectionID       = regexp.MustCompile(`\A[0-9a-f]{8}\z`)
	sourceMarker    = regexp.MustCompile(`\AImported \[\d{4}-\d{2}-\d{2}\] from [a-z]+ \(source ([0-9a-f]{16})\)(` + containerEnding + `)?\.\z`)
	containerMarker = regexp.MustCompile(`\AImported \[\d{4}-\d{2}-\d{2}\] from ([a-z]+)` + containerEnding + `\.\z`)
)

const containerEnding = " as a container, with its title only"

// importedFrom reads the format a task was imported from and its source key.
var importedFrom = regexp.MustCompile(`\AImported \[\d{4}-\d{2}-\d{2}\] from ([a-z]+) \(source ([0-9a-f]{16})\)`)

// distinctOccurrence says a finished item with its own source id is not a
// copy of a same-titled task an earlier import of the same format brought
// in under another id: the source told them apart. A repeating to-do leaves
// one finished occurrence per day in a log (Things' Logbook), so importing
// more of that log later must not take each older one for the newest.
// Open items keep the title rule. A matching source id was checked first.
func distinctOccurrence(item *node, format string, existing record.Record) bool {
	if item.project || item.nativeID == "" || !(item.completed || item.cancelled) || existing.String("type") != "task" {
		return false
	}
	first, _, _ := strings.Cut(existing.String("body"), "\n")
	match := importedFrom.FindStringSubmatch(first)
	return match != nil && match[1] == format
}

// normalTitle is the form two titles are compared in: case-folded, trimmed,
// with runs of whitespace as one space and without the characters that
// cannot be seen.
func normalTitle(title string) string {
	return strings.ToLower(oneLine(matchable(title)))
}

func hashKey(parts ...string) string {
	digest := sha256.New()
	for index, part := range parts {
		if index > 0 {
			digest.Write([]byte{0})
		}
		io.WriteString(digest, part)
	}
	return hex.EncodeToString(digest.Sum(nil)[:8])
}

func closedRecord(row record.Record) bool {
	state := row.String("state")
	return row.Truthy("closed") || state == "DONE" || state == "CANCELLED"
}

// sourceMatch is the task a source key was found on.
type sourceMatch struct {
	id, file string
	// container is true while the task is a parent an import brought along
	// and nothing has filled it in.
	container bool
}

// library is the indexed view of the live and archived records.
type library struct {
	byID     map[string]record.Record
	children map[string]map[string]string // parent id → kind + normalized title → id
	sources  map[string]sourceMatch       // source key → the task that carries it
	// namespace is the one title namespace projects and areas share:
	// normalized title → the open live project or area.
	namespace map[string]string
}

// projectContainer is the format a live project was brought along from, or ""
// when the project is not a container waiting to be filled in.
func projectContainer(row record.Record) string {
	if row.String("type") != "section" {
		return ""
	}
	first, _, _ := strings.Cut(row.String("body"), "\n")
	if match := containerMarker.FindStringSubmatch(first); match != nil {
		return match[1]
	}
	return ""
}

func indexLibrary(source Library) *library {
	index := &library{byID: map[string]record.Record{}, children: map[string]map[string]string{}, sources: map[string]sourceMatch{},
		namespace: map[string]string{}}
	kinds, rootID := sections.Kinds(source.Live), sections.RootID(source.Live)
	for _, row := range source.Live {
		id := row.String("id")
		// A closed one is not reused: a finished project stays finished, and
		// a reimport of its name starts a fresh one (an accepted exception to
		// the one namespace; tasks project create still refuses it).
		if row.String("type") != "section" || id == rootID || closedRecord(row) ||
			(row.Truthy("parent") && kinds[id] != sections.Project) {
			continue
		}
		if _, seen := index.namespace[normalTitle(row.String("title"))]; !seen {
			index.namespace[normalTitle(row.String("title"))] = id
		}
	}
	scan := func(rows []record.Record, file string) {
		for _, row := range rows {
			if row.String("type") != "task" {
				continue
			}
			// The identifier is the first line of the notes, where an import
			// writes it. A later line is text: notes brought in from a file
			// may quote one, and it must not claim another source's items.
			first, _, _ := strings.Cut(row.String("body"), "\n")
			if match := sourceMarker.FindStringSubmatch(first); match != nil {
				if _, seen := index.sources[match[1]]; !seen {
					index.sources[match[1]] = sourceMatch{id: row.String("id"), file: file, container: match[2] != ""}
				}
			}
		}
	}
	for _, row := range source.Live {
		id, kind := row.String("id"), row.String("type")
		if id == "" || (kind != "task" && kind != "section") {
			continue
		}
		index.byID[id] = row
		if kind == "section" && closedRecord(row) {
			continue
		}
		parent := row.String("parent")
		if index.children[parent] == nil {
			index.children[parent] = map[string]string{}
		}
		key := kind + "\x00" + normalTitle(row.String("title"))
		if _, seen := index.children[parent][key]; !seen {
			index.children[parent][key] = id
		}
	}
	scan(source.Live, "live")
	scan(source.Archive, "archive")
	return index
}

// hosts reports whether new work may be filed under a live record: it and
// every ancestor must be open, accepted and free of a chain or a flow, which
// need a leaf task.
func (l *library) hosts(id string) bool {
	for hops := 0; id != "" && hops < 1000; hops++ {
		row, found := l.byID[id]
		if !found {
			return false
		}
		if closedRecord(row) || row.String("state") == "PROPOSED" || row.Has("chain") || row.Has("flow") || row.Has("weather_hold") {
			return false
		}
		id = row.String("parent")
	}
	return true
}

// taskDepth counts the task records on a live record's parent chain, itself
// included. Sections do not count.
func (l *library) taskDepth(id string) int {
	depth := 0
	for hops := 0; id != "" && hops < 1000; hops++ {
		row, found := l.byID[id]
		if !found {
			break
		}
		if row.String("type") == "task" {
			depth++
		}
		id = row.String("parent")
	}
	return depth
}

func (l *library) topSection(title string) string {
	return l.children[""]["section\x00"+normalTitle(title)]
}

// Preview reads the source and places it against the library with every item
// chosen. It writes nothing and mints nothing; the token it returns is what
// an apply is checked against.
func Preview(source []byte, options Options, env Environment, lib Library) (*Plan, *Refusal) {
	read, refusal := Read(source, options, env)
	if refusal != nil {
		return nil, refusal
	}
	return read.Plan(lib, Selection{})
}

// Plan places a source that has been read against the library, and says what
// applying the given selection would do with every item. The token does not
// depend on the selection: one proposal may be applied with any choice of
// its items.
func (s *Source) Plan(lib Library, selection Selection) (*Plan, *Refusal) {
	doc, detected, options, env := s.doc, s.detected, s.options, s.env
	index := indexLibrary(lib)
	plan := &Plan{env: env, format: doc.format}
	destination := Destination{Default: options.Into == ""}
	place := func(id, title string) Place {
		if id == "" {
			return Place{Title: title}
		}
		return Place{ID: &id, Title: index.byID[id].String("title"), Exists: true}
	}
	destinationKey := "default"
	plan.rootAllowed = options.Into == ""
	if options.Into == "" {
		plan.tasks, plan.projects = index.topSection("Inbox"), index.topSection("Projects")
		destination.Tasks, destination.Projects = place(plan.tasks, "Inbox"), place(plan.projects, "Projects")
		plan.inbox = true
	} else {
		row, found := index.byID[options.Into]
		switch {
		case !sectionID.MatchString(options.Into) || !found || row.String("type") != "section":
			return nil, refuse(RefusalUnknownDestination, "the destination is not a project or section in this library")
		case !index.hosts(options.Into):
			return nil, refuse(RefusalUnknownDestination, "the destination is closed; reopen it or choose another")
		}
		// An explicit kind is kept or refused, never changed: an area belongs
		// at the top level, and a project needs an area or the Projects
		// heading to be a project in.
		explicitArea, explicitProject := false, false
		for _, item := range doc.roots {
			explicitArea = explicitArea || item.area
			explicitProject = explicitProject || item.explicitProject
		}
		if explicitArea {
			return nil, refuse(RefusalUnknownDestination, "the file has areas, and an area belongs at the top level; import it without a destination")
		}
		if explicitProject && !row.Truthy("parent") {
			if kind := sections.TopKind(row, sections.RootID(lib.Live)); kind != sections.Area && kind != sections.ProjectsRoot {
				return nil, refuse(RefusalUnknownDestination, "the file has projects, and a project goes in an area or under Projects; choose one of those as the destination")
			}
		} else if explicitProject {
			return nil, refuse(RefusalUnknownDestination, "the file has projects, and a project goes in an area or under Projects; choose one of those as the destination")
		}
		plan.tasks, plan.projects = options.Into, options.Into
		destination.Tasks, destination.Projects = place(options.Into, ""), place(options.Into, "")
		plan.inbox = row.String("parent") == "" && normalTitle(row.String("title")) == "inbox"
		destinationKey = options.Into
	}

	proposal := Proposal{
		Format: doc.format, FormatDetected: detected, Destination: destination,
		Limits:  Limits{MaxBytes: MaxSourceBytes, MaxItems: MaxItems, MaxDepth: env.MaxDepth},
		Mapping: doc.mapping, Columns: doc.columns, Items: []Item{},
		Losses: []LossSummary{}, FileLosses: doc.losses, Warnings: doc.warnings,
	}
	if proposal.Mapping == nil {
		proposal.Mapping = []MappingNote{}
	}
	if proposal.Columns == nil {
		proposal.Columns = []ColumnMapping{}
	}
	if proposal.FileLosses == nil {
		proposal.FileLosses = []Loss{}
	}
	if proposal.Warnings == nil {
		proposal.Warnings = []Warning{}
	}

	// A project the file puts at its top level lands in plan.projects, which
	// is in the title namespace when it is the Projects heading (made or
	// found) or an area.
	projectsJoinNamespace := plan.projects == ""
	if row, found := index.byID[plan.projects]; found && !row.Truthy("parent") {
		kind := sections.TopKind(row, sections.RootID(lib.Live))
		projectsJoinNamespace = kind == sections.Area || kind == sections.ProjectsRoot
	}
	newNames := map[string]*entry{} // a namespace title the file creates → its first item
	nativeSeen := map[string]*entry{}
	// filling is the item that fills each container. A second item of the
	// file that matches the same one repeats the first.
	filling := map[string]*entry{}
	siblings := map[*entry]map[string]*entry{}
	occurrences := map[string]int{}
	var refusalFound *Refusal
	var walk func(nodes []*node, parent *entry, path []string, depth int)
	walk = func(nodes []*node, parent *entry, path []string, depth int) {
		for _, item := range nodes {
			if refusalFound != nil {
				return
			}
			current := &entry{node: item, parent: parent, index: len(plan.entries), ref: strconv.Itoa(len(plan.entries) + 1)}
			plan.entries = append(plan.entries, current)
			kind := "task"
			taskDepth := depth
			if item.project {
				kind = "project"
			} else {
				taskDepth = depth + 1
				if taskDepth > 1 && taskDepth > env.MaxDepth {
					refusalFound = tooDeep(item, taskDepth, env.MaxDepth)
					return
				}
			}
			current.depth = taskDepth
			title := normalTitle(item.title)
			here := append(append([]string{}, path...), title)
			view := plan.view(current, kind)

			// Areas and unfiled tasks go to the library root, but only when
			// the import has no chosen destination; with --into they go there.
			rooted := parent == nil && (item.area || item.unfiled) && plan.rootAllowed
			// The library parent this item would sit under, when its own
			// parent already exists there.
			under, known := "", true
			switch {
			case parent != nil:
				under, known = parent.host, parent.host != ""
			case rooted:
				// Areas and unfiled tasks sit at the library root, so a
				// namesake there is the one they join or duplicate.
				under, known = "", true
			case item.project:
				under, known = plan.projects, plan.projects != ""
			default:
				under, known = plan.tasks, plan.tasks != ""
			}
			recordKind := "task"
			if item.project {
				recordKind = "section"
			}
			key := recordKind + "\x00" + title
			// An area and a project of one name are two things: they land in
			// different places (the root and Projects).
			siblingKey := key
			if rooted {
				siblingKey = "root\x00" + key
			}
			// Siblings are the items under one project, and a project that
			// repeats an earlier one of the file is that project: what is
			// under either is under the same one.
			family := parent
			for family != nil && family.twin != nil {
				family = family.twin
			}

			if !item.project {
				if item.nativeID != "" {
					current.sourceKey = hashKey(doc.format, "id", item.nativeID)
				} else {
					// The trail is kept as its digest: a title may be as long
					// as the file, and the trail repeats every title above it.
					// A root task is keyed by the root, so it never matches an
					// Inbox namesake from an earlier import; every other key
					// is exactly what it was.
					dk := destinationKey
					trail := hashKey(here...)
					if rooted {
						dk = "root"
						trail = hashKey(append([]string{dk}, here...)...)
					}
					occurrences[trail]++
					current.sourceKey = hashKey(append([]string{doc.format, "path", dk}, append(here, strconv.Itoa(occurrences[trail]))...)...)
				}
				sourceID := doc.format + ":" + current.sourceKey
				view.SourceID = &sourceID
			}

			live, archive := "live", "archive"
			switch {
			case !item.project && index.sources[current.sourceKey].id != "":
				match := index.sources[current.sourceKey]
				id := match.id
				in := &live
				if match.file == "archive" {
					in = &archive
				} else if index.hosts(id) {
					current.host = id
				}
				switch {
				case match.container && current.host != "" && filling[id] != nil:
					current.twin = filling[id]
					view.Duplicate = &Duplicate{Of: "file", Reason: "source_id", MatchedRef: &current.twin.ref}
				case match.container && current.host != "":
					// A container is a placeholder the importer made. The
					// item is the rest of it, not a copy of it.
					current.fill = plan.fillTask(current, index.byID[id])
					filling[id] = current
				default:
					view.Duplicate = &Duplicate{Of: "library", Reason: "source_id", MatchedID: &id, MatchedIn: in}
					if match.container {
						// The person has closed it, archived it or put it
						// out of use since. It is theirs now.
						why := ContainerUnavailable
						switch {
						case match.file == "archive":
							why = ContainerArchived
						case closedRecord(index.byID[id]):
							why = ContainerClosed
						}
						view.Duplicate.Container = &why
					}
				}
			case known && index.children[under][key] != "" && !distinctOccurrence(item, doc.format, index.byID[index.children[under][key]]):
				id := index.children[under][key]
				if index.hosts(id) {
					current.host = id
				}
				switch {
				case item.project && current.host != "" && projectContainer(index.byID[id]) == doc.format && filling[id] != nil:
					current.twin = filling[id]
					view.Duplicate = &Duplicate{Of: "file", Reason: "title", MatchedRef: &current.twin.ref}
				case item.project && current.host != "" && projectContainer(index.byID[id]) == doc.format:
					current.fill = plan.fillProject(current, index.byID[id])
					filling[id] = current
				default:
					view.Duplicate = &Duplicate{Of: "library", Reason: "title", MatchedID: &id, MatchedIn: &live}
				}
			case joinsNamespace(item, parent, rooted, projectsJoinNamespace) && index.namespace[title] != "" &&
				(parent == nil || !parent.duplicate || parent.host == ""):
				// One title namespace: a project or area of this name
				// anywhere (in another area, under Projects, closed) is this
				// one, and takes what the file has under it.
				id := index.namespace[title]
				if index.hosts(id) {
					current.host = id
				}
				view.Duplicate = &Duplicate{Of: "library", Reason: "title", MatchedID: &id, MatchedIn: &live}
			case !item.project && item.nativeID != "" && nativeSeen[item.nativeID] != nil:
				current.twin = nativeSeen[item.nativeID]
				current.host = current.twin.host
				view.Duplicate = &Duplicate{Of: "file", Reason: "source_id", MatchedRef: &current.twin.ref}
			case item.project && siblings[family][siblingKey] != nil:
				// Two projects of one name under one parent are one project.
				// Two tasks of one title are usually two tasks, so a task
				// is a copy only of a library task or of its own source id.
				current.twin = siblings[family][siblingKey]
				current.host = current.twin.host
				view.Duplicate = &Duplicate{Of: "file", Reason: "title", MatchedRef: &current.twin.ref}
			}
			current.duplicate = view.Duplicate != nil
			if !current.duplicate && joinsNamespace(item, parent, rooted, projectsJoinNamespace) {
				if first := newNames[title]; first != nil {
					refusalFound = refuse(RefusalMalformed, "the file has two projects or areas named %q (items %s and %s); project and area names are unique, so rename one in the source",
						strings.TrimSpace(item.title), first.ref, current.ref)
					return
				}
				newNames[title] = current
			}
			if current.fill != nil {
				view.Fills = &Fill{ID: current.fill.id, Sets: current.fill.sets, Kept: current.fill.kept}
				// What the file has and the container keeps its own value for
				// is a loss of this item like any other.
				view.Losses = append(append([]Loss{}, view.Losses...), current.fill.losses...)
			}
			if !item.project && item.nativeID != "" && nativeSeen[item.nativeID] == nil {
				nativeSeen[item.nativeID] = current
			}
			if siblings[family] == nil {
				siblings[family] = map[string]*entry{}
			}
			if siblings[family][siblingKey] == nil {
				siblings[family][siblingKey] = current
			}
			proposal.Items = append(proposal.Items, view)
			walk(item.children, current, here, taskDepth)
		}
	}
	walk(doc.roots, nil, nil, 0)
	if refusalFound != nil {
		return nil, refusalFound
	}

	summaries := map[string]int{}
	reasons := map[string]int{}
	count := func(loss Loss) {
		key := loss.Field + "\x00" + loss.Kind
		position, seen := summaries[key]
		if !seen {
			position = len(proposal.Losses)
			summaries[key] = position
			proposal.Losses = append(proposal.Losses, LossSummary{Field: loss.Field, Kind: loss.Kind, Reasons: []LossReason{}})
		}
		summary := &proposal.Losses[position]
		summary.Count++
		slot, seen := reasons[key+"\x00"+loss.Reason]
		if !seen {
			slot = len(summary.Reasons)
			reasons[key+"\x00"+loss.Reason] = slot
			summary.Reasons = append(summary.Reasons, LossReason{Code: loss.Code, Reason: loss.Reason, Example: loss.Value})
		}
		summary.Reasons[slot].Count++
		proposal.Counts.Losses++
	}
	for _, loss := range proposal.FileLosses {
		count(loss)
	}
	proposal.Counts.Warnings = len(proposal.Warnings)
	proposal.Counts.UntitledSkipped = doc.empty
	for _, item := range proposal.Items {
		proposal.Counts.Items++
		if item.Kind == "project" {
			proposal.Counts.Projects++
		} else {
			proposal.Counts.Tasks++
		}
		if item.Completed {
			proposal.Counts.Completed++
		}
		if item.Duplicate != nil {
			proposal.Counts.Duplicates++
			if item.Kind == "project" {
				proposal.Counts.DuplicateProjects++
			} else {
				proposal.Counts.DuplicateTasks++
			}
			if item.Duplicate.Of == "library" {
				proposal.Counts.DuplicatesInLibrary++
			} else {
				proposal.Counts.DuplicatesInFile++
			}
		}
		if len(item.Losses) > 0 {
			proposal.Counts.ItemsWithLosses++
		}
		for _, loss := range item.Losses {
			count(loss)
		}
		proposal.Counts.Warnings += len(item.Warnings)
	}
	proposal.Token = s.Token(lib.Revision)
	plan.Proposal = proposal

	// The selection is built once, dry, by the code that applies it. A
	// nesting problem that only appears after merging into existing tasks
	// therefore refuses the preview too, and the proposal states for every
	// item what an apply does with it and where it lands.
	counter := 0
	dry, refusal := plan.Build(selection, lib.Live, func() string {
		counter++
		return "new" + strconv.Itoa(counter)
	})
	if refusal != nil {
		return nil, refusal
	}
	plan.Proposal.Selection = selection.view()
	plan.Proposal.Counts.WillCreate = len(dry.Created)
	position := map[string]int{}
	for index, current := range plan.entries {
		position[current.ref] = index
	}
	headings := map[string]string{}
	for _, made := range dry.Headings {
		headings[made.ID] = made.Title
	}
	for _, skipped := range dry.Skipped {
		reason := skipped.Reason
		plan.Proposal.Items[position[skipped.Ref]].Outcome = Outcome{Action: ActionSkip, Reason: &reason}
	}
	plan.Proposal.Counts.WillFill = len(dry.Filled)
	for _, filled := range dry.Filled {
		current := plan.entries[position[filled.Ref]]
		outcome := Outcome{Action: ActionFill}
		if !current.node.project {
			state := current.fill.row.String("state")
			outcome.State = &state
			outcome.Dated = openState(state) && (current.fill.row.Truthy("scheduled") || current.fill.row.Truthy("deadline"))
			plan.shows(outcome)
		}
		plan.Proposal.Items[position[filled.Ref]].Outcome = outcome
	}
	for _, created := range dry.Created {
		current := plan.entries[position[created.Ref]]
		outcome := Outcome{Action: ActionCreate, Detached: created.Detached}
		if !current.node.project {
			state := plan.state(current)
			if created.Carried {
				state = plan.containerState(current)
			}
			outcome.State = &state
			outcome.Dated = !created.Carried && openState(state) && (current.node.start != nil || current.node.due != nil)
			plan.shows(outcome)
		}
		if created.Carried {
			outcome.Action = ActionCarry
			reason := created.CarriedFor
			outcome.Reason = &reason
			plan.Proposal.Counts.WillCarry++
		}
		if created.Detached {
			plan.Proposal.Counts.WillDetach++
		}
		under := &Under{}
		switch {
		case created.ParentID == "":
			under = nil // the library root
		case created.ParentRef != nil:
			under.Kind, under.Ref = "item", created.ParentRef
			under.Title = plan.Proposal.Items[position[*created.ParentRef]].Title
		case headings[created.ParentID] != "":
			under.Kind, under.Title = "heading", headings[created.ParentID]
		default:
			id := created.ParentID
			under.Kind, under.ID, under.Title = "existing", &id, index.byID[id].String("title")
		}
		outcome.Under = under
		plan.Proposal.Items[position[created.Ref]].Outcome = outcome
	}
	return plan, nil
}

// view is the item as the proposal shows it.
func (p *Plan) view(current *entry, kind string) Item {
	item := current.node
	view := Item{
		Ref: current.ref, Kind: kind, Title: item.title, Tags: item.effectiveTags(), Notes: strings.Join(item.notes, "\n"),
		Links: item.links, Checklist: checklist.Encode(item.checklist), Line: item.line, Depth: current.depth, Losses: item.losses, Warnings: item.warnings,
	}
	if current.parent != nil {
		view.ParentRef = &current.parent.ref
	}
	if view.Tags == nil {
		view.Tags = []string{}
	}
	if view.Links == nil {
		view.Links = []links.FormalLink{}
	}
	if view.Losses == nil {
		view.Losses = []Loss{}
	}
	if view.Warnings == nil {
		view.Warnings = []Warning{}
	}
	if item.project {
		if item.completed || item.cancelled {
			state, closed := p.state(current), p.closed(item)
			view.State, view.Completed, view.Closed = &state, true, &closed
		}
		return view
	}
	state := p.state(current)
	view.State = &state
	if item.priority != "" {
		view.Priority = &item.priority
	}
	view.Scheduled, view.Deadline = item.start, item.due
	if item.completed || item.cancelled {
		view.Completed = true
		closed := p.closed(item)
		view.Closed = &closed
	}
	if item.recur != nil {
		recurrence := &RecurrenceView{Source: item.recur.source, Rule: item.recur.cookie, Anchor: item.recur.anchor, Next: item.recur.next}
		if item.recur.fromCompletion {
			assumption := NextAssumesOnTime
			recurrence.FromCompletion, recurrence.NextAssumption = true, &assumption
		}
		if human := recur.Humanize(item.recur.cookie); human != nil {
			recurrence.Description = *human
		}
		view.Recurrence = recurrence
	}
	return view
}

// state is the state an imported task takes. It depends only on the item and
// the destination, never on the selection, so apply writes what preview showed.
func (p *Plan) state(current *entry) string {
	item := current.node
	switch {
	case item.cancelled:
		return "CANCELLED"
	case item.completed:
		return "DONE"
	case p.inbox && current.parent == nil && item.start == nil && item.due == nil && !item.unfiled:
		return "INBOX"
	}
	return "TODO"
}

func openState(state string) bool { return state != "DONE" && state != "CANCELLED" }

// shows counts where a written task is found afterwards.
func (p *Plan) shows(outcome Outcome) {
	if *outcome.State == "INBOX" {
		p.Proposal.Counts.WillShowInInbox++
	}
	if outcome.Dated {
		p.Proposal.Counts.WillShowByDate++
	}
}

// containerState is the state a carried parent is created in. It is open
// whatever the source said, because it holds open work.
func (p *Plan) containerState(current *entry) string {
	if p.inbox && current.parent == nil && !current.node.unfiled {
		return "INBOX"
	}
	return "TODO"
}

func (p *Plan) closed(item *node) string {
	if item.closedOn != "" {
		return item.closedOn
	}
	return p.env.Today.ISO()
}

// joinsNamespace reports an item the import makes a project or an area in the
// one title namespace: an area at the top level, or a project (not a heading)
// at the file's top level when the project destination is in the namespace,
// or directly inside an area of the file.
func joinsNamespace(item *node, parent *entry, rooted, projectsJoinNamespace bool) bool {
	switch {
	case item.area:
		return rooted
	case !item.project || item.heading:
		return false
	case parent == nil:
		return projectsJoinNamespace
	}
	return parent.node.area
}
