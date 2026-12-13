package store

import (
	"github.com/marcus/tasks/internal/checklist"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/record"
)

// MigrateChecklists moves legacy Markdown checklist lines ("- [ ] " and
// "- [x] " at the start of a body line) of every task without a checklist
// field, live and archived, into that field, in one checked, journaled write.
// It keeps no state in the library: with nothing to move it writes nothing,
// so it is safe to run again (clients run it once per device). A task whose
// lines can't all be stored as entries is left as it was and named in
// Summary.SkippedIDs. The write needs an undo step: if the journal can't
// record one, both files are restored.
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
		touched, skipped := migrateRecords(liveRecords)
		after := journal.Snapshot{Org: before.Org, Archive: before.Archive}
		if len(touched) > 0 {
			s.stampChangedTasks(live.records, liveRecords)
			liveText, err := record.Dump(liveRecords)
			if err != nil {
				result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
				return nil
			}
			after.Org = &liveText
		}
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
		if len(touched) == 0 {
			result = MutationResult{Status: MutationNoChange, StoreRevision: revisionOfSnapshot(before),
				Summary: MutationSummary{SkippedIDs: skipped}}
			return nil
		}
		if restored, ok := s.installChecked(before, after, "migrate checklists"); !ok {
			if restored {
				result = MutationResult{Status: MutationStoreInvalid, RolledBack: true, RollbackStage: RollbackWrite,
					Errors: []string{"the migration could not be written with an undo step; the files are as they were"}}
			} else {
				// Never claim a rollback that didn't happen.
				result = MutationResult{Status: MutationUnavailable,
					Errors: []string{"the migration failed and the files could not be put back exactly — run `tasks check` and restore from a backup if needed"}}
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
// entry. On any failure it restores `before` and reports ok false, with
// restored saying whether both files now hold `before` exactly.
func (s *Store) installChecked(before, after journal.Snapshot, label string) (restored, ok bool) {
	type step struct {
		path     string
		from, to *string
	}
	for _, write := range []step{{s.archive, before.Archive, after.Archive}, {s.org, before.Org, after.Org}} {
		if equalOptionalText(write.from, write.to) {
			continue
		}
		if err := restoreFile(write.path, write.to); err != nil || !verifiedSyncFile(write.path, write.to) {
			return s.restoredExactly(before), false
		}
	}
	if s.postWriteFailure() != "" || !s.journal().Record(label, before, after, "", false) {
		return s.restoredExactly(before), false
	}
	return true, true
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
