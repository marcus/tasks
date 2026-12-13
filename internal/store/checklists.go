package store

import (
	"github.com/marcus/tasks/internal/checklist"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/record"
)

// ChecklistsMigratedKey marks, on the meta line, a library whose legacy
// Markdown checklists have been moved into each task's field (ADR 0018).
// After it, "- [ ]" in a note is only text: no later run, and no recurrence
// roll, reads it as a checklist.
const ChecklistsMigratedKey = "checklists"

func checklistsMigrated(records []record.Record) bool {
	return len(records) > 0 && records[0].String("type") == "meta" && records[0].Truthy(ChecklistsMigratedKey)
}

// MigrateChecklists moves legacy Markdown checklist lines ("- [ ] " and
// "- [x] " at the start of a body line) of every live and archived task into
// the task's `checklist` field and marks the library migrated, in one
// checked, journaled write. It runs once per library: a marked library is
// a no-change result. A task whose lines can't all be stored as entries is
// left as it was and named in Summary.SkippedIDs. The write needs an undo
// step: if the journal can't record one, both files are restored.
func (s *Store) MigrateChecklists() MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		live, err := captureReadSource(s.org, false, true, s.checkOptions())
		if err != nil {
			return err
		}
		archive, err := captureReadSource(s.archive, true, true, s.checkOptions())
		if err != nil {
			return err
		}
		if !live.check.OK() || !archive.check.OK() {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{"the task file does not check clean — run `tasks check`"}}
			return nil
		}
		text := string(live.raw)
		before := journal.Snapshot{Org: &text}
		if archive.raw != nil {
			value := string(archive.raw)
			before.Archive = &value
		}
		liveRecords := record.CloneAll(live.records)
		if len(liveRecords) == 0 || liveRecords[0].String("type") != "meta" || checklistsMigrated(liveRecords) {
			result = MutationResult{Status: MutationNoChange, StoreRevision: revisionOfSnapshot(before)}
			return nil
		}
		touched, skipped := migrateRecords(liveRecords)
		liveRecords[0].Set(ChecklistsMigratedKey, []byte("1"))
		s.stampChangedTasks(live.records, liveRecords)
		liveText, err := record.Dump(liveRecords)
		if err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}
		after := journal.Snapshot{Org: &liveText, Archive: before.Archive}
		if archive.raw != nil {
			archived := record.CloneAll(archive.records)
			moved, left := migrateRecords(archived)
			touched, skipped = append(touched, moved...), append(skipped, left...)
			if len(moved) > 0 {
				s.stampChangedTasks(archive.records, archived)
				archiveText, err := record.Dump(archived)
				if err != nil {
					result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
					return nil
				}
				after.Archive = &archiveText
			}
		}
		if !s.installChecked(before, after, "migrate checklists") {
			result = MutationResult{Status: MutationStoreInvalid, RolledBack: true, RollbackStage: RollbackWrite,
				Errors: []string{"the migration could not be written with an undo step; nothing changed"}}
			if !s.restoredExactly(before) {
				result.Errors = []string{"the migration failed and the files could not be put back exactly — run `tasks check`"}
			}
			return nil
		}
		snapshot, revision := s.readAfterWrite()
		result = MutationResult{Status: MutationOK, TouchedIDs: touched, ReadSnapshot: snapshot, StoreRevision: revision,
			Summary: MutationSummary{SkippedIDs: skipped}}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// installChecked writes both files of `after` (the archive first when it
// changes, as archive and restore do), validates them, and requires a journal
// entry. On any failure it restores `before` and reports false.
func (s *Store) installChecked(before, after journal.Snapshot, label string) bool {
	type step struct {
		path     string
		from, to *string
	}
	for _, write := range []step{{s.archive, before.Archive, after.Archive}, {s.org, before.Org, after.Org}} {
		if equalOptionalText(write.from, write.to) {
			continue
		}
		if err := restoreFile(write.path, write.to); err != nil || !verifiedSyncFile(write.path, write.to) {
			s.restoredExactly(before)
			return false
		}
	}
	if s.postWriteFailure() != "" || !s.journal().Record(label, before, after, "", false) {
		s.restoredExactly(before)
		return false
	}
	return true
}

// restoredExactly puts both files back to `before`, trying twice, and
// reports whether they now hold exactly those bytes.
func (s *Store) restoredExactly(before journal.Snapshot) bool {
	for attempt := 0; attempt < 2; attempt++ {
		_ = s.restore(before)
		if verifiedSyncFile(s.org, before.Org) && verifiedSyncFile(s.archive, before.Archive) {
			return true
		}
	}
	return false
}

// migrateRecords converts each task without a checklist field in place. It
// returns the ids it changed and the ids it had to leave as they were.
func migrateRecords(records []record.Record) (touched, skipped []string) {
	touched, skipped = []string{}, []string{}
	for index := range records {
		parsed := &records[index]
		if parsed.String("type") != "task" || parsed.Has("checklist") {
			continue
		}
		items, body, ok := checklist.FromBody(parsed.String("body"))
		if !ok {
			skipped = append(skipped, parsed.String("id"))
			continue
		}
		if len(items) == 0 {
			continue
		}
		parsed.Set("checklist", checklist.Encode(items))
		parsed.SetOptional("body", record.RawString(body))
		touched = append(touched, parsed.String("id"))
	}
	return touched, skipped
}
