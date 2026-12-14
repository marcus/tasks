package store

import (
	"sort"
	"strings"

	"github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
)

// Projects inside areas (daymark GH #6, design areas-design/plan-v3.md).
//
// A project lives either under the Projects heading or directly inside an
// area. One placed or created inside an area carries the sticky marker
// `"role":"project"`; outline.Kind is what reads it. These writes create such
// a project, place a project (or a plain list inside an area) into an area or
// back under Projects, and mark every plain list of an area at once. Each is
// decided under the write lock on a file that checks clean, and commits as one
// checked, journaled write.

// sectionWrite runs one guarded section write: schema gate, revision pin and
// preflight check, then body under the lock. The body returns the next records
// and the history label, or a refusal. Nil records with no refusal is a clean
// no-op: nothing written, no history entry.
func (s *Store) sectionWrite(expected string, body func(records []record.Record) ([]record.Record, string, *MutationResult)) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		if expected != "" && revisionOfSnapshot(before) != expected {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		if reason, ok := s.createPreflightFailure(); !ok {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{reason}}
			return nil
		}
		records := record.CloneAll(freshRecords(s.org))
		if len(records) == 0 {
			records = []record.Record{metaRecord()}
		}
		next, label, refusal := body(records)
		if refusal != nil {
			result = *refusal
			return nil
		}
		if next == nil {
			// Nothing written: the revision is the one the decision read.
			result = MutationResult{Status: MutationNoChange, StoreRevision: revisionOfSnapshot(before)}
			return nil
		}
		if _, err := record.Dump(next); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}
		result = s.commit(before, next, label, "")
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

func refusalOf(status MutationStatus, field, message string) *MutationResult {
	result := &MutationResult{Status: status, Errors: []string{message}}
	if field != "" {
		result.FieldErrors = map[string][]string{field: {message}}
	}
	return result
}

// refTitleTaken reports another section in the one title namespace projects
// and areas share: every top-level section but the Projects heading, and every
// project wherever it lives. Titles compare trimmed and case-insensitively.
func refTitleTaken(records []record.Record, title, exceptID string) bool {
	kinds := outline.Kinds(records)
	rootID := outline.RootID(records)
	want := rubyStrip(title)
	for _, parsed := range records {
		if parsed.String("type") != "section" {
			continue
		}
		id := parsed.String("id")
		if id == exceptID || id == rootID {
			continue
		}
		if (!parsed.Truthy("parent") || kinds[id] == outline.Project) &&
			strings.EqualFold(rubyStrip(parsed.String("title")), want) {
			return true
		}
	}
	return false
}

func titleTakenRefusal(title string) *MutationResult {
	return refusalOf(MutationInvalid, "title", "a project or area named "+rubyInspectText(title)+" already exists")
}

// openAreaIndex finds the area a project may be created or placed in: a live,
// open area. A closed area is recognized (its projects still list) but is not
// a destination.
func openAreaIndex(records []record.Record, areaID string) (int, *MutationResult) {
	index := sectionIndex(records, areaID)
	if index < 0 {
		return -1, refusalOf(MutationInvalid, "area_id", "no area with id "+rubyInspectText(areaID))
	}
	area := records[index]
	if area.Truthy("parent") || outline.TopKind(area, outline.RootID(records)) != outline.Area {
		return -1, refusalOf(MutationInvalid, "area_id", rubyInspectText(area.String("title"))+" is not an area")
	}
	if area.Truthy("state") || area.Truthy("closed") {
		state := area.String("state")
		if state == "" {
			state = "closed"
		}
		return -1, refusalOf(MutationConflict, "area_id", "the area "+rubyInspectText(area.String("title"))+
			" is "+state+"; reopen it before putting projects in it")
	}
	return index, nil
}

// markedInside reports a section below records[index] that is a project or
// carries the marker: such a list cannot itself become a project, since
// projects do not nest.
func markedInside(records []record.Record, index int) bool {
	kinds := outline.Kinds(records)
	for _, parsed := range records[index+1 : subtreeEnd(records, index)] {
		if parsed.String("type") == "section" && (outline.Marked(parsed) || kinds[parsed.String("id")] == outline.Project) {
			return true
		}
	}
	return false
}

func newProjectRecord(id, title, parentID string) record.Record {
	fresh := record.Record{Fields: []record.Field{
		{Key: "type", Value: record.RawString("section")},
		{Key: "id", Value: record.RawString(id)},
		{Key: "title", Value: record.RawString(title)},
		{Key: "parent", Value: record.RawString(parentID)},
	}}
	fresh.SetString(outline.RoleKey, outline.Project)
	return fresh
}

// CreateProjectInAreaAt creates a marked project as the last child of an open,
// live area. The title joins the one namespace projects and areas share.
func (s *Store) CreateProjectInAreaAt(title, areaID, expected string) MutationResult {
	title = rubyStrip(title)
	if title == "" {
		return *refusalOf(MutationInvalid, "title", "cannot be blank")
	}
	created := ""
	result := s.sectionWrite(expected, func(records []record.Record) ([]record.Record, string, *MutationResult) {
		areaIndex, refusal := openAreaIndex(records, areaID)
		if refusal != nil {
			return nil, "", refusal
		}
		if refTitleTaken(records, title, "") {
			return nil, "", titleTakenRefusal(title)
		}
		created = s.genID(append(idsOf(records), s.archivedIDs()...))
		fresh := newProjectRecord(created, title, areaID)
		return spliceAt(records, subtreeEnd(records, areaIndex), []record.Record{fresh}), "create project: " + title, nil
	})
	if result.Status == MutationOK {
		result.TouchedIDs = []string{created}
		result.Summary = MutationSummary{CreatedID: created}
	}
	return result
}

// PlaceProjectAt moves a project's subtree to the end of an open area (areaID)
// or, with areaID "", to the end of the Projects heading, creating the heading
// in the same write when it is missing. The section keeps or gains the sticky
// marker either way. A plain list directly inside an area may be placed too:
// that is how a list becomes a project in one step. Placing a section where it
// already is, already a project, is a clean no-op.
func (s *Store) PlaceProjectAt(id, areaID, expected string) MutationResult {
	createdRoot := ""
	result := s.sectionWrite(expected, func(records []record.Record) ([]record.Record, string, *MutationResult) {
		index := sectionIndex(records, id)
		if index < 0 {
			return nil, "", &MutationResult{Status: MutationNotFound}
		}
		kinds := outline.Kinds(records)
		section := records[index]
		parentID := section.String("parent")
		isProject := kinds[id] == outline.Project
		if !isProject && !(kinds[id] == outline.Subsection && kinds[parentID] == outline.Area) {
			return nil, "", refusalOf(MutationConflict, "", "only a project, or a list directly inside an area, can be placed in an area or under Projects")
		}
		if markedInside(records, index) {
			return nil, "", refusalOf(MutationConflict, "", rubyInspectText(section.String("title"))+
				" holds a project; projects don't nest, so move that project out first")
		}
		if !isProject && refTitleTaken(records, section.String("title"), id) {
			return nil, "", titleTakenRefusal(section.String("title"))
		}

		destID := areaID
		if areaID != "" {
			if _, refusal := openAreaIndex(records, areaID); refusal != nil {
				return nil, "", refusal
			}
		} else {
			destID = outline.RootID(records)
		}
		marked := outline.Marked(section)
		if destID != "" && parentID == destID {
			if marked || (isProject && areaID == "") {
				return nil, "", nil
			}
			// A plain list placed into the area it already sits in becomes a
			// project where it stands.
			records[index].SetString(outline.RoleKey, outline.Project)
			return records, "place project: " + section.String("title"), nil
		}

		end := subtreeEnd(records, index)
		moved := append([]record.Record{}, records[index:end]...)
		rest := append(append([]record.Record{}, records[:index]...), records[end:]...)
		if destID == "" {
			createdRoot = s.genID(append(idsOf(records), s.archivedIDs()...))
			rest = append(rest, record.Record{Fields: []record.Field{
				{Key: "type", Value: record.RawString("section")},
				{Key: "id", Value: record.RawString(createdRoot)},
				{Key: "title", Value: record.RawString("Projects")},
			}})
			destID = createdRoot
		}
		moved[0].SetString("parent", destID)
		moved[0].SetString(outline.RoleKey, outline.Project)
		at := subtreeEnd(rest, sectionIndex(rest, destID))
		return spliceAt(rest, at, moved), "place project: " + section.String("title"), nil
	})
	if result.Status == MutationOK || result.Status == MutationNoChange {
		result.TouchedIDs = []string{id}
		if createdRoot != "" {
			result.TouchedIDs = append(result.TouchedIDs, createdRoot)
			result.Summary = MutationSummary{RootID: createdRoot, CreatedRoot: true}
		}
	}
	return result
}

// PlainListsInArea is every plain list directly inside an area, in file order:
// the sections PlaceAllInAreaAt would mark as projects.
func PlainListsInArea(records []record.Record, areaID string) []record.Record {
	kinds := outline.Kinds(records)
	lists := []record.Record{}
	for _, parsed := range records {
		if parsed.String("type") == "section" && parsed.String("parent") == areaID &&
			kinds[parsed.String("id")] == outline.Subsection {
			lists = append(lists, parsed)
		}
	}
	return lists
}

// PlanPlaceAll decides what PlaceAllInAreaAt would do to records: the ids of
// every plain list directly inside the open area, in file order, or the
// refusal. A list that holds a project, or whose title another project or area
// already has, refuses the whole write and is named, so nothing is half
// converted. A preview and the write share this one decision.
func PlanPlaceAll(records []record.Record, areaID string) ([]string, *MutationResult) {
	if _, refusal := openAreaIndex(records, areaID); refusal != nil {
		return nil, refusal
	}
	ids := []string{}
	problems := []string{}
	seen := map[string]bool{}
	for _, list := range PlainListsInArea(records, areaID) {
		id, title := list.String("id"), list.String("title")
		key := strings.ToLower(rubyStrip(title))
		switch {
		case markedInside(records, sectionIndex(records, id)):
			problems = append(problems, rubyInspectText(title)+" holds a project")
		case refTitleTaken(records, title, id):
			problems = append(problems, "a project or area named "+rubyInspectText(title)+" already exists")
		case seen[key]:
			problems = append(problems, "two lists are named "+rubyInspectText(title))
		}
		seen[key] = true
		ids = append(ids, id)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, refusalOf(MutationConflict, "", "nothing was changed: "+strings.Join(problems, "; "))
	}
	return ids, nil
}

// PlaceAllInAreaAt marks every plain list directly inside an open area as a
// project, in place, in one journaled write (see PlanPlaceAll).
func (s *Store) PlaceAllInAreaAt(areaID, expected string) MutationResult {
	marked := []string{}
	result := s.sectionWrite(expected, func(records []record.Record) ([]record.Record, string, *MutationResult) {
		ids, refusal := PlanPlaceAll(records, areaID)
		if refusal != nil {
			return nil, "", refusal
		}
		if len(ids) == 0 {
			return nil, "", nil
		}
		for _, id := range ids {
			records[sectionIndex(records, id)].SetString(outline.RoleKey, outline.Project)
		}
		marked = ids
		return records, "place lists as projects: " + records[sectionIndex(records, areaID)].String("title"), nil
	})
	if result.Status == MutationOK {
		result.TouchedIDs = marked
	}
	return result
}

// projectsInside names the projects inside a non-project section, at any
// depth, marked or classified: the reason an area cannot be archived.
func projectsInside(records []record.Record, index int) []string {
	kinds := outline.Kinds(records)
	if kinds[records[index].String("id")] == outline.Project {
		return nil
	}
	titles := []string{}
	for _, parsed := range records[index+1 : subtreeEnd(records, index)] {
		if parsed.String("type") == "section" && (outline.Marked(parsed) || kinds[parsed.String("id")] == outline.Project) {
			titles = append(titles, rubyInspectText(parsed.String("title")))
		}
	}
	return titles
}

// archiveRefusal is why a section's subtree may not be swept, or "". Archiving
// an area never sweeps its projects along, with --force too: they are commitments
// of their own, so they move out or are archived first.
func archiveRefusal(records []record.Record, index int) string {
	titles := projectsInside(records, index)
	if len(titles) == 0 {
		return ""
	}
	return rubyInspectText(records[index].String("title")) + " holds projects (" + strings.Join(titles, ", ") +
		"); move them out or archive them first"
}

// SectionArchiveRefusal is archiveRefusal for a section id among records, or "" when
// the id names no section. Adapters ask it before their open-work policy, so
// an area holding projects is refused for that reason, never sent to --force.
func SectionArchiveRefusal(records []record.Record, id string) string {
	index := sectionIndex(records, id)
	if index < 0 {
		return ""
	}
	return archiveRefusal(records, index)
}

// renameRefusal is why a section may not take a title, or "": a title change
// that would change what the section and its contents are. Only a top-level
// section's title decides its kind.
func renameRefusal(records []record.Record, index int, title string) string {
	section := records[index]
	id := section.String("id")
	rootID := outline.RootID(records)
	// Projects and areas share one title namespace.
	inNamespace := !section.Truthy("parent") || outline.Kinds(records)[id] == outline.Project
	if inNamespace && id != rootID && refTitleTaken(records, title, id) {
		return "a project or area named " + rubyInspectText(title) + " already exists"
	}
	if section.Truthy("parent") {
		return ""
	}
	if outline.ProjectsTitle(title) && id != rootID {
		if rootID != "" {
			// The first top-level Projects is the heading: a second one
			// earlier in the file would take its place and demote every
			// project under the real one.
			return "there is already a Projects heading; an area can't be named Projects"
		}
		if subtreeEnd(records, index) > index+1 {
			return "renaming " + rubyInspectText(section.String("title")) + " to Projects would turn every list inside it into a project; " +
				"create the Projects heading first, or move what it holds"
		}
	}
	if outline.ReservedList(title) {
		if titles := projectsInside(records, index); len(titles) > 0 {
			return rubyInspectText(title) + " is a built-in list, and " + rubyInspectText(section.String("title")) +
				" holds projects (" + strings.Join(titles, ", ") + "); move them out first"
		}
	}
	return ""
}
