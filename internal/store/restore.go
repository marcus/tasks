package store

import (
	"os"
	"strings"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
)

// The archive has its own tree. Only a detached root needs to remember where
// it came from. A child still points to its immediate archived parent.
func detachForArchive(root *record.Record, today string) {
	parent := root.String("parent")
	if parent == "" {
		parent = "root"
	}
	root.SetString("archived_parent", parent)
	root.Delete("parent")
	root.SetString("archived", today)
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type ArchivedSection struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	ParentID   *string `json:"parent_id"`
	State      *string `json:"state"`
	ArchivedOn *string `json:"archived_on"`
	TaskCount  int     `json:"task_count"`
}

// ArchiveSections includes empty sections and inherits the archive day of
// the outer subtree. ParentID describes the archive, never a guessed target.
func (s *Snapshot) ArchiveSections() []ArchivedSection {
	list := []ArchivedSection{}
	days := map[string]string{}
	for i, row := range s.archiveRecords {
		if row.String("type") != "section" {
			continue
		}
		id, parent := row.String("id"), row.String("parent")
		date := row.String("archived")
		if date == "" {
			date = days[parent]
		}
		days[id] = date
		count := 0
		for _, desc := range s.archiveRecords[i+1 : subtreeEnd(s.archiveRecords, i)] {
			if desc.String("type") == "task" {
				count++
			}
		}
		list = append(list, ArchivedSection{
			ID: id, Title: row.String("title"), ParentID: optionalText(parent),
			State: optionalText(row.String("state")), ArchivedOn: optionalText(date), TaskCount: count,
		})
	}
	return list
}

type RestoreRequest struct {
	ID               string
	KeepClosed       bool
	Preview          bool
	ExpectedRevision string
}

type RestorePlan struct {
	ID               string  `json:"id"`
	Title            string  `json:"title"`
	Kind             string  `json:"kind"`
	OriginalParentID *string `json:"original_parent_id"`
	DestinationID    *string `json:"destination_id"`
	DestinationTitle string  `json:"destination_title"`
	// DestinationKind is what a restored section lands in: "area",
	// "projects_root", "subsection", "top_level" and so on (outline kinds).
	// Empty for a task.
	DestinationKind string   `json:"destination_kind,omitempty"`
	Fallback        bool     `json:"fallback"`
	State           *string  `json:"state"`
	DescendantCount int      `json:"descendant_count"`
	TaskIDs         []string `json:"task_ids"`
	KeepClosed      bool     `json:"keep_closed"`
	Restored        bool     `json:"restored"`
}

type RestoreResult struct {
	MutationResult
	Plan RestorePlan
}

// RestoreArchived plans and applies from the same checked, revision-pinned
// pair. No preview mints an ID or creates its fallback destination.
func (s *Store) RestoreArchived(request RestoreRequest) RestoreResult {
	var result RestoreResult
	lock := s.withLock
	if request.Preview {
		lock = s.withSharedLock
	}
	err := lock(func() error {
		live, err := captureReadSource(s.org, false, true, s.checkOptions())
		if err != nil {
			return err
		}
		archive, err := captureReadSource(s.archive, true, true, s.checkOptions())
		if err != nil {
			return err
		}
		for _, source := range []readSource{live, archive} {
			if _, unsupported := check.UnsupportedVersion(source.records); unsupported {
				result.Status = MutationUnsupportedSchema
				return nil
			}
		}
		if !live.check.OK() || !archive.check.OK() {
			result.Status = MutationStoreInvalid
			return nil
		}
		revision := StoreRevisionForContents(live.raw, archive.raw)
		if (!request.Preview || request.ExpectedRevision != "") && request.ExpectedRevision != revision &&
			!s.revisionHolds(request.ExpectedRevision, s.FileSnapshot()) {
			result.Status = MutationStale
			return nil
		}
		index := locateStableIndex(archive.records, request.ID)
		if index < 0 {
			result.Status = MutationNotFound
			return nil
		}
		end := subtreeEnd(archive.records, index)
		moved := record.CloneAll(archive.records[index:end])
		plan, reason := s.planRestore(live.records, moved, request.KeepClosed)
		if reason != "" {
			result.Status = MutationConflict
			result.Errors = []string{reason}
			return nil
		}
		result.Plan = plan
		result.StoreRevision = revision
		result.Status = MutationOK
		if request.Preview {
			return nil
		}

		next := live.records
		at := len(next)
		switch {
		case plan.DestinationID != nil:
			at = subtreeEnd(next, locateStableIndex(next, *plan.DestinationID))
		case plan.Fallback:
			id := s.genID(append(idsOf(next), idsOf(archive.records)...))
			heading := record.Record{}
			heading.SetString("type", "section")
			heading.SetString("title", plan.DestinationTitle)
			heading.SetString("id", id)
			next = append(next, heading)
			at = len(next)
			plan.DestinationID = &id
		}
		for i := range moved {
			moved[i].Delete("archived")
			moved[i].Delete("archived_parent")
		}
		root := &moved[0]
		root.Delete("parent")
		if plan.DestinationID != nil {
			root.SetString("parent", *plan.DestinationID)
		}
		if !request.KeepClosed {
			root.Delete("closed")
			root.Delete("rejected")
			root.Delete("state")
			if plan.State != nil {
				root.SetString("state", *plan.State)
			}
		}
		next = spliceAt(next, at, moved)
		kept := append(archive.records[:index:index], archive.records[end:]...)
		result.MutationResult = s.commitRestore(live, archive, next, kept, plan.Title)
		if result.OK() {
			plan.Restored = true
			result.Plan = plan
			result.TouchedIDs = idsOf(moved)
		}
		return nil
	})
	if err != nil {
		result.MutationResult = mutationUnavailable(err)
	}
	return result
}

func (s *Store) planRestore(live, moved []record.Record, keep bool) (RestorePlan, string) {
	root := moved[0]
	plan := RestorePlan{
		ID: root.String("id"), Title: root.String("title"), Kind: root.String("type"),
		DescendantCount: len(moved) - 1, TaskIDs: []string{}, KeepClosed: keep,
	}
	byID := recordsByID(live)
	for _, row := range moved {
		id := row.String("id")
		if _, exists := byID[id]; exists {
			return plan, "a restored id already exists in the live library"
		}
		if row.String("type") == "task" {
			plan.TaskIDs = append(plan.TaskIDs, id)
		}
	}
	height := subtreeHeight(moved, 0)
	if height > s.options.MaxDepth {
		return plan, "the restored tasks exceed the nesting limit"
	}
	parent := root.String("parent")
	if parent == "" {
		parent = root.String("archived_parent")
	}
	if parent == "root" {
		plan.DestinationTitle = "Top Level"
	} else {
		plan.OriginalParentID = optionalText(parent)
		dest, found := byID[parent]
		// A nested member still has its parent in the archive. A matching
		// live ID in an older library could belong to an unrelated task.
		eligible := !root.Truthy("parent") && found && (plan.Kind == "task" || dest.String("type") == "section") &&
			taskDepth(byID, dest)+height <= s.options.MaxDepth
		for row := dest; eligible && row.String("id") != ""; row = byID[row.String("parent")] {
			if row.Truthy("closed") || contains(check.ClosedStates, row.String("state")) || row.String("state") == "PROPOSED" ||
				row.Has("chain") || row.Has("flow") || row.Has("weather_hold") {
				eligible = false
			}
		}
		// A project (marked, or archived from the Projects heading) goes back
		// only to a live, open area or the Projects heading; anywhere else it
		// would stop being a project, so it falls back to Projects.
		if eligible && plan.Kind == "section" && outline.Marked(root) {
			kind := outline.Kinds(live)[parent]
			eligible = kind == outline.Area || kind == outline.ProjectsRoot
		}
		if eligible {
			plan.DestinationID = &parent
			plan.DestinationTitle = dest.String("title")
		} else {
			plan.Fallback = true
			plan.DestinationTitle = "Inbox"
			if plan.Kind == "section" {
				plan.DestinationTitle = "Projects"
			}
			for _, row := range live {
				if row.String("type") == "section" && row.String("parent") == "" && strings.EqualFold(rubyStrip(row.String("title")), plan.DestinationTitle) {
					if row.Truthy("closed") || plan.DestinationID != nil {
						return plan, "the fallback heading is closed or ambiguous"
					}
					plan.DestinationID = optionalText(row.String("id"))
				}
			}
		}
	}
	state := root.String("state")
	if !keep {
		switch {
		case plan.Kind == "section":
			state = ""
		case root.Has("rejected"):
			state = "PROPOSED"
		case contains(check.ClosedStates, state):
			state = "TODO"
			location := byID[parent]
			if plan.Fallback || (location.String("type") == "section" && !location.Truthy("parent") && strings.EqualFold(rubyStrip(plan.DestinationTitle), "Inbox")) {
				state = "INBOX"
			}
		}
	}
	if plan.Kind == "section" && (plan.DestinationID != nil || !plan.Fallback) {
		destID := ""
		if plan.DestinationID != nil {
			destID = *plan.DestinationID
		}
		for _, row := range live {
			if row.String("type") == "section" && row.String("parent") == destID && strings.EqualFold(rubyStrip(row.String("title")), rubyStrip(plan.Title)) {
				return plan, "a section with this name already exists at the destination"
			}
		}
	}
	plan.State = optionalText(state)
	if plan.Kind == "section" {
		// Say what the section lands in, so a preview can tell an area from
		// the Projects heading.
		switch {
		case plan.DestinationID != nil:
			plan.DestinationKind = outline.Kinds(live)[*plan.DestinationID]
		case plan.Fallback:
			plan.DestinationKind = outline.ProjectsRoot
		default:
			plan.DestinationKind = "top_level"
		}
		// Projects and areas share one title namespace: a section that comes
		// back as a project or an area may not repeat a live one's title.
		joins := plan.DestinationKind == outline.ProjectsRoot || plan.DestinationKind == "top_level" ||
			(plan.DestinationKind == outline.Area && outline.Marked(root))
		if joins && refTitleTaken(live, plan.Title, "") {
			return plan, "a project or area named " + rubyInspectText(plan.Title) + " already exists"
		}
	}
	return plan, ""
}

// Install and verify the destination before touching the source. If either
// step fails, restore the archive first so rollback cannot lose the only copy.
func (s *Store) commitRestore(live, archive readSource, next, kept []record.Record, title string) MutationResult {
	beforeLive, beforeArchive := string(live.raw), string(archive.raw)
	before := journal.Snapshot{Org: &beforeLive, Archive: &beforeArchive}
	s.stampChangedTasks(live.records, next)
	newLive, err := record.Dump(next)
	if err != nil {
		return mutationUnavailable(err)
	}
	newArchive, err := record.Dump(kept)
	if err != nil {
		return mutationUnavailable(err)
	}
	for _, text := range []string{newLive, newArchive} {
		if !check.CheckTextWith([]byte(text), s.checkOptions()).OK() {
			return MutationResult{Status: MutationInvalid, Errors: []string{"the restored tree would be invalid"}}
		}
	}
	for _, step := range []struct {
		path, content string
		rows          []record.Record
	}{{s.org, newLive, next}, {s.archive, newArchive, kept}} {
		err := s.writeRecordsUnstamped(step.path, step.rows)
		raw, readErr := os.ReadFile(step.path)
		if err != nil || readErr != nil || string(raw) != step.content {
			if restoreErr := s.restore(before); restoreErr != nil {
				return mutationUnavailable(restoreErr)
			}
			return MutationResult{Status: MutationUnavailable, RolledBack: true, RollbackStage: RollbackWrite}
		}
	}
	after := journal.Snapshot{Org: &newLive, Archive: &newArchive}
	s.journal().Record("restore: "+title, before, after, "", false)
	return MutationResult{Status: MutationOK, StoreRevision: revisionOfSnapshot(after)}
}
