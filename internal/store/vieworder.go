package store

import (
	"fmt"

	"github.com/marcus/tasks/internal/ranks"
	"github.com/marcus/tasks/internal/record"
)

// OrderViewAt gives the listed live tasks ranks in a view so that, sorted by
// their rank there, they follow the list (ADR 0019). Tasks already in order
// keep their ranks, so moving one task rewrites that task alone; tasks not
// listed are never touched. A list already in order writes nothing, so there
// is no history entry and redo survives.
//
// expected is an optional store revision: the order a caller lists is the one
// it saw, so any write since then refuses the move as stale.
func (s *Store) OrderViewAt(view string, ids []string, expected string) MutationResult {
	if refusal := orderRefusal(view, ids); refusal != nil {
		return *refusal
	}
	return s.rewriteRanks(expected, "order view: "+view, func(records []record.Record) (map[int]map[string]string, *MutationResult) {
		positions := map[string]int{}
		for index, parsed := range records {
			if parsed.String("type") != "task" {
				continue
			}
			if id := parsed.String("id"); id != "" {
				if _, seen := positions[id]; !seen {
					positions[id] = index
				}
			}
		}
		current := make([]string, len(ids))
		values := make([]map[string]string, len(ids))
		var missing []string
		for at, id := range ids {
			index, found := positions[id]
			if !found {
				missing = append(missing, id)
				continue
			}
			values[at], _ = ranks.Parse(fieldRaw(records[index], ranks.Field))
			current[at] = values[at][view]
		}
		if len(missing) > 0 {
			reasons := make([]string, len(missing))
			for at, id := range missing {
				reasons[at] = fmt.Sprintf("%s is not a live task", id)
			}
			return nil, &MutationResult{Status: MutationInvalid, Errors: reasons,
				FieldErrors: map[string][]string{"task_ids": reasons}}
		}
		changed := map[int]map[string]string{}
		for at, rank := range ranks.Assign(current) {
			if rank == current[at] {
				continue
			}
			next := map[string]string{view: rank}
			for other, value := range values[at] {
				if other != view {
					next[other] = value
				}
			}
			changed[positions[ids[at]]] = next
		}
		return changed, nil
	})
}

// ClearViewOrderAt removes a view's rank from every live task, which returns
// the view to the order it has without one. Nothing to remove writes nothing.
func (s *Store) ClearViewOrderAt(view, expected string) MutationResult {
	if !ranks.ValidView(view) {
		return viewRefusal()
	}
	return s.rewriteRanks(expected, "clear view order: "+view, func(records []record.Record) (map[int]map[string]string, *MutationResult) {
		changed := map[int]map[string]string{}
		for index, parsed := range records {
			if parsed.String("type") != "task" {
				continue
			}
			values, _ := ranks.Parse(fieldRaw(parsed, ranks.Field))
			if _, present := values[view]; !present {
				continue
			}
			delete(values, view)
			changed[index] = values
		}
		return changed, nil
	})
}

// rewriteRanks is the shared tail of the two view-order writes: under the
// lock, on a file that checks clean, replace the ranks of the records plan
// names, and commit them as one undoable step.
func (s *Store) rewriteRanks(expected, label string,
	plan func([]record.Record) (map[int]map[string]string, *MutationResult)) MutationResult {

	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if expected != "" && revisionOfSnapshot(before) != expected {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		// Decided under the lock on a file that checks clean, so every stored
		// rank parses and a malformed line can't be skipped and lost.
		if reason, ok := s.createPreflightFailure(); !ok {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{reason}}
			return nil
		}
		records := record.CloneAll(freshRecords(s.org))
		changed, refusal := plan(records)
		if refusal != nil {
			result = *refusal
			return nil
		}
		if len(changed) == 0 {
			result = MutationResult{Status: MutationNoChange}
			return nil
		}
		touched := make([]string, 0, len(changed))
		for index := range records {
			values, rewrite := changed[index]
			if !rewrite {
				continue
			}
			if encoded := ranks.Encode(values); encoded != nil {
				records[index].Set(ranks.Field, encoded)
			} else {
				records[index].Delete(ranks.Field)
			}
			touched = append(touched, records[index].String("id"))
		}
		result = s.commit(before, records, label, "")
		if result.Status == MutationOK {
			result.TouchedIDs = touched
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// orderRefusal checks an order request's shape before any read: the view key,
// how many tasks, their ids, and that none repeats.
func orderRefusal(view string, ids []string) *MutationResult {
	if !ranks.ValidView(view) {
		refusal := viewRefusal()
		return &refusal
	}
	invalid := func(reason string) *MutationResult {
		return &MutationResult{Status: MutationInvalid, Errors: []string{reason},
			FieldErrors: map[string][]string{"task_ids": {reason}}}
	}
	if len(ids) == 0 || len(ids) > ranks.MaxTasks {
		return invalid(fmt.Sprintf("must list 1 to %d tasks", ranks.MaxTasks))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !stableIDPattern.MatchString(id) {
			return invalid(fmt.Sprintf("%q is not a task id", id))
		}
		if seen[id] {
			return invalid(fmt.Sprintf("%s is listed more than once", id))
		}
		seen[id] = true
	}
	return nil
}

func viewRefusal() MutationResult {
	reason := "view " + ranks.ViewRule
	return MutationResult{Status: MutationInvalid, Errors: []string{reason},
		FieldErrors: map[string][]string{"view": {ranks.ViewRule}}}
}
