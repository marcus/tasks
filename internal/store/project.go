package store

import (
	"strings"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/record"
)

// Legacy project callers use boolean results. The At variants also report
// a stale revision without overloading the count for an already-closed project.
// Creation still inserts both the Projects root and its child in one write.

// A successful write gets one validation and journal step. A refusal or
// unchanged snapshot must leave the files and undo history alone.
func (s *Store) withHistory(label string, body func() (changed bool)) bool {
	return s.withHistoryAt(label, "", body) == MutationOK
}

// A project operation can affect an entire subtree. Check the live and archive
// bytes after taking the same lock that protects the write and journal entry.
// An empty revision keeps unguarded local operations working as before.
func (s *Store) withHistoryAt(label, expected string, body func() bool) MutationStatus {
	status := MutationOK
	if err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if expected != "" && revisionOfSnapshot(before) != expected {
			status = MutationStale
			return nil
		}
		s.clearRefusal()
		if !body() {
			status = MutationNotFound
			if s.LastRefusal() != "" {
				status = MutationInvalid
			}
			return nil
		}
		after := s.fileSnapshot()
		if sameSnapshot(before, after) {
			return nil
		}
		if reason := s.postWriteFailure(); reason != "" {
			s.recordRollback(reason, RollbackValidation)
			_ = s.restore(before)
			status = MutationStoreInvalid
			return nil
		}
		s.journal().Record(label, before, after, "", false)
		return nil
	}); err != nil {
		return MutationUnavailable
	}
	return status
}

func sameSnapshot(left, right journal.Snapshot) bool {
	return equalOptionalText(left.Org, right.Org) && equalOptionalText(left.Archive, right.Archive)
}

// CreateSection creates a new empty section.
//
// With no parent it is appended at end of file as a top-level list; with a
// parent section id it is inserted as the LAST record of that section's subtree,
// which the DFS pre-order invariant keeps valid. The id is minted against live
// AND archived ids, so a fresh section can never collide with swept history.
//
// It returns the new section id, or "" when the title is blank, the parent names
// no section, or the write rolled back.
func (s *Store) CreateSection(title, parentID string) string {
	title = rubyStrip(title)
	if title == "" {
		return ""
	}
	created := ""
	ok := s.withHistory("create section: "+title, func() bool {
		records := freshRecords(s.org)
		if len(records) == 0 {
			records = []record.Record{metaRecord()}
		}
		insertAt := len(records)
		if parentID != "" {
			parentIndex := sectionIndex(records, parentID)
			if parentIndex < 0 {
				return false
			}
			insertAt = subtreeEnd(records, parentIndex)
		}
		id := s.genID(append(idsOf(records), s.archivedIDs()...))
		fresh := record.Record{Fields: []record.Field{
			{Key: "type", Value: record.RawString("section")},
			{Key: "id", Value: record.RawString(id)},
			{Key: "title", Value: record.RawString(title)},
		}}
		if parentID != "" {
			fresh.SetString("parent", parentID)
		}
		if s.writeRecords(s.org, spliceAt(records, insertAt, []record.Record{fresh})) != nil {
			return false
		}
		created = id
		return true
	})
	if !ok {
		return ""
	}
	return created
}

// CreateProject creates one project section under the top-level "Projects"
// root, bootstrapping that root in the SAME checked write when it is absent.
//
// The duplicate check spans the root's whole child list, projects and areas
// alike, because those titles are the project-ref candidate set: a second
// "Home" would make every later ref to it ambiguous.
func (s *Store) CreateProject(title string) MutationResult {
	return s.CreateProjectAt(title, "")
}

func (s *Store) CreateProjectAt(title, expected string) MutationResult {
	title = rubyStrip(title)
	if title == "" {
		return MutationResult{
			Status: MutationInvalid, Errors: []string{"title cannot be blank"},
			FieldErrors: map[string][]string{"title": {"cannot be blank"}},
		}
	}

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
		rootIndex := -1
		for index, parsed := range records {
			if parsed.String("type") == "section" && !parsed.Truthy("parent") &&
				strings.EqualFold(rubyStrip(parsed.String("title")), "Projects") {
				rootIndex = index
				break
			}
		}
		createdRoot := rootIndex < 0
		taken := append(idsOf(records), s.archivedIDs()...)
		rootID := ""
		if createdRoot {
			rootID = s.genID(taken)
			records = append(records, record.Record{Fields: []record.Field{
				{Key: "type", Value: record.RawString("section")},
				{Key: "id", Value: record.RawString(rootID)},
				{Key: "title", Value: record.RawString("Projects")},
			}})
			rootIndex = len(records) - 1
			taken = append(taken, rootID)
		} else {
			rootID = records[rootIndex].String("id")
		}

		// Projects, wherever they live, and top-level areas share one ref
		// namespace.
		if refTitleTaken(records, title, "") {
			result = *titleTakenRefusal(title)
			return nil
		}

		projectID := s.genID(taken)
		fresh := record.Record{Fields: []record.Field{
			{Key: "type", Value: record.RawString("section")},
			{Key: "id", Value: record.RawString(projectID)},
			{Key: "title", Value: record.RawString(title)},
			{Key: "parent", Value: record.RawString(rootID)},
		}}
		records = spliceAt(records, subtreeEnd(records, rootIndex), []record.Record{fresh})
		if _, err := record.Dump(records); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		result = s.commit(before, records, "create project: "+title, "")
		if result.Status == MutationOK {
			result.TouchedIDs = []string{projectID}
			if createdRoot {
				result.TouchedIDs = []string{projectID, rootID}
			}
			result.Summary = MutationSummary{CreatedID: projectID, RootID: rootID, CreatedRoot: createdRoot}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// SectionNamed is the record of the section matching `name`, resolved with
// capture's widening tiers: exact top-level, exact any-level, substring
// top-level, substring any-level, all case-insensitive. It lets a move
// destination reach a nested project sub-section by name, not just a top-level
// heading.
func (s *Store) SectionNamed(name string) (record.Record, bool) {
	snapshot, err := s.ReadSnapshot(false)
	if err != nil {
		return record.Record{}, false
	}
	records := snapshot.LiveRecords()
	index := findSection(records, name)
	if index < 0 {
		return record.Record{}, false
	}
	return records[index], true
}

// RenameSection retitles a section in one checked transaction. It reports the
// section id, or false when the id names no section, the title is blank, or the
// write rolled back.
func (s *Store) RenameSection(id, title string) (string, bool) {
	touched, status := s.RenameSectionAt(id, title, "")
	return touched, status == MutationOK
}

func (s *Store) RenameSectionAt(id, title, expected string) (string, MutationStatus) {
	result := s.RenameSectionResult(id, title, expected)
	if result.Status != MutationOK {
		return "", result.Status
	}
	return id, result.Status
}

// RenameSectionResult is RenameSectionAt with its refusal explained. A title
// that would change what a top-level section and its contents are is refused
// under the lock: Projects on a section with children while no Projects
// heading exists, or a built-in list title on a section holding projects.
func (s *Store) RenameSectionResult(id, title, expected string) MutationResult {
	title = rubyStrip(title)
	if title == "" {
		return MutationResult{Status: MutationInvalid}
	}
	refusal := ""
	status := s.withHistoryAt("rename section: "+title, expected, func() bool {
		records := freshRecords(s.org)
		index := sectionIndex(records, id)
		if index < 0 {
			return false
		}
		if refusal = renameRefusal(records, index, title); refusal != "" {
			return false
		}
		records[index].SetString("title", title)
		if s.writeRecords(s.org, records) != nil {
			return false
		}
		return true
	})
	if refusal != "" {
		return MutationResult{Status: MutationConflict, Errors: []string{refusal},
			FieldErrors: map[string][]string{"title": {refusal}}}
	}
	if status != MutationOK {
		return MutationResult{Status: status}
	}
	return MutationResult{Status: MutationOK, TouchedIDs: []string{id}}
}

// SetSectionBodyResult replaces a section's note, the description shown
// under a project or area. A blank note removes the field. Writing the note
// it already has is a successful no-op that records no history.
func (s *Store) SetSectionBodyResult(id, body, expected string) MutationResult {
	body = strings.TrimSpace(body)
	unchanged := false
	var writeErr error
	status := s.withHistoryAt("note section: "+id, expected, func() bool {
		records := freshRecords(s.org)
		index := sectionIndex(records, id)
		if index < 0 {
			return false
		}
		current, _ := decodeString(fieldRaw(records[index], "body"))
		if current == body {
			unchanged = true
			return false
		}
		if body == "" {
			records[index].Delete("body")
		} else {
			records[index].SetString("body", body)
		}
		writeErr = s.writeRecords(s.org, records)
		return writeErr == nil
	})
	if writeErr != nil {
		// The section was there; the disk refused the bytes.
		return MutationResult{Status: MutationUnavailable, Errors: []string{writeErr.Error()}}
	}
	if unchanged {
		return MutationResult{Status: MutationOK, TouchedIDs: []string{}}
	}
	if status != MutationOK {
		return MutationResult{Status: status}
	}
	return MutationResult{Status: MutationOK, TouchedIDs: []string{id}}
}

// CompleteProject closes every open descendant task of a section — DONE, today's
// closed date, the defer tag dropped, the recurrence cookie retired, and stamps
// the section itself DONE with the same closed date, all in one write.
//
// Zero closed is a CLEAN result for a project that was already fully closed, and
// it is also what a rollback returns. Only the second records a rollback, which
// is the only way a caller can tell them apart.
func (s *Store) CompleteProject(id, today string) (int, bool) {
	closed, status := s.CompleteProjectAt(id, today, "")
	return closed, status == MutationOK
}

func (s *Store) CompleteProjectAt(id, today, expected string) (int, MutationStatus) {
	return s.completeProjectWithState(id, today, "DONE", "complete project: ", expected)
}

// DropProject cancels every open descendant task of a section — CANCELLED,
// today's closed date, the defer tag dropped, the recurrence cookie retired,
// and stamps the section itself CANCELLED.
func (s *Store) DropProject(id, today string) (int, bool) {
	closed, status := s.DropProjectAt(id, today, "")
	return closed, status == MutationOK
}

func (s *Store) DropProjectAt(id, today, expected string) (int, MutationStatus) {
	return s.completeProjectWithState(id, today, "CANCELLED", "drop project: ", expected)
}

func (s *Store) completeProjectWithState(id, today, state, historyPrefix, expected string) (int, MutationStatus) {
	closed := 0
	status := s.withHistoryAt(historyPrefix+id, expected, func() bool {
		records := freshRecords(s.org)
		index := sectionIndex(records, id)
		if index < 0 {
			return false
		}
		if hasFollowups(records[index:subtreeEnd(records, index)]) {
			return false
		}
		current := record.CloneAll(records)
		touched := closeOpenDescendantsWithState(records, index, today, state)
		// Closing a descendant retires its repeat. One that repeats by a value a
		// newer Tasks wrote can't be retired here (ADR 0020): refuse the whole
		// close, naming the task, before anything is written.
		if issue := check.NewerValueProblem(current, records); issue != nil {
			s.refuse(issue.Message)
			return false
		}
		// A section's first close owns its lifecycle stamp. Repeating complete or
		// drop later may still settle an open descendant that was filed beneath
		// it, but it must not rewrite the historical date or silently turn DONE
		// into CANCELLED (or vice versa). Reopen is the explicit transition back
		// to an open project before a different close decision can be recorded.
		needsStamp := !records[index].Truthy("state") && !records[index].Truthy("closed")
		if len(touched) == 0 && !needsStamp {
			// A clean no-op: nothing written, so nothing to validate or journal.
			return true
		}
		if needsStamp {
			records[index].SetString("state", state)
			records[index].SetString("closed", today)
		}
		if s.writeRecords(s.org, records) != nil {
			return false
		}
		closed = len(touched)
		return true
	})
	if status != MutationOK {
		return 0, status
	}
	return closed, status
}

// ReopenProject clears the lifecycle stamps from a section, leaving its tasks
// untouched. It reports whether it cleared something and whether the section
// was found. A clean no-op (already open) and a rolled-back write both report
// false, with only the second recording a rollback.
func (s *Store) ReopenProject(id string) (bool, bool) {
	reopened, status := s.ReopenProjectAt(id, "")
	return reopened, status == MutationOK
}

func (s *Store) ReopenProjectAt(id, expected string) (bool, MutationStatus) {
	cleared := false
	status := s.withHistoryAt("reopen project: "+id, expected, func() bool {
		records := freshRecords(s.org)
		index := sectionIndex(records, id)
		if index < 0 {
			return false
		}
		hasState := records[index].Truthy("state")
		hasClosed := records[index].Truthy("closed")
		if !hasState && !hasClosed {
			// Already open — clean no-op.
			return true
		}
		records[index].Delete("state")
		records[index].Delete("closed")
		if s.writeRecords(s.org, records) != nil {
			return false
		}
		cleared = true
		return true
	})
	return cleared && status == MutationOK, status
}

// ArchiveProject moves a section's entire contiguous subtree to the archive,
// mirroring the sweep's serialization: the root section drops its parent and
// gains today's `archived` stamp.
//
// Open tasks do not block — that is caller policy — but an undecided proposal is
// never archival material, because a proposal archived without a decision is a
// decision nobody made.
//
// The archive is written FIRST. An interruption between the two writes can then
// only leave retry-safe duplicates across the files, never a lost subtree.
// `today` is the day the swept root is stamped with, exactly as the sweep takes
// it: the READER's day, resolved through their configured time zone. Ruby read
// `Date.today` here — the one date this store wrote that neither a configured
// zone nor a harness pin could reach — and that was fixed in lib/tasks/store.rb
// rather than reproduced.
func (s *Store) ArchiveProject(id, today string) ([]string, bool, bool) {
	moved, status := s.ArchiveProjectAt(id, today, "")
	return moved, status == MutationConflict, status == MutationOK
}

func (s *Store) ArchiveProjectAt(id, today, expected string) ([]string, MutationStatus) {
	result := s.ArchiveProjectResult(id, today, expected)
	if result.Status == MutationConflict && len(result.Errors) == 1 && result.Errors[0] == proposalsBlockArchive {
		return nil, MutationConflict
	}
	if result.Status == MutationConflict {
		// A structural refusal is not a proposal: the legacy boolean reads
		// a conflict as one.
		return nil, MutationInvalid
	}
	return result.TouchedIDs, result.Status
}

const proposalsBlockArchive = "decide proposed tasks before archiving the project"

// ArchiveProjectResult is ArchiveProjectAt with its refusal explained: an
// undecided proposal, or an area that still holds projects, checked under the
// write lock.
func (s *Store) ArchiveProjectResult(id, today, expected string) MutationResult {
	var moved []string
	proposed := false
	refusal := ""
	status := s.withHistoryAt("archive project: "+id, expected, func() bool {
		records := freshRecords(s.org)
		index := sectionIndex(records, id)
		if index < 0 {
			return false
		}
		if refusal = archiveRefusal(records, index); refusal != "" {
			return false
		}
		end := subtreeEnd(records, index)
		if hasFollowups(records[index:end]) {
			return false
		}
		span := record.CloneAll(records[index:end])
		for _, parsed := range span {
			if parsed.String("type") == "task" && contains(check.ProposedStates, parsed.String("state")) {
				proposed = true
				return false
			}
		}
		detachForArchive(&span[0], today)
		kept := append(append([]record.Record{}, records[:index]...), records[end:]...)

		archived := freshRecords(s.archive)
		if len(archived) == 0 {
			archived = []record.Record{metaRecord()}
		}
		state, _ := archiveRetryState(archived, span)
		if state == retryConflict {
			return false
		}
		if state == retryNew {
			if s.writeRecords(s.archive, append(archived, span...)) != nil {
				return false
			}
		}
		// The live records are removed only once the archive copy is on disk and
		// readable. Verifying that separately rather than trusting the write is
		// the difference between "probably persisted" and "these ids are there".
		persisted := map[string]bool{}
		for _, id := range idsOf(freshRecords(s.archive)) {
			persisted[id] = true
		}
		for _, id := range idsOf(span) {
			if !persisted[id] {
				return false
			}
		}
		if s.writeRecords(s.org, kept) != nil {
			return false
		}
		moved = idsOf(span)
		return true
	})
	if proposed {
		return MutationResult{Status: MutationConflict, Errors: []string{proposalsBlockArchive}}
	}
	if refusal != "" {
		return MutationResult{Status: MutationConflict, Errors: []string{refusal}}
	}
	if status != MutationOK {
		return MutationResult{Status: status}
	}
	return MutationResult{Status: status, TouchedIDs: moved}
}

// EnsureID gives a legacy record without a stable id one, and reports it. It is
// idempotent: a record that already has an id is returned untouched, with no
// write and no undo slot burned.
func (s *Store) EnsureID(line int, existing, title string) (string, bool) {
	if existing != "" {
		return existing, true
	}
	assigned := ""
	ok := s.withHistory("id: "+title, func() bool {
		records := freshRecords(s.org)
		index := -1
		for position, parsed := range records {
			if parsed.Line == line {
				index = position
				break
			}
		}
		if index < 0 {
			return false
		}
		if id := records[index].String("id"); id != "" {
			assigned = id
			return true
		}
		id := s.genID(append(idsOf(records), s.archivedIDs()...))
		records[index].SetString("id", id)
		if s.writeRecords(s.org, records) != nil {
			return false
		}
		assigned = id
		return true
	})
	if !ok {
		return "", false
	}
	return assigned, true
}

func closeOpenDescendantsWithState(records []record.Record, index int, today, state string) []string {
	end := subtreeEnd(records, index)
	touched := []string{}
	for position := index + 1; position < end; position++ {
		if records[position].String("type") != "task" ||
			!contains(check.OpenStates, records[position].String("state")) {
			continue
		}
		records[position].SetString("state", state)
		records[position].SetString("closed", today)
		records[position].SetOptional("tags", record.RawStrings(withoutTag(semanticTags(records[position]), DeferTag)))
		records[position].Delete("recur")
		records[position].Delete("recur_anchor")
		settleDelegationOnClose(&records[position])
		touched = append(touched, records[position].String("id"))
	}
	return touched
}

// sectionIndex locates a SECTION by stable id. It is deliberately not
// locateStableIndex: a task id passed where a section id belongs must miss, not
// silently retitle or archive a task.
func sectionIndex(records []record.Record, id string) int {
	if id == "" {
		return -1
	}
	for index, parsed := range records {
		if parsed.String("type") == "section" && parsed.String("id") == id {
			return index
		}
	}
	return -1
}
