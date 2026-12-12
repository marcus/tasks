package store

import (
	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// DeleteTask hard-deletes a task's subtree from the live file in one checked
// transaction.
//
// It follows the same transaction shape every other mutation uses — lock,
// schema gate, preflight refusal, atomic write, post-write rollback, one
// journal entry, re-read — with two rules of its own:
//
//   - Deletion is never a repair route. A field patch may fix its own invalid
//     record; a delete may not, because the record it would fix is the one it
//     is about to remove, and "the file validates now" would then be true for
//     the wrong reason. Any preflight failure refuses outright.
//   - The archive contributes to the library revision but is never a delete
//     target. An archived-only id is absent from the live file.
//
// The optional task revision guards the task, location and subtree lifecycle.
func (s *Store) DeleteTask(id string, cascade bool, expectedRevision, historyLabel string) MutationResult {
	return s.DeleteTaskAt(id, cascade, expectedRevision, historyLabel, "")
}

// DeleteTaskAt additionally checks a supplied library revision inside the
// lock. This includes descendant notes, which ordinary status changes must
// leave untouched rather than treating as lifecycle conflicts.
func (s *Store) DeleteTaskAt(id string, cascade bool, expectedRevision, historyLabel, expectedStoreRevision string) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		if expectedStoreRevision != "" && expectedStoreRevision != revisionOfSnapshot(before) {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		if id == "" {
			result = MutationResult{Status: MutationInvalid, Errors: []string{"task id is required"}}
			return nil
		}
		if expectedRevision != "" {
			if _, ok := revisionParts(expectedRevision); !ok {
				result = MutationResult{Status: MutationInvalid,
					Errors: []string{"malformed expected_revision"}}
				return nil
			}
		}

		preflight := check.CheckWith(s.org, s.checkOptions())
		if !preflight.OK() {
			messages := []string{}
			for _, entry := range preflight.Errors {
				messages = append(messages, entry.Message)
			}
			result = MutationResult{Status: MutationStoreInvalid, Errors: messages}
			return nil
		}

		records := freshRecords(s.org)
		index := locateStableIndex(records, id)
		if index < 0 {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}
		if records[index].String("type") != "task" {
			result = MutationResult{Status: MutationInvalid, Errors: []string{"delete targets tasks"}}
			return nil
		}

		if expectedRevision != "" {
			current, err := taskRevision(records, index, siblingIDsByParent(records))
			if err != nil {
				result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
				return nil
			}
			if status := deleteRevisionError(current, expectedRevision); status != "" {
				result = MutationResult{Status: status}
				return nil
			}
		}

		end := subtreeEnd(records, index)
		removedIDs := []string{}
		descendants := 0
		openDescendants := 0
		for position := index; position < end; position++ {
			if records[position].String("type") != "task" {
				continue
			}
			removedIDs = append(removedIDs, records[position].String("id"))
			if position == index {
				continue
			}
			descendants++
			if contains(check.OpenStates, records[position].String("state")) {
				openDescendants++
			}
		}

		summary := MutationSummary{
			Removed: len(removedIDs), Descendants: descendants, OpenDescendants: openDescendants,
		}
		if !cascade && descendants > 0 {
			result = MutationResult{Status: MutationConflict, Summary: summary}
			return nil
		}

		if hasFollowups(records[index:end]) {
			result = chainInvalid("clear the chain, flow or weather hold before deleting its steps")
			return nil
		}
		title := records[index].String("title")
		working := record.CloneAll(records)
		working = append(working[:index:index], working[end:]...)
		// Serialize before replacing the file so an encoding or JSON error is an
		// invalid result, never a half-removed subtree.
		if _, err := record.Dump(working); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		label := historyLabel
		if label == "" {
			label = deleteHistoryLabel(title, len(removedIDs))
		}
		result = s.commit(before, working, label, "")
		if result.Status == MutationOK {
			result.TouchedIDs = removedIDs
			result.Summary = summary
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// deleteRevisionError compares all three task revision components.
// Only the optional store token covers every byte of every descendant.
func deleteRevisionError(current, expected string) MutationStatus {
	want, ok := revisionParts(expected)
	if !ok {
		return MutationInvalid
	}
	have, ok := revisionParts(current)
	if !ok {
		return MutationInvalid
	}
	if have != want {
		return MutationStale
	}
	return ""
}

// deleteHistoryLabel names the undo step. A cascade says how many tasks went
// with the root, because "delete: Plan the trip" undoing eleven tasks is a
// surprise the history line should have prevented.
func deleteHistoryLabel(title string, removed int) string {
	if removed <= 1 {
		return "delete: " + title
	}
	return "delete " + itoa(removed) + " tasks: " + title
}
