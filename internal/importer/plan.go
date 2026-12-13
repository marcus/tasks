package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/links"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/temporal"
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
	Items               int `json:"items"`
	Tasks               int `json:"tasks"`
	Projects            int `json:"projects"`
	Completed           int `json:"completed"`
	Duplicates          int `json:"duplicates"`
	DuplicatesInLibrary int `json:"duplicates_in_library"`
	DuplicatesInFile    int `json:"duplicates_in_file"`
	ItemsWithLosses     int `json:"items_with_losses"`
	Losses              int `json:"losses"`
	Warnings            int `json:"warnings"`
	// WillCreate is what applying with the default selection creates: every
	// item, completed ones included, duplicates skipped.
	WillCreate int `json:"will_create"`
}

// Duplicate says what an item is a likely copy of: a task already in the
// library, or an earlier item in the same file.
type Duplicate struct {
	Of         string  `json:"of"`
	Reason     string  `json:"reason"`
	MatchedID  *string `json:"matched_id"`
	MatchedIn  *string `json:"matched_in"`
	MatchedRef *string `json:"matched_ref"`
}

// RecurrenceView is a repeat as the source wrote it, as Tasks stores it, and
// the next dates the engine itself rolls it to.
type RecurrenceView struct {
	Source      string   `json:"source"`
	Rule        string   `json:"rule"`
	Description string   `json:"description"`
	Next        []string `json:"next"`
}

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
	Completed  bool               `json:"completed"`
	Closed     *string            `json:"closed"`
	SourceID   *string            `json:"source_id"`
	Line       int                `json:"line"`
	Depth      int                `json:"depth"`
	Losses     []Loss             `json:"losses"`
	Warnings   []Warning          `json:"warnings"`
	Duplicate  *Duplicate         `json:"duplicate"`
}

// LossSummary is every loss of one field counted together, with one example.
type LossSummary struct {
	Field   string `json:"field"`
	Kind    string `json:"kind"`
	Count   int    `json:"count"`
	Reason  string `json:"reason"`
	Example string `json:"example"`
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
	sourceKey string
	depth     int
}

// Plan is a proposal plus what Build needs to turn it into records.
type Plan struct {
	Proposal Proposal
	entries  []*entry
	env      Environment
	format   string
	tasks    string // id of the tasks destination, "" when it must be created
	projects string
	inbox    bool // the tasks destination is the Inbox
}

var (
	sectionID    = regexp.MustCompile(`\A[0-9a-f]{8}\z`)
	sourceMarker = regexp.MustCompile(`\AImported \[\d{4}-\d{2}-\d{2}\] from [a-z]+ \(source ([0-9a-f]{16})\)\.\z`)
)

// normalTitle is the form two titles are compared in: case-folded, trimmed,
// with runs of whitespace as one space.
func normalTitle(title string) string {
	return strings.ToLower(strings.TrimSpace(collapseSpaces.ReplaceAllString(title, " ")))
}

func hashKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func closedRecord(row record.Record) bool {
	state := row.String("state")
	return row.Truthy("closed") || state == "DONE" || state == "CANCELLED"
}

// library is the indexed view of the live and archived records.
type library struct {
	byID     map[string]record.Record
	children map[string]map[string]string // parent id → kind + normalized title → id
	sources  map[string][2]string         // source key → id, file
}

func indexLibrary(source Library) *library {
	index := &library{byID: map[string]record.Record{}, children: map[string]map[string]string{}, sources: map[string][2]string{}}
	scan := func(rows []record.Record, file string) {
		for _, row := range rows {
			if row.String("type") != "task" {
				continue
			}
			body := row.String("body")
			if !strings.Contains(body, "Imported [") {
				continue
			}
			for _, line := range strings.Split(body, "\n") {
				if match := sourceMarker.FindStringSubmatch(line); match != nil {
					if _, seen := index.sources[match[1]]; !seen {
						index.sources[match[1]] = [2]string{row.String("id"), file}
					}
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

// Preview parses the source and places it against the library. It writes
// nothing and mints nothing; the token it returns is what Apply is checked
// against.
func Preview(source []byte, options Options, env Environment, lib Library) (*Plan, *Refusal) {
	doc, detected, refusal := parse(source, options, env)
	if refusal != nil {
		return nil, refusal
	}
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

	nativeSeen := map[string]*entry{}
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
					refusalFound = refuseAt(item.line, RefusalTooDeep,
						"\"%s\" is nested %d tasks deep and this library allows %d (max_depth). Raise the limit or flatten the file; nothing was imported.",
						item.title, taskDepth, env.MaxDepth)
					return
				}
			}
			current.depth = taskDepth
			title := normalTitle(item.title)
			here := append(append([]string{}, path...), title)
			view := plan.view(current, kind)

			// The library parent this item would sit under, when its own
			// parent already exists there.
			under, known := "", true
			switch {
			case parent != nil:
				under, known = parent.host, parent.host != ""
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

			if !item.project {
				if item.nativeID != "" {
					current.sourceKey = hashKey(doc.format, "id", item.nativeID)
				} else {
					trail := strings.Join(here, "\x00")
					occurrences[trail]++
					current.sourceKey = hashKey(doc.format, "path", destinationKey, trail, strconv.Itoa(occurrences[trail]))
				}
				sourceID := doc.format + ":" + current.sourceKey
				view.SourceID = &sourceID
			}

			live, archive := "live", "archive"
			switch {
			case !item.project && index.sources[current.sourceKey][0] != "":
				match := index.sources[current.sourceKey]
				id := match[0]
				in := &live
				if match[1] == "archive" {
					in = &archive
				} else if index.hosts(id) {
					current.host = id
				}
				view.Duplicate = &Duplicate{Of: "library", Reason: "source_id", MatchedID: &id, MatchedIn: in}
			case known && index.children[under][key] != "":
				id := index.children[under][key]
				if index.hosts(id) {
					current.host = id
				}
				view.Duplicate = &Duplicate{Of: "library", Reason: "title", MatchedID: &id, MatchedIn: &live}
			case !item.project && item.nativeID != "" && nativeSeen[item.nativeID] != nil:
				current.twin = nativeSeen[item.nativeID]
				current.host = current.twin.host
				view.Duplicate = &Duplicate{Of: "file", Reason: "source_id", MatchedRef: &current.twin.ref}
			case siblings[parent][key] != nil:
				current.twin = siblings[parent][key]
				current.host = current.twin.host
				view.Duplicate = &Duplicate{Of: "file", Reason: "title", MatchedRef: &current.twin.ref}
			}
			current.duplicate = view.Duplicate != nil
			if !item.project && item.nativeID != "" && nativeSeen[item.nativeID] == nil {
				nativeSeen[item.nativeID] = current
			}
			if siblings[parent] == nil {
				siblings[parent] = map[string]*entry{}
			}
			if siblings[parent][key] == nil {
				siblings[parent][key] = current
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
	count := func(loss Loss) {
		key := loss.Field + "\x00" + loss.Kind
		position, seen := summaries[key]
		if !seen {
			position = len(proposal.Losses)
			summaries[key] = position
			proposal.Losses = append(proposal.Losses, LossSummary{Field: loss.Field, Kind: loss.Kind, Reason: loss.Reason, Example: loss.Value})
		}
		proposal.Losses[position].Count++
		proposal.Counts.Losses++
	}
	for _, loss := range proposal.FileLosses {
		count(loss)
	}
	proposal.Counts.Warnings = len(proposal.Warnings)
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
	proposal.Token = Token(source, options, env, lib.Revision)
	plan.Proposal = proposal

	// The default selection is built once, dry, so a nesting problem that only
	// appears after merging into existing tasks refuses the preview too, and
	// the proposal can say how many records applying it creates.
	counter := 0
	dry, refusal := plan.Build(Selection{}, lib.Live, func() string {
		counter++
		return "new" + strconv.Itoa(counter)
	})
	if refusal != nil {
		return nil, refusal
	}
	plan.Proposal.Counts.WillCreate = len(dry.Created)
	return plan, nil
}

// view is the item as the proposal shows it.
func (p *Plan) view(current *entry, kind string) Item {
	item := current.node
	view := Item{
		Ref: current.ref, Kind: kind, Title: item.title, Tags: item.tags, Notes: strings.Join(item.notes, "\n"),
		Links: item.links, Line: item.line, Depth: current.depth, Losses: item.losses, Warnings: item.warnings,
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
		recurrence := &RecurrenceView{Source: item.recur.source, Rule: item.recur.cookie, Next: []string{}}
		if human := recur.Humanize(item.recur.cookie); human != nil {
			recurrence.Description = *human
		}
		if anchor := item.anchor(); anchor != nil {
			if date, ok := temporal.ParseDate(anchor.Date); ok {
				if next, err := nextDates(item.recur.cookie, date, p.env.Today, 3); err == nil {
					recurrence.Next = next
				}
			}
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
	case p.inbox && current.parent == nil && item.start == nil && item.due == nil:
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
