package store

import (
	"os"

	"github.com/marcus/tasks/internal/checklist"
	"github.com/marcus/tasks/internal/record"
)

// MigrateChecklists moves legacy Markdown checklist lines ("- [ ] " and
// "- [x] " at the start of a body line) of every live and archived task into
// the task's structured `checklist` field (ADR 0018), in one checked,
// journaled write. A task that already has the field is left alone. With
// nothing to move it writes nothing and reports no change, so clients may run
// it whenever they open a library. TouchedIDs names the migrated tasks.
func (s *Store) MigrateChecklists() MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		if reason, ok := s.createPreflightFailure(); !ok {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{reason}}
			return nil
		}
		live := record.CloneAll(freshRecords(s.org))
		touched := migrateRecords(live)
		var archived []record.Record
		archiveTouched := []string{}
		if _, err := os.Stat(s.archive); err == nil {
			archived = record.CloneAll(freshRecords(s.archive))
			archiveTouched = migrateRecords(archived)
		}
		if len(touched) == 0 && len(archiveTouched) == 0 {
			result = MutationResult{Status: MutationNoChange, StoreRevision: revisionOfSnapshot(before)}
			return nil
		}
		fail := func(reason string, stage RollbackStage) {
			s.recordRollback(reason, stage)
			_ = s.restore(before)
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{reason}, RolledBack: true, RollbackStage: stage}
		}
		if len(archiveTouched) > 0 {
			if err := s.writeRecords(s.archive, archived); err != nil {
				fail(err.Error(), RollbackWrite)
				return nil
			}
		}
		if len(touched) > 0 {
			if err := s.writeRecords(s.org, live); err != nil {
				fail(err.Error(), RollbackWrite)
				return nil
			}
		}
		if reason := s.postWriteFailure(); reason != "" {
			fail(reason, RollbackValidation)
			return nil
		}
		after := s.fileSnapshot()
		s.journal().Record("migrate checklists", before, after, "", false)
		snapshot, revision := s.readAfterWrite()
		result = MutationResult{Status: MutationOK, TouchedIDs: append(touched, archiveTouched...),
			ReadSnapshot: snapshot, StoreRevision: revision}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// migrateRecords converts each task without a checklist field in place and
// returns the ids it changed.
func migrateRecords(records []record.Record) []string {
	touched := []string{}
	for index := range records {
		parsed := &records[index]
		if parsed.String("type") != "task" || parsed.Has("checklist") {
			continue
		}
		items, body := checklist.FromBody(parsed.String("body"))
		if len(items) == 0 {
			continue
		}
		parsed.Set("checklist", checklist.Encode(items))
		parsed.SetOptional("body", record.RawString(body))
		touched = append(touched, parsed.String("id"))
	}
	return touched
}
