package store

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// The two decisions.
const (
	ProposalApprove = "approve"
	ProposalReject  = "reject"
)

// ProposalUnreject is the restore verb's action name. It is deliberately NOT a
// third value of the approve/reject vocabulary: those two decide an undecided
// proposal, while this one undoes a decision, with rules of its own.
const ProposalUnreject = "unreject"

// ProposalApproveComplete names the compound decision in a mutation summary. It
// is not a fourth decision the caller may ASK for by name — approve+complete has
// its own entry point — but the summary has to be able to say that the write did
// both, because "approve" alone would understate what changed.
const ProposalApproveComplete = "approve_complete"

// DecideProposal accepts or declines one proposal in a single checked
// transaction.
//
// It is deliberately stricter than an arbitrary state patch, and the two extra
// rules are the reason it exists as its own operation:
//
//   - it only targets PROPOSED tasks, so a decision can never silently move a
//     task that was never proposed; and
//   - a proposal tree is decided LEAVES-FIRST, so approving a parent can never
//     imply approval of the undecided work beneath it.
//
// Approval moves the task to INBOX, rejection to CANCELLED. `notes` are only
// meaningful on a rejection — withdrawal rationale appended to the body in the
// SAME write, so the reason and the decision cannot come apart.
func (s *Store) DecideProposal(id, action string, notes []string, expectedRevision, today string) MutationResult {
	return s.decideProposal(id, action, notes, expectedRevision, today, false, nil)
}

// ApproveAndCompleteProposal accepts a proposal AND completes the accepted task
// in ONE transaction, one journal entry, and one revision check.
//
// It exists because "approve, then complete" is the single most common answer to
// a proposal for work that is already finished, and composing it from two writes
// would give a half-applied result its own reachable state: a second write that
// refuses would leave the proposal accepted-but-open, and `undo` would rewind
// only half of what the user asked for. Rejecting is NOT the same answer — it
// records that the work was declined, which is the wrong history for work that
// was done.
//
// The store invariant that a PROPOSED task can never be completed is untouched:
// the approval lands first, in the working copy, and the completion runs against
// the now-accepted task.
func (s *Store) ApproveAndCompleteProposal(id, expectedRevision, today string) MutationResult {
	return s.decideProposal(id, ProposalApprove, nil, expectedRevision, today, true, nil)
}

// ApproveAndDelegateProposal accepts a proposal AND delegates the accepted task
// in ONE transaction, one journal entry, and one revision check, for the same
// reason ApproveAndCompleteProposal exists: approve-then-delegate composed from
// two writes has a reachable half-applied state and costs two undos.
//
// The accepted task lands in TODO, or WAITING when it goes to a person and
// KeepState is false. Delegating IS the triage, so INBOX would ask its owner to
// triage it a second time.
func (s *Store) ApproveAndDelegateProposal(id, expectedRevision string, delegation ProposalDelegation,
	today string) MutationResult {
	return s.decideProposal(id, ProposalApprove, nil, expectedRevision, today, false, &delegation)
}

// ProposalApproveDelegate names the compound decision in a mutation summary.
const ProposalApproveDelegate = "approve_delegate"

// ProposalDelegation is what an approval delegates the accepted task with:
// the delegate verb's inputs, already normalized by the caller. Agent empty is
// the pool; Note empty is no briefing.
type ProposalDelegation struct {
	Kind      string
	Mode      string
	Agent     string
	Assignee  string
	Note      string
	KeepState bool
}

// request is the delegate verb's request this intent stands for, so the
// marker an approval writes is built by the very plan `delegate` uses.
func (d ProposalDelegation) request(id string) DelegationRequest {
	return DelegationRequest{
		ID: id, Verb: VerbDelegate, Kind: d.Kind, Mode: strings.TrimSpace(d.Mode),
		Assignee: strings.TrimSpace(d.Assignee), Note: strings.TrimSpace(d.Note), SetNote: true,
		Agent: strings.TrimSpace(d.Agent), SetAgent: true,
	}
}

// delegationIntentError holds an approval's delegation to the delegate verb's
// input rules ONCE, before anything is read or written, so a bad intent
// refuses the whole decision with the delegate verb's own sentence.
func (s *Store) delegationIntentError(d *ProposalDelegation, action string, complete bool) *MutationResult {
	if d == nil {
		return nil
	}
	refuse := func(message string) *MutationResult {
		return &MutationResult{Status: MutationInvalid, Errors: []string{message}}
	}
	if action != ProposalApprove {
		return refuse("only an approval can also delegate the task")
	}
	if complete {
		return refuse("a completed task cannot be delegated")
	}
	request := d.request("")
	if message := delegateInputErrorWith(request.Kind, request.Mode, request.Assignee, request.Agent, s.Modes()); message != "" {
		return refuse(message)
	}
	if request.Note != "" {
		if problems := record.DelegationNoteErrors(request.Note); len(problems) > 0 {
			return refuse(problems[0])
		}
	}
	if request.Agent != "" {
		if request.Kind != "agent" {
			return refuse("a named agent belongs to an agent delegation, not a person")
		}
		if message := record.AgentNameError(request.Agent); message != "" {
			return refuse(message)
		}
	}
	return nil
}

// applyProposalDelegation is the delegate half of an approval, written into
// the same working copy the approvals were. Every task decided in this write
// lands in TODO; the ROOTS of the decision (the decided tasks with no decided
// ancestor) carry the marker, and one delegated to a person waits in WAITING
// unless KeepState. Proposed descendants decided with a root are approved and
// stay beneath it, undelegated: the root is the work that was handed over.
//
// A refusal answers with the record index it is about, so a batch can name the
// item.
func (s *Store) applyProposalDelegation(working []record.Record, decided []int, d *ProposalDelegation,
	context patchContext) (int, *MutationResult) {

	ids := make(map[string]bool, len(decided))
	for _, index := range decided {
		ids[working[index].String("id")] = true
	}
	byID := recordsByID(working)
	isRoot := func(index int) bool {
		current := working[index]
		for {
			parent, ok := byID[current.String("parent")]
			if !ok {
				return true
			}
			if ids[parent.String("id")] {
				return false
			}
			current = parent
		}
	}
	ordered := append([]int(nil), decided...)
	sort.Sort(sort.Reverse(sort.IntSlice(ordered)))
	for _, index := range ordered {
		root := isRoot(index)
		target := "TODO"
		if root && d.Kind == "human" && !d.KeepState {
			target = "WAITING"
		}
		applied := patchState(working, index, TextValue(target), context)
		if applied.status != MutationOK {
			return index, &MutationResult{Status: applied.status, Errors: applied.errors, Summary: applied.summary}
		}
		if !root {
			continue
		}
		planned := s.planDelegate(&working[index], d.request(working[index].String("id")))
		if planned.status != MutationOK {
			return index, &MutationResult{Status: planned.status, Errors: planned.errors}
		}
		if marker, present := working[index].Get(DelegationField); present {
			if shape := record.DelegationErrorsWith(decodeAny(marker), s.Modes()); len(shape) > 0 {
				return index, &MutationResult{Status: MutationInvalid, Errors: shape}
			}
		}
	}
	return -1, nil
}

// delegationTargetLabel names where an approval delegated to, for the undo
// step: `clara (research)`, `agent pool (research)`, or a person's address
// with the mode when there is one.
func delegationTargetLabel(d *ProposalDelegation) string {
	mode := strings.TrimSpace(d.Mode)
	if d.Kind == "human" {
		label := strings.TrimSpace(d.Assignee)
		if mode != "" {
			label += " (" + mode + ")"
		}
		return label
	}
	name := strings.TrimSpace(d.Agent)
	if name == "" {
		name = "agent pool"
	}
	if mode == "" {
		mode = record.ModeOpen
	}
	return name + record.DelegationModeLabel(mode)
}

func (s *Store) decideProposal(id, action string, notes []string,
	expectedRevision, today string, complete bool, delegation *ProposalDelegation) MutationResult {

	if action != ProposalApprove && action != ProposalReject {
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"proposal action must be approve or reject"}}
	}
	if refusal := s.delegationIntentError(delegation, action, complete); refusal != nil {
		return *refusal
	}

	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.decisionPreflight(); refusal != nil {
			result = *refusal
			return nil
		}

		records := freshRecords(s.org)
		index, refusal := proposalTarget(records, nil, id, expectedRevision, action)
		if refusal != nil {
			result = *refusal
			return nil
		}
		if refusal := leavesFirstRefusal(records, index, action, nil); refusal != nil {
			result = *refusal
			return nil
		}
		noteText, refusal := decisionNoteText(action, notes)
		if refusal != nil {
			result = *refusal
			return nil
		}
		context, err := s.decisionContext(action, today)
		if err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		title := records[index].String("title")
		working := record.CloneAll(records)
		touched, refusal := applyDecision(working, index, action, noteText, complete, context)
		if refusal != nil {
			result = *refusal
			return nil
		}
		if delegation != nil {
			if _, refusal := s.applyProposalDelegation(working, []int{index}, delegation, context); refusal != nil {
				result = *refusal
				return nil
			}
		}
		if _, err := record.Dump(working); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		summaryAction, target := decisionOutcomeWith(action, complete, delegation)
		result = s.commit(before, working, decisionLabelWith(action, complete, delegation, []string{title}), "")
		if result.Status == MutationOK {
			result.TouchedIDs = touched
			result.Summary = MutationSummary{Action: summaryAction, From: "PROPOSED", To: target}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// MaxProposalBatch is the most proposals one batch decides. The limit is what
// lets a client size a request it knows the server will take: two hundred items
// with their revisions fit the API's 64 KiB body with room for the notes.
const MaxProposalBatch = 200

// ProposalBatchItem is one proposal in a batch, and the revision its caller
// read. An empty revision is no precondition, exactly as on a single decision.
type ProposalBatchItem struct {
	ID               string
	ExpectedRevision string
}

// ProposalBatch is ONE decision made about several proposals: approve them,
// approve and complete them, or reject them, in a single write.
type ProposalBatch struct {
	Action string
	// Complete also completes each accepted task. It belongs to approve alone.
	Complete bool
	Items    []ProposalBatchItem
	// Notes are withdrawal rationale appended to EVERY rejected task's body.
	Notes []string
	// Delegate approves AND delegates in the same write: every decided task
	// lands in TODO and the roots of the batch carry the marker. It belongs to
	// approve alone and excludes Complete.
	Delegate *ProposalDelegation
}

// ProposalRefusal is one item a batch could not decide, and why. Status is the
// status a single decision about that task would have answered with.
type ProposalRefusal struct {
	ID      string
	Status  MutationStatus
	Message string
	// ProposedDescendantIDs is the leaves-first refusal's content: the
	// undecided proposals beneath this one that the batch did not include.
	ProposedDescendantIDs []string
}

// DecideProposals makes one decision about several proposals in ONE checked
// transaction: one write, one journal entry, one store revision.
//
// It exists because a surface that lets its user pick a dozen proposals and
// act on them has no honest way to compose that from single decisions. Twelve
// writes are twelve undo steps, each pinned to a revision the next write
// moves; a refusal halfway through leaves the first half applied; and every
// listener refetches twelve times for one gesture.
//
// The batch is ALL OR NOTHING. Every item is held to the rules a single
// decision is held to — it exists, it is PROPOSED, its revision is the one the
// caller read, and nothing undecided is left beneath it — and one item that
// fails any of them refuses the whole batch with nothing written. The refusal
// names every item that failed (Summary.Refusals), in the order the caller
// listed them; its status is the most fundamental one among them, in the order
// a single decision checks: not found, stale, invalid, conflict.
//
// An id listed more than once is one of those failures, named once. Two
// entries for one task may carry two different revisions, and collapsing them
// would be guessing which read the caller meant.
//
// A batch whose items all pass can still be refused when it is committed: a
// completion that cascades over a task its follow-ups or chain forbid closing
// is the case. That refusal names the items at fault too (batchPlanRefusal),
// and carries no Refusals only when no single item accounts for it.
//
// Leaves-first is asked of the batch as a whole. A proposal beneath a listed
// one counts as undecided only when the batch leaves it out, and the decisions
// are applied deepest record first, so a proposal tree selected whole is
// decided inside the one write whatever order the caller listed it in, while a
// parent whose proposed child the batch leaves out is still refused.
//
// A batch of one writes exactly what the single decision writes, label
// included.
func (s *Store) DecideProposals(batch ProposalBatch, today string) MutationResult {
	action := batch.Action
	if action != ProposalApprove && action != ProposalReject {
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"proposal action must be approve or reject"}}
	}
	if batch.Complete && action != ProposalApprove {
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"only an approval can also complete the task"}}
	}
	if len(batch.Items) == 0 {
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"a batch needs at least one proposal"}}
	}
	if len(batch.Items) > MaxProposalBatch {
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"a batch decides at most " + itoa(MaxProposalBatch) + " proposals"}}
	}
	listed := make(map[string]bool, len(batch.Items))
	repeated := map[string]bool{}
	for _, item := range batch.Items {
		if item.ID == "" {
			return MutationResult{Status: MutationInvalid, Errors: []string{"task id is required"}}
		}
		if listed[item.ID] {
			repeated[item.ID] = true
		}
		listed[item.ID] = true
	}
	noteText, refusal := decisionNoteText(action, batch.Notes)
	if refusal != nil {
		return *refusal
	}
	if refusal := s.delegationIntentError(batch.Delegate, action, batch.Complete); refusal != nil {
		return *refusal
	}

	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.decisionPreflight(); refusal != nil {
			result = *refusal
			return nil
		}

		// Every item is held to every rule against the records as read, and
		// every failure is collected, before anything is applied: a client that
		// hears about one stale row and retries only to hear about the next has
		// been made to do the server's work.
		records := freshRecords(s.org)
		var siblings map[string][]json.RawMessage
		indexes := make([]int, len(batch.Items))
		refusals := []ProposalRefusal{}
		named := map[string]bool{}
		for position, item := range batch.Items {
			if repeated[item.ID] {
				// Named once, where it is first listed, and held to no other
				// rule: which of its entries to hold it to is the thing in doubt.
				if !named[item.ID] {
					named[item.ID] = true
					refusals = append(refusals, ProposalRefusal{
						ID: item.ID, Status: MutationInvalid, Message: "task is listed more than once",
					})
				}
				continue
			}
			index, refusal := proposalTarget(records, &siblings, item.ID, item.ExpectedRevision, action)
			if refusal == nil {
				// A proposal the batch also lists will have been decided by the
				// time this one is, so only the ones it leaves out stand in the way.
				refusal = leavesFirstRefusal(records, index, action, listed)
			}
			if refusal != nil {
				refusals = append(refusals, proposalRefusalOf(item.ID, *refusal))
				continue
			}
			indexes[position] = index
		}
		if len(refusals) > 0 {
			result = proposalBatchRefused(action, batch.Complete, refusals)
			return nil
		}
		context, err := s.decisionContext(action, today)
		if err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		// Deepest first. The file is in DFS pre-order, so a descendant always
		// sits after its ancestor and descending record order IS leaves first:
		// every listed proposal beneath another is decided before it.
		order := make([]int, len(batch.Items))
		for position := range order {
			order[position] = position
		}
		sort.SliceStable(order, func(left, right int) bool {
			return indexes[order[left]] > indexes[order[right]]
		})
		working := record.CloneAll(records)
		touchedBy := make([][]string, len(batch.Items))
		for _, position := range order {
			touched, refusal := applyDecision(working, indexes[position], action, noteText, batch.Complete, context)
			if refusal != nil {
				// A refused apply may have half changed the working copy, so the
				// copy is discarded and this item is the one the refusal names.
				result = proposalBatchRefused(action, batch.Complete,
					[]ProposalRefusal{proposalRefusalOf(batch.Items[position].ID, *refusal)})
				return nil
			}
			touchedBy[position] = touched
		}
		if batch.Delegate != nil {
			if at, refusal := s.applyProposalDelegation(working, indexes, batch.Delegate, context); refusal != nil {
				id := batch.Items[0].ID
				for position, index := range indexes {
					if index == at {
						id = batch.Items[position].ID
					}
				}
				result = proposalBatchRefused(action, false, []ProposalRefusal{proposalRefusalOf(id, *refusal)})
				result.Summary.Action = ProposalApproveDelegate
				return nil
			}
		}
		if _, err := record.Dump(working); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		titles := make([]string, 0, len(batch.Items))
		for _, index := range indexes {
			titles = append(titles, records[index].String("title"))
		}
		summaryAction, target := decisionOutcomeWith(action, batch.Complete, batch.Delegate)
		result = s.commit(before, working, decisionLabelWith(action, batch.Complete, batch.Delegate, titles), "")
		switch {
		case result.Status == MutationOK:
			result.TouchedIDs = batchTouchedIDs(working, batch.Items, touchedBy)
			result.Summary = MutationSummary{Action: summaryAction, From: "PROPOSED", To: target}
		case !result.RolledBack && decisionCommitRefusal(records, working) != nil:
			// The commit refused the plan before it wrote anything, and its
			// refusal judges the whole file. Whose decision it was is worked
			// out here, on the path that has already failed.
			result = batchPlanRefusal(records, batch, indexes, order, noteText, context, result)
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// batchPlanRefusal answers for a batch whose every item passed its own checks
// and whose result the commit still refused: a completion that cascaded DONE
// over a task with follow-ups, say, or over one that repeats by a value a
// newer Tasks wrote. The commit names no task, so each item is
// decided again on a fresh copy of the records, alone but for the listed
// proposals beneath it, which leaves-first decides with it, and the commit's
// question is asked of that copy.
//
// An item is named when its own part of the batch is refused and no listed
// proposal beneath it is: a parent is not blamed for its child's refusal, and
// hears its own verdict once the child's is settled. The sentence is the one a
// single decision about that task answers with.
//
// When no item's part is refused alone, the refusal belongs to the batch as a
// whole. It keeps the commit's sentence and carries no Refusals. Nothing was
// written in either case.
func batchPlanRefusal(records []record.Record, batch ProposalBatch, indexes, order []int,
	noteText string, context patchContext, whole MutationResult) MutationResult {

	refused := make([]*MutationResult, len(batch.Items))
	for _, position := range order {
		index := indexes[position]
		end := subtreeEnd(records, index)
		trial := record.CloneAll(records)
		inherited := false
		var refusal *MutationResult
		// order is deepest first, so the listed proposals beneath this one come
		// before it here exactly as they did in the batch.
		for _, other := range order {
			if indexes[other] < index || indexes[other] >= end {
				continue
			}
			if other != position && refused[other] != nil {
				inherited = true
				break
			}
			if _, refusal = applyDecision(trial, indexes[other], batch.Action, noteText,
				batch.Complete, context); refusal != nil {
				break
			}
		}
		if inherited {
			continue
		}
		if refusal == nil {
			refusal = decisionCommitRefusal(records, trial)
		}
		refused[position] = refusal
	}
	refusals := []ProposalRefusal{}
	for position, refusal := range refused {
		if refusal != nil {
			refusals = append(refusals, proposalRefusalOf(batch.Items[position].ID, *refusal))
		}
	}
	if len(refusals) == 0 {
		summaryAction, _ := decisionOutcome(batch.Action, batch.Complete)
		return MutationResult{
			Status: whole.Status, Errors: whole.Errors,
			Summary: MutationSummary{Action: summaryAction},
		}
	}
	return proposalBatchRefused(batch.Action, batch.Complete, refusals)
}

// decisionCommitRefusal asks the questions the commit asks of a whole file
// before it writes, against the records the decisions were planned from: the
// plan's own rules (follow-ups, chains), then the newer-value guard (ADR 0020),
// which refuses a completion that would close a task repeating by a value a
// newer Tasks wrote, or change such a value, wherever the cascade reaches it.
// It is how a batch tells that the commit refused it before writing, and,
// asked of one item's part, whose part it was.
func decisionCommitRefusal(current, proposed []record.Record) *MutationResult {
	if refusal := planRefusal(proposed); refusal != nil {
		return refusal
	}
	if issue := check.NewerValueProblem(current, proposed); issue != nil {
		return &MutationResult{Status: MutationInvalid, Errors: []string{issue.Message}}
	}
	return nil
}

// proposalRefusalOf restates a single decision's refusal as one item of a
// batch refusal, with a sentence for the two statuses a single decision
// answers without one.
func proposalRefusalOf(id string, refusal MutationResult) ProposalRefusal {
	message := refusal.FirstError()
	if message == "" {
		switch refusal.Status {
		case MutationNotFound:
			message = "no live task with that id"
		case MutationStale:
			message = "task changed after it was loaded"
		default:
			message = "task cannot be decided"
		}
	}
	return ProposalRefusal{
		ID: id, Status: refusal.Status, Message: message,
		ProposedDescendantIDs: refusal.Summary.ProposedDescendantIDs,
	}
}

// proposalRefusalOrder ranks the statuses a batch refusal can carry by how
// fundamental they are, which is the order a single decision checks them in. A
// missing or stale task means the caller's picture is out of date, and that is
// worth hearing before a rule the picture was judged against.
var proposalRefusalOrder = []MutationStatus{
	MutationNotFound, MutationStale, MutationInvalid, MutationConflict,
}

// proposalBatchRefused is the batch's refusal: nothing written, every refused
// item named, and the status of the most fundamental failure among them.
func proposalBatchRefused(action string, complete bool, refusals []ProposalRefusal) MutationResult {
	status := refusals[0].Status
	rank := len(proposalRefusalOrder)
	for _, refusal := range refusals {
		for position, candidate := range proposalRefusalOrder {
			if refusal.Status == candidate && position < rank {
				status, rank = candidate, position
			}
		}
	}
	messages := make([]string, 0, len(refusals))
	for _, refusal := range refusals {
		messages = append(messages, refusal.ID+": "+refusal.Message)
	}
	summaryAction, _ := decisionOutcome(action, complete)
	return MutationResult{
		Status: status, Errors: messages,
		Summary: MutationSummary{Action: summaryAction, Refusals: refusals},
	}
}

// batchTouchedIDs is every task the batch changed: the decided proposals in
// the order the caller listed them, then anything else a completion cascaded
// over, in file order.
func batchTouchedIDs(working []record.Record, items []ProposalBatchItem, touchedBy [][]string) []string {
	ids := make([]string, 0, len(items))
	listed := make(map[string]bool, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
		listed[item.ID] = true
	}
	cascaded := map[string]bool{}
	for _, touched := range touchedBy {
		for _, id := range touched {
			if !listed[id] {
				cascaded[id] = true
			}
		}
	}
	if len(cascaded) == 0 {
		return ids
	}
	for _, parsed := range working {
		if id := parsed.String("id"); cascaded[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

// -- the steps one decision and a batch of them share -------------------------
//
// A batch is the same decision made about several proposals, so every rule
// below is written once and both transactions call it. Each step answers with a
// refusal in the single decision's own shape; the batch wraps that refusal per
// item rather than restating the rule.

// decisionPreflight is the gate every decision passes before it reads a
// record: a schema this build implements, and a file that validates.
func (s *Store) decisionPreflight() *MutationResult {
	if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
		return refusal
	}
	preflight := check.CheckWith(s.org, s.checkOptions())
	if preflight.OK() {
		return nil
	}
	messages := []string{}
	for _, entry := range preflight.Errors {
		messages = append(messages, entry.Message)
	}
	return &MutationResult{Status: MutationStoreInvalid, Errors: messages}
}

// proposalTarget finds the proposal a decision names and holds it to the
// revision its caller read. It reads the records AS THEY WERE READ, never a
// working copy: a precondition is a statement about what the caller saw.
//
// siblings caches the sibling index across the items of a batch; a nil pointer
// builds it for this one call.
func proposalTarget(records []record.Record, siblings *map[string][]json.RawMessage,
	id, expectedRevision, action string) (int, *MutationResult) {

	if id == "" {
		return -1, &MutationResult{Status: MutationInvalid, Errors: []string{"task id is required"}}
	}
	if expectedRevision != "" {
		if _, ok := revisionParts(expectedRevision); !ok {
			return -1, &MutationResult{Status: MutationInvalid,
				Errors: []string{"malformed expected_revision"}}
		}
	}
	index := locateStableIndex(records, id)
	if index < 0 {
		return -1, &MutationResult{Status: MutationNotFound}
	}
	if expectedRevision != "" {
		var byParent map[string][]json.RawMessage
		if siblings == nil {
			byParent = siblingIDsByParent(records)
		} else {
			if *siblings == nil {
				*siblings = siblingIDsByParent(records)
			}
			byParent = *siblings
		}
		current, err := taskRevision(records, index, byParent)
		if err != nil {
			return -1, &MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
		}
		// The decision writes `state`, so the lifecycle component is in
		// scope alongside the task's own fields — exactly the pair a
		// changeset carrying one state change would compare.
		if status := changesetRevisionError(current, expectedRevision,
			[]Change{{Field: FieldState}}); status != "" {
			return -1, &MutationResult{Status: status}
		}
	}

	from := records[index].String("state")
	if !contains(check.ProposedStates, from) {
		return -1, &MutationResult{
			Status: MutationInvalid, Errors: []string{"task is " + from + ", not PROPOSED"},
			Summary: MutationSummary{Action: action, From: from},
		}
	}
	return index, nil
}

// leavesFirstRefusal is the rule that a proposal tree is decided leaves first:
// a proposal with an undecided proposal beneath it cannot be decided yet.
//
// deciding names the proposals the same write also decides. A batch applies its
// decisions deepest record first, so a listed proposal beneath this one is no
// longer undecided when this one's turn comes; only the proposals the write
// leaves out stand in the way. A single decision passes nil.
func leavesFirstRefusal(records []record.Record, index int, action string,
	deciding map[string]bool) *MutationResult {

	end := subtreeEnd(records, index)
	proposedDescendants := []string{}
	for position := index + 1; position < end; position++ {
		if records[position].String("type") == "task" &&
			contains(check.ProposedStates, records[position].String("state")) &&
			!deciding[records[position].String("id")] {
			proposedDescendants = append(proposedDescendants, records[position].String("id"))
		}
	}
	if len(proposedDescendants) == 0 {
		return nil
	}
	return &MutationResult{
		Status: MutationConflict, Errors: []string{"decide proposed descendants first"},
		Summary: MutationSummary{Action: action, ProposedDescendantIDs: proposedDescendants},
	}
}

// decisionNoteText is the withdrawal rationale a reject appends, joined.
func decisionNoteText(action string, notes []string) (string, *MutationResult) {
	if len(notes) > 0 && action != ProposalReject {
		return "", &MutationResult{Status: MutationInvalid,
			Errors: []string{"notes are only allowed when rejecting a proposal"}}
	}
	noteText, ok := proposalNoteText(notes)
	if !ok {
		return "", &MutationResult{Status: MutationInvalid,
			Errors: []string{"reject notes must be valid UTF-8 text"}}
	}
	return noteText, nil
}

func (s *Store) decisionContext(action, today string) (patchContext, error) {
	context, err := s.patchContext(PatchRequest{Today: today})
	if err != nil {
		return patchContext{}, err
	}
	// Approval is the one write allowed to leave an accepted task under a
	// still-proposed ancestor: the tree is decided leaves-first, so the
	// parent's own approval is the very next step.
	context.allowProposedAncestor = action == ProposalApprove
	return context, nil
}

// applyDecision writes one decision into the working copy and answers with the
// ids it changed. A refusal may leave the working copy half changed, which is
// why a caller discards the copy rather than committing after one.
func applyDecision(working []record.Record, index int, action, noteText string,
	complete bool, context patchContext) ([]string, *MutationResult) {

	_, target := decisionOutcome(action, false)
	applied := patchState(working, index, TextValue(target), context)
	if applied.status != MutationOK {
		return nil, &MutationResult{Status: applied.status, Errors: applied.errors,
			Summary: applied.summary}
	}
	// The decline marker lands in the SAME write as the state change, which is
	// the whole reason it exists: CANCELLED alone cannot say whether a task was
	// abandoned mid-flight or declined at review, and `list --rejected` /
	// `unreject` both need that distinction to be a fact in the file rather
	// than a guess from history.
	if action == ProposalReject {
		working[index].SetDefault("rejected", record.RawString(context.today.ISO()))
	}
	if noteText != "" {
		working[index].SetOptional("body",
			record.RawString(appendBody(working[index].String("body"), noteText)))
	}
	touched := []string{working[index].String("id")}
	if complete {
		// The task is INBOX in the working copy now, so this is an ordinary
		// completion — the "approve before completing" invariant holds, and the
		// DONE cascade over any accepted descendants comes with it.
		finished := patchState(working, index, TextValue("DONE"), context)
		if finished.status != MutationOK {
			return nil, &MutationResult{Status: finished.status, Errors: finished.errors,
				Summary: finished.summary}
		}
		// A recurring task does not COMPLETE: patchState rolls its anchor
		// forward and leaves it open. Approve+complete has no coherent
		// meaning there — the caller asked for one finished task and would
		// get an open INBOX occurrence — so it is refused rather than
		// reported under a name that would be a lie. Nothing is committed,
		// so the proposal is untouched.
		//
		// `check` now forbids a recurring PROPOSED task outright, so a file
		// carrying one is refused by this transaction's own preflight before
		// reaching here. This guard is what keeps that a REFUSAL rather than
		// a silent lie if the preflight is ever narrowed: the alternative is
		// committing a rolled-forward, still-open task and reporting DONE.
		if finished.summary.Action == ActionRecurrenceAdvanced {
			return nil, &MutationResult{Status: MutationInvalid,
				Errors: []string{"remove recurrence before approving as done"}}
		}
		touched = finished.touchedIDs
	}
	return touched, nil
}

// decisionOutcome names what a decision did: the summary's action and the
// state the proposal ends in.
func decisionOutcome(action string, complete bool) (summaryAction, target string) {
	switch {
	case complete:
		return ProposalApproveComplete, "DONE"
	case action == ProposalApprove:
		return ProposalApprove, "INBOX"
	}
	return ProposalReject, "CANCELLED"
}

// decisionOutcomeWith is decisionOutcome for a decision that may also
// delegate. A delegated approval ends in TODO, or WAITING for a person.
func decisionOutcomeWith(action string, complete bool, delegation *ProposalDelegation) (string, string) {
	if delegation == nil {
		return decisionOutcome(action, complete)
	}
	if delegation.Kind == "human" && !delegation.KeepState {
		return ProposalApproveDelegate, "WAITING"
	}
	return ProposalApproveDelegate, "TODO"
}

// decisionLabelWith names the undo step of a decision that may also delegate:
// `approve and delegate proposal: <title> → clara (research)`, or
// `approve and delegate 3 proposals → clara (research)`.
func decisionLabelWith(action string, complete bool, delegation *ProposalDelegation, titles []string) string {
	if delegation == nil {
		return decisionLabel(action, complete, titles)
	}
	target := " → " + delegationTargetLabel(delegation)
	if len(titles) == 1 {
		return "approve and delegate proposal: " + titles[0] + target
	}
	return "approve and delegate " + itoa(len(titles)) + " proposals" + target
}

// decisionLabel names the undo step. One proposal is named by its title; a
// batch says how many it decided, because "approve proposal: Renew the
// passport" undoing twelve decisions is a surprise the history line should
// have prevented.
func decisionLabel(action string, complete bool, titles []string) string {
	verb := action
	if complete {
		verb = "approve + complete"
	}
	if len(titles) == 1 {
		return verb + " proposal: " + titles[0]
	}
	return verb + " " + itoa(len(titles)) + " proposals"
}

// UnrejectProposal returns one declined proposal to PROPOSED, in place.
//
// This is the inverse of a reject, not a re-capture: the row keeps its id, its
// title, its body — including the withdrawal note the reject appended, which is
// history and not a mistake — and its links. Nothing is created, so nothing can
// acquire a second id for work that already has one.
//
// It targets only a CANCELLED task carrying the `rejected` marker. An ordinary
// cancellation was never a proposal decision, and putting it back into the
// approval queue would be inventing review intent that never existed.
func (s *Store) UnrejectProposal(id, expectedRevision, today string) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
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

		records := freshRecords(s.org)
		index := locateStableIndex(records, id)
		if index < 0 {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}
		if expectedRevision != "" {
			current, err := taskRevision(records, index, siblingIDsByParent(records))
			if err != nil {
				result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
				return nil
			}
			if status := changesetRevisionError(current, expectedRevision,
				[]Change{{Field: FieldState}}); status != "" {
				result = MutationResult{Status: status}
				return nil
			}
		}

		from := records[index].String("state")
		if from != "CANCELLED" || records[index].String("rejected") == "" {
			result = MutationResult{
				Status:  MutationInvalid,
				Errors:  []string{"task is " + from + ", not a rejected proposal"},
				Summary: MutationSummary{Action: ProposalUnreject, From: from},
			}
			return nil
		}

		context, err := s.patchContext(PatchRequest{Today: today})
		if err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}
		title := records[index].String("title")
		working := record.CloneAll(records)
		// patchState carries the rest: it clears `closed`, drops the decline
		// marker on the way out of CANCELLED, and enforces the PROPOSED rules —
		// no recurrence, no delegation, no accepted descendants — so a restore
		// cannot produce a file `check` would reject.
		applied := patchState(working, index, TextValue("PROPOSED"), context)
		if applied.status != MutationOK {
			result = MutationResult{Status: applied.status, Errors: applied.errors,
				Summary: applied.summary}
			return nil
		}
		if _, err := record.Dump(working); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		result = s.commit(before, working, "unreject proposal: "+title, "")
		if result.Status == MutationOK {
			result.TouchedIDs = []string{id}
			result.Summary = MutationSummary{Action: ProposalUnreject, From: "CANCELLED", To: "PROPOSED"}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// proposalNoteText joins reject notes the way `propose` joins repeatable
// `--note` values. It reports ok=false when any note is not valid UTF-8, which
// is a typed refusal rather than a store that quietly accepts bytes no reader
// can decode.
func proposalNoteText(notes []string) (string, bool) {
	if len(notes) == 0 {
		return "", true
	}
	for _, note := range notes {
		if !utf8.ValidString(note) {
			return "", false
		}
	}
	return strings.Join(notes, "\n"), true
}

// appendBody appends one line to an existing body, or starts one.
func appendBody(body, line string) string {
	if body == "" {
		return line
	}
	return body + "\n" + line
}
