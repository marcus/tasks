package store

import (
	"slices"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/temporal"
)

// ChainStep describes the wait AFTER this task, including the final wait
// before the cycle returns to its first member.
type ChainStep struct {
	ID        string
	DelayDays int
}

type ChainChange struct {
	ID               string
	Steps            []ChainStep
	Dissolve         bool
	Once             bool
	ExpectedRevision string
}

func chainInvalid(reason string) MutationResult {
	return MutationResult{Status: MutationInvalid, Errors: []string{reason}}
}

// ChangeChain owns all membership changes. A list-wide revision guards the
// previously observed membership and eligibility of every step at once.
func (s *Store) ChangeChain(change ChainChange, today temporal.Date) MutationResult {
	if change.ExpectedRevision == "" {
		return chainInvalid("a store revision is required")
	}
	var result MutationResult
	err := s.withLock(func() error {
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		if change.ExpectedRevision != revisionOfSnapshot(before) {
			result = MutationResult{Status: MutationStale, Errors: []string{"the task list changed. Reload before editing the chain."}}
			return nil
		}
		if before.Org == nil {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}
		source := record.Parse([]byte(*before.Org))
		if verdict := check.CheckParsedWith(source, s.checkOptions()); !verdict.OK() {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{verdict.Errors[0].Message}}
			return nil
		}
		working := record.CloneAll(source.Records)
		result = planChain(working, change, today)
		if !result.OK() {
			return nil
		}

		ids := result.TouchedIDs
		if slices.EqualFunc(working, source.Records, func(a, b record.Record) bool {
			return stampSemantics(a) == stampSemantics(b)
		}) {
			snapshot, revision := s.readAfterWrite()
			result = MutationResult{Status: MutationNoChange, ReadSnapshot: snapshot, StoreRevision: revision}
		} else {
			label := "set chain: "
			if change.Dissolve {
				label = "remove chain: "
			}
			result = s.commit(before, working, label+change.ID, "")
		}
		if result.OK() {
			result.TouchedIDs = ids
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// ChainIDs returns the remaining steps in display order, starting at the
// current task even when the caller selected a waiting or terminal member.
func (s *Snapshot) ChainIDs(member string) []string { return chainIDs(s.liveRecords, member) }

func chainIDs(records []record.Record, member string) []string {
	links := make(map[string]record.ChainLink)
	previous := make(map[string]string)
	for _, row := range records {
		if link := row.Chain(); link != nil {
			id := row.String("id")
			links[id] = *link
			if link.NextID != "" {
				previous[link.NextID] = id
			}
		}
	}
	// Bound both walks for callers reading an unchecked snapshot.
	first := member
	for hops := 0; !links[first].Active; hops++ {
		if first == "" || hops >= len(links) {
			return nil
		}
		first = previous[first]
	}
	ids := []string{first}
	for id := links[first].NextID; id != "" && id != first; id = links[id].NextID {
		if len(ids) >= len(links) {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

// The preflight has already proved every existing chain complete. Detach the
// old members on the working copy first, releasing only chain-owned holds.
// This allows a host to add, remove or reorder future steps in one edit.
func planChain(records []record.Record, change ChainChange, today temporal.Date) MutationResult {
	index := make(map[string]int)
	for i, row := range records {
		if row.String("type") == "task" {
			index[row.String("id")] = i
		}
	}
	first, ok := index[change.ID]
	if !ok {
		return MutationResult{Status: MutationNotFound}
	}
	old := []string{}
	if records[first].Has("chain") {
		if !change.Dissolve && !records[first].Chain().Active {
			return chainInvalid("edit the chain starting at its current step")
		}
		old = chainIDs(records, change.ID)
		for _, id := range old {
			row := &records[index[id]]
			link := row.Chain()
			row.Delete("chain")
			if !link.Active {
				row.SetOptional("tags", record.RawStrings(withoutTag(semanticTags(*row), DeferTag)))
			}
		}
	}
	if change.Dissolve {
		if len(old) == 0 || len(change.Steps) > 0 {
			return chainInvalid("select a member of the chain to remove")
		}
		return MutationResult{Status: MutationOK, TouchedIDs: old}
	}
	if len(change.Steps) < 2 || change.Steps[0].ID != change.ID {
		return chainInvalid("supply at least two different tasks, current step first")
	}

	ids := make([]string, 0, len(change.Steps))
	for i, step := range change.Steps {
		pos, ok := index[step.ID]
		if !ok {
			return MutationResult{Status: MutationNotFound}
		}
		row := &records[pos]
		if row.Has("chain") {
			return chainInvalid("each task may appear only once and in one chain")
		}
		if !validChainDelay(today, step.DelayDays) {
			return chainInvalid("each delay must be a nonnegative number of days within the supported calendar")
		}
		tags := semanticTags(*row)
		if contains(tags, DeferTag) {
			return chainInvalid("activate tasks on hold before adding them to a chain")
		}
		if i > 0 {
			row.Set("tags", record.RawStrings(append(tags, DeferTag)))
		}
		link := record.ChainLink{DelayDays: step.DelayDays, Active: i == 0, Repeating: !change.Once}
		if i+1 < len(change.Steps) || link.Repeating {
			link.NextID = change.Steps[(i+1)%len(change.Steps)].ID
		} else if step.DelayDays != 0 {
			return chainInvalid("the last step of a one-time chain has no delay")
		}
		row.Set("chain", link.JSON())
		ids = append(ids, step.ID)
	}
	return MutationResult{Status: MutationOK, TouchedIDs: ids}
}

func validChainDelay(today temporal.Date, days int) bool {
	return days >= 0 && days <= record.MaxChainDays && today.AddDays(days).Year <= 9999
}

// A DONE advances both records inside patchState's existing transaction.
// Waiting steps have no guessed dates. The successor starts relative to the
// actual day of completion in the user's timezone, even on a late completion.
func advanceChain(records []record.Record, index int, context patchContext) patchOutcome {
	current := &records[index]
	link := current.Chain()
	if link == nil || !link.Active {
		return patchInvalid("complete the current step of the chain first")
	}
	if issue := check.ChainProblem(records); issue != nil {
		return patchInvalid(issue.Message)
	}
	if !validChainDelay(context.today, link.DelayDays) {
		return patchInvalid("next step exceeds the supported calendar")
	}
	next := &records[locateStableIndex(records, link.NextID)]
	successor := next.Chain()

	if link.Repeating {
		link.Active = false
		current.Set("chain", link.JSON())
		current.Set("tags", record.RawStrings(append(semanticTags(*current), DeferTag)))
		current.Delete("scheduled")
		current.Delete("scheduled_time")
		current.SetString("body", appendBodyLine(current.String("body"), "- Did ["+context.today.ISO()+"]."))
	} else {
		// A one-time step leaves the chain before normal closure. Nothing
		// points back to it, so it can be archived independently.
		current.Delete("chain")
		if closed := patchState(records, index, TextValue("DONE"), context); closed.status != MutationOK {
			return closed
		}
	}

	if successor.NextID == "" {
		next.Delete("chain")
	} else {
		successor.Active = true
		next.Set("chain", successor.JSON())
	}
	next.SetOptional("tags", record.RawStrings(withoutTag(semanticTags(*next), DeferTag)))
	next.SetString("scheduled", context.today.AddDays(link.DelayDays).ISO())
	if next.String("state") == "INBOX" {
		next.SetString("state", "TODO")
	}
	return patchOutcome{status: MutationOK, touchedIDs: []string{current.String("id"), link.NextID}}
}

// ContainsFollowups reports whether a section or parent contains active chains, flows or weather holds.
func (s *Snapshot) ContainsFollowups(id string) bool {
	index := locateStableIndex(s.liveRecords, id)
	return index >= 0 && hasFollowups(s.liveRecords[index:subtreeEnd(s.liveRecords, index)])
}

func hasFollowups(records []record.Record) bool {
	return slices.ContainsFunc(records, func(row record.Record) bool { return row.Has("chain") || row.Has("flow") || row.Has("weather_hold") })
}
