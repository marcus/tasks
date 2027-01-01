package application

import (
	"errors"
	"strings"

	"github.com/marcus/tasks/internal/store"
)

// PrepareUpdate resolves all fields against one checked snapshot, under the
// same exclusive lock as the revision checks and the single undo step.
func (a *Application) PrepareUpdate(prepare func(*store.Snapshot) (store.Changeset, error)) (Outcome, error) {
	writer, ok := a.store().(interface {
		ApplyPreparedChangeset(func(*store.Snapshot) (store.Changeset, error)) (store.MutationResult, error)
	})
	if !ok {
		return unsupported("apply a task changeset"), nil
	}
	result, err := writer.ApplyPreparedChangeset(prepare)
	return Outcome{MutationResult: result}, err
}

// Patch is one single-field command — the Go shape of lib/tasks/task_patch.rb.
//
// A single-field command keeps the field-owned expectation while sharing the
// store transaction a whole-task changeset uses. That is what lets an editor
// save one field without turning an unrelated concurrent edit into a whole-task
// conflict.
//
// Expected is the baseline the caller read before deciding. Ruby carries it
// inside an EditSnapshot that also holds every other field and the task's
// revision; here it is the one value the conflict check actually compares,
// which is also the only value the store publishes for the purpose.
type Patch struct {
	ID       string
	Field    store.PatchField
	Value    string
	Expected string
	// HistoryLabel names the undo step. Empty means the store's default.
	HistoryLabel string
	// CoalesceKey merges this write into a neighbouring journal entry — the
	// editor-session behavior, where a burst of field saves is one undo step.
	CoalesceKey string
	// Typed carries the value's REAL shape for the fields a string cannot
	// express: `deferred` (a bool) and `contexts`/`tags` (ordered lists).
	//
	// When it is set, Value is ignored. Both spellings exist because the CLI
	// and the API only ever send text, and making them construct a typed value
	// would be ceremony; the editor genuinely cannot.
	Typed *store.PatchValue
}

// TypedPatch builds a patch carrying a value shape a string cannot express.
func TypedPatch(id string, field store.PatchField, value store.PatchValue,
	expected, label, coalesceKey string) Patch {

	return Patch{
		ID: id, Field: field, Expected: expected, HistoryLabel: label,
		CoalesceKey: coalesceKey, Typed: &value,
	}
}

// Baseline is the value a caller reads before proposing a patch, and false when
// the task or the field has none.
//
// It is exported because the conflict check is only meaningful when the SAME
// expression produces the value on both sides of the decision.
func (a *Application) Baseline(id string, field store.PatchField) (string, bool, error) {
	target := a.store()
	if !PatchFieldSupported(target, field) {
		return "", false, nil
	}
	value, found := target.ExpectedFor(id, field)
	if found {
		return value, true, nil
	}
	if locker, ok := target.(interface{ LastLockError() string }); ok {
		if message := locker.LastLockError(); message != "" {
			return "", false, errors.New(message)
		}
	}
	return "", false, nil
}

// PatchTask applies one field-owned semantic change.
func (a *Application) PatchTask(patch Patch, operation *OperationContext) Outcome {
	if trimmed(patch.ID) == "" {
		return invalid("task id is required")
	}
	target := a.store()
	if !PatchFieldSupported(target, patch.Field) {
		return unsupported("patch the " + string(patch.Field) + " field")
	}
	today := a.today(operation)
	if patch.Typed != nil {
		patcher, ok := target.(TypedPatcher)
		if !ok {
			return unsupported("patch the " + string(patch.Field) + " field with a typed value")
		}
		return Outcome{MutationResult: patcher.Patch(store.PatchRequest{
			ID: patch.ID, Field: patch.Field, Value: *patch.Typed,
			Expected: patch.Expected, Label: patch.HistoryLabel, Today: today,
			CoalesceKey: patch.CoalesceKey,
		})}
	}
	if patch.CoalesceKey != "" {
		if patcher, ok := target.(CoalescingPatcher); ok {
			return Outcome{MutationResult: patcher.PatchTaskCoalesced(
				patch.ID, patch.Field, patch.Value, patch.Expected,
				patch.HistoryLabel, today, patch.CoalesceKey)}
		}
	}
	return Outcome{MutationResult: target.PatchTask(
		patch.ID, patch.Field, patch.Value, patch.Expected, patch.HistoryLabel, today)}
}

// DeleteTask is the undoable hard delete of one live task.
//
// A task with descendants requires Cascade. Both optional revision checks
// run under the store lock in the same transaction as the deletion.
func (a *Application) DeleteTask(command DeleteCommand, _ *OperationContext) Outcome {
	if trimmed(command.ID) == "" {
		return invalid("task id is required")
	}
	writer, ok := a.store().(Deleter)
	if !ok {
		return unsupported("delete a task")
	}
	return Outcome{MutationResult: writer.DeleteTaskAt(
		command.ID, command.Cascade, command.ExpectedRevision, command.HistoryLabel, command.ExpectedStoreRevision)}
}

// ApproveTask accepts a proposal.
func (a *Application) ApproveTask(id, expectedRevision string, operation *OperationContext) Outcome {
	return a.DecideProposal(ProposalDecision{
		ID: id, Action: ProposalApprove, ExpectedRevision: expectedRevision,
	}, operation)
}

// ApproveAndCompleteTask accepts a proposal and completes the accepted task in a
// SINGLE undoable step — the answer to "this was worth doing, and it is already
// done", which approve-then-complete can only spell as two writes and rejecting
// spells as a decline that never happened.
//
// It is one application command rather than two calls from a surface on purpose:
// a partial failure must leave the proposal exactly as it was, and `undo` must
// put it back as PROPOSED in one step.
func (a *Application) ApproveAndCompleteTask(id, expectedRevision string, operation *OperationContext) Outcome {
	if trimmed(id) == "" {
		return invalid("task id is required")
	}
	writer, ok := a.store().(ProposalApproveCompleter)
	if !ok {
		return unsupported("approve and complete a proposal")
	}
	return Outcome{MutationResult: writer.ApproveAndCompleteProposal(
		id, expectedRevision, a.today(operation))}
}

// RejectTask declines a proposal into CANCELLED. Notes append withdrawal
// rationale to the body in the same write — the application-level mirror of the
// repeatable CLI `reject --note`.
func (a *Application) RejectTask(id, expectedRevision string, notes []string, operation *OperationContext) Outcome {
	return a.DecideProposal(ProposalDecision{
		ID: id, Action: ProposalReject, ExpectedRevision: expectedRevision, Notes: notes,
	}, operation)
}

// UnrejectTask restores a declined proposal to PROPOSED in place, keeping its id
// and everything it was captured with. It is the undo of a decision rather than
// a third decision, so it has its own seam rather than a third ProposalAction.
func (a *Application) UnrejectTask(id, expectedRevision string, operation *OperationContext) Outcome {
	if trimmed(id) == "" {
		return invalid("task id is required")
	}
	writer, ok := a.store().(ProposalUnrejecter)
	if !ok {
		return unsupported("restore a rejected proposal")
	}
	return Outcome{MutationResult: writer.UnrejectProposal(id, expectedRevision, a.today(operation))}
}

// DecideProposal is the typed decision seam both verbs share.
//
// A malformed decision is a REFUSAL rather than a panic. Ruby raises
// ArgumentError from the command constructor and the application rescues it
// into an :invalid result; the rescue is the behavior that matters, so this
// build simply never raises.
func (a *Application) DecideProposal(decision ProposalDecision, operation *OperationContext) Outcome {
	if messages := decision.validate(); len(messages) > 0 {
		return invalid(messages...)
	}
	if decision.Delegate != nil {
		if decision.Action != ProposalApprove {
			return invalid("only an approval can also delegate the task")
		}
		// The same rule an ordinary approval and a batch hold notes to: they
		// are reject's withdrawal rationale, never silently dropped.
		if len(decision.Notes) > 0 {
			return invalid("notes are only allowed when rejecting a proposal")
		}
		delegation := a.proposalDelegation(*decision.Delegate)
		writer, ok := a.store().(ProposalApproveDelegator)
		if !ok {
			return unsupported("approve and delegate a proposal")
		}
		return Outcome{MutationResult: writer.ApproveAndDelegateProposal(
			decision.ID, decision.ExpectedRevision, delegation, a.today(operation))}
	}
	writer, ok := a.store().(ProposalDecider)
	if !ok {
		return unsupported("decide a proposal")
	}
	return Outcome{MutationResult: writer.DecideProposal(
		decision.ID, string(decision.Action), copyOf(decision.Notes),
		decision.ExpectedRevision, a.today(operation))}
}

// proposalDelegation normalizes an approval's delegation the way the delegate
// verb normalizes its own inputs: the kind inferred from an assignee, the
// clearing words for note and agent. The store then holds it to the delegate
// verb's rules, including that only a named agent may be left without a mode.
func (a *Application) proposalDelegation(intent DelegationIntent) store.ProposalDelegation {
	kind := strings.TrimSpace(intent.Kind)
	if kind == "" {
		kind = "agent"
		if strings.TrimSpace(intent.Assignee) != "" {
			kind = "human"
		}
	}
	note := DelegationCommand{Note: intent.Note}.normalizedNote()
	agent := normalizeAgentName(intent.Agent)
	return store.ProposalDelegation{
		Kind: kind, Mode: strings.TrimSpace(intent.Mode), Agent: agent, Assignee: intent.Assignee,
		Note: note, KeepState: intent.KeepState,
	}
}

// DecideProposals makes one decision about several proposals in a single
// write — the seam `tasks approve <ref>...`, `tasks reject <ref>...` and
// `POST /proposals/decisions` share.
//
// Everything that makes the batch safe is the store's: all or nothing, each
// item held to its own revision, leaves first across the whole batch, one
// journal entry. What a refused batch could not decide is in the outcome's
// Summary.Refusals, item by item.
func (a *Application) DecideProposals(batch ProposalBatch, operation *OperationContext) Outcome {
	if messages := batch.validate(); len(messages) > 0 {
		return invalid(messages...)
	}
	writer, ok := a.store().(ProposalBatchDecider)
	if !ok {
		return unsupported("decide several proposals in one write")
	}
	items := make([]store.ProposalBatchItem, 0, len(batch.Items))
	for _, item := range batch.Items {
		items = append(items, store.ProposalBatchItem{
			ID: item.ID, ExpectedRevision: item.ExpectedRevision,
		})
	}
	request := store.ProposalBatch{
		Action: string(batch.Action), Complete: batch.Complete,
		Items: items, Notes: copyOf(batch.Notes),
	}
	if batch.Delegate != nil {
		delegation := a.proposalDelegation(*batch.Delegate)
		request.Delegate = &delegation
	}
	return Outcome{MutationResult: writer.DecideProposals(request, a.today(operation))}
}

// -- the list-wide operations the TUI drives ------------------------------------
//
// Each is a thin pass-through to an optional store capability, in the same
// shape as every other application operation: a typed refusal when the store
// cannot do it, never a silently different behavior.

// ArchivePreview is what a sweep would move right now.
func (a *Application) ArchivePreview(operation *OperationContext) (store.ArchivePreview, bool) {
	sweeper, ok := a.store().(ArchiveSweeper)
	if !ok {
		return store.ArchivePreview{}, false
	}
	return sweeper.ArchivePreviewFor(a.today(operation)), true
}

// ArchiveSweep moves every fully closed subtree to the archive file, pinned to
// the preview the caller showed the user.
func (a *Application) ArchiveSweep(expected *store.ArchivePreview,
	operation *OperationContext) (ArchiveOutcome, bool) {

	target := a.store()
	sweeper, ok := target.(ArchiveSweeper)
	if !ok {
		return ArchiveOutcome{}, false
	}
	outcome := ArchiveOutcome{ArchiveResult: sweeper.ArchiveSweep(a.today(operation), expected)}
	// A sweep that wrote and rolled back reports only `Failed`; the REASON is
	// recorded on the store, and it is the only evidence the write happened at
	// all — the files look identical either way.
	if outcome.Failed {
		if writer, hasRollback := target.(ProjectWriter); hasRollback {
			outcome.RollbackReason, outcome.RollbackStage = writer.LastRollback()
		}
	}
	return outcome, true
}

// ArchiveOutcome is a sweep plus the rollback record a failed one leaves.
type ArchiveOutcome struct {
	store.ArchiveResult
	RollbackReason string
	RollbackStage  store.RollbackStage
}

// HistoryStep applies one undo (-1) or redo (+1).
func (a *Application) HistoryStep(delta int) (store.HistoryOutcome, string, bool) {
	stepper, ok := a.store().(HistoryStepper)
	if !ok {
		return "", "", false
	}
	outcome, label := stepper.HistoryStep(delta)
	return outcome, label, true
}

// HistoryPeek is the next undo and redo labels plus the revision they apply to.
func (a *Application) HistoryPeek() (store.HistoryPeek, bool) {
	planner, ok := a.store().(HistoryPlanner)
	if !ok {
		return store.HistoryPeek{}, false
	}
	return planner.PeekHistory(), true
}

// GuardedHistoryStep applies one undo (-1) or redo (+1) only while the store is
// still at expectedRevision. An empty expectedRevision is unguarded.
func (a *Application) GuardedHistoryStep(delta int, expectedRevision string) (store.HistoryStepResult, bool) {
	planner, ok := a.store().(HistoryPlanner)
	if !ok {
		return store.HistoryStepResult{}, false
	}
	return planner.GuardedHistoryStep(delta, expectedRevision), true
}

// ArchiveSweepMatching sweeps only while the preview still carries the
// fingerprint a caller was shown.
//
// A remote caller holds a fingerprint, not a preview value, so this composes
// the two halves the store already guarantees: a fresh preview is compared
// against the fingerprint here, and then handed to ArchiveSweep, which
// re-plans under the exclusive lock and refuses if anything moved since that
// preview. Together they refuse any sweep whose moved set differs from the one
// the fingerprint names — including one prepared either side of local
// midnight, since the day stamp is part of the fingerprint.
func (a *Application) ArchiveSweepMatching(fingerprint string, operation *OperationContext) (ArchiveOutcome, bool) {
	preview, supported := a.ArchivePreview(operation)
	if !supported {
		return ArchiveOutcome{}, false
	}
	if preview.Unavailable != "" {
		return ArchiveOutcome{ArchiveResult: store.ArchiveResult{
			Refusal: store.ArchiveUnavailable, Details: []string{preview.Unavailable},
		}}, true
	}
	if preview.Fingerprint != fingerprint {
		return ArchiveOutcome{ArchiveResult: store.ArchiveResult{
			Refusal: store.ArchivePreviewChanged, Preview: preview,
		}}, true
	}
	return a.ArchiveSweep(&preview, operation)
}

// StoreRevision is the current global store revision, as cheaply as the store
// can answer it. It says nothing about whether the store is valid.
func (a *Application) StoreRevision() (string, error) {
	target := a.store()
	if reader, ok := target.(RevisionReader); ok {
		return reader.StoreRevision()
	}
	checked, err := target.CheckedReadSnapshot()
	if err != nil {
		return "", err
	}
	if checked.StoreRevision == "" {
		return "", errors.New("task store unavailable")
	}
	return checked.StoreRevision, nil
}

// StoreRevisionHolds reports whether a library revision a caller read can still
// guard an edit: it is current, or only progress lines were written since.
func (a *Application) StoreRevisionHolds(expected string) bool {
	if reader, ok := a.store().(interface{ StoreRevisionHolds(string) bool }); ok {
		return reader.StoreRevisionHolds(expected)
	}
	current, err := a.StoreRevision()
	return err == nil && current == expected
}

// UpdateTask applies several field changes to one task ATOMICALLY, guarded by
// the revision the caller read.
//
// Atomicity is the point, not a convenience. `z now` clears the hold AND the
// available-from date; landing those as two patches would leave an observable
// intermediate state where the task is released but still dated, and would cost
// the user two undos for one keystroke.
func (a *Application) UpdateTask(id string, changes []store.Change, label string,
	operation *OperationContext) (Outcome, bool) {

	placer, ok := a.store().(Placer)
	if !ok {
		return Outcome{}, false
	}
	revision, _ := placer.TaskRevision(id)
	return Outcome{MutationResult: placer.ApplyChangeset(store.Changeset{
		ID: id, Changes: changes, ExpectedRevision: revision, HistoryLabel: label,
		Today: a.today(operation), Context: a.contextFor(operation),
	})}, true
}

// ActivateCommand makes one task available now — `tasks activate`, the TUI's
// `z now`, and `POST /tasks/{id}/activate`.
//
// ExpectedRevision is the whole-task revision the caller read. The CLI reads
// its own just before the write; HTTP carries the client's If-Match. Empty
// means no precondition, which only a caller with its own guard should send.
type ActivateCommand struct {
	ID               string
	ExpectedRevision string
	// HistoryLabel names the undo step; empty takes the store's
	// "activate: <title>", which is the CLI's spelling.
	HistoryLabel string
}

// ActivateTask releases a task's own hold in one write and one undo step: the
// indefinite marker goes, a FUTURE available-from date goes with it, and a past
// one stays, because it is history rather than a gate. A lead or recurring task
// keeps every date and records a one-occurrence release instead (`lead_skip`),
// since its anchor is what the next window is measured from.
//
// All of that is the store's `activate` field. This operation exists so every
// surface names the same one, rather than each composing its own approximation
// out of `deferred` and `scheduled` — which drops a past start date and cannot
// express the lead release at all.
func (a *Application) ActivateTask(command ActivateCommand, operation *OperationContext) Outcome {
	if trimmed(command.ID) == "" {
		return invalid("task id is required")
	}
	placer, ok := a.store().(Placer)
	if !ok {
		return unsupported("activate a task")
	}
	return Outcome{MutationResult: placer.ApplyChangeset(store.Changeset{
		ID:               command.ID,
		Changes:          []store.Change{{Field: store.FieldActivate, Value: store.BoolValue(true)}},
		ExpectedRevision: command.ExpectedRevision, HistoryLabel: command.HistoryLabel,
		Today: a.today(operation), Context: a.contextFor(operation),
	})}
}

// MoveTask relocates one subtree, guarded by the revision the caller read.
func (a *Application) MoveTask(id string, placement store.Placement, label string,
	operation *OperationContext) (Outcome, bool) {

	placer, ok := a.store().(Placer)
	if !ok {
		return Outcome{}, false
	}
	revision, _ := placer.TaskRevision(id)
	return Outcome{MutationResult: placer.ApplyChangeset(store.Changeset{
		ID:               id,
		Changes:          []store.Change{{Field: store.FieldLocation, Value: placement.Value()}},
		ExpectedRevision: revision, HistoryLabel: label,
		Today: a.today(operation), Context: a.contextFor(operation),
	})}, true
}

// ChangeChain configures a task sequence or dissolves it, guarded by the store token.
func (a *Application) ChangeChain(change store.ChainChange) Outcome {
	writer, ok := a.store().(ChainWriter)
	if !ok {
		return unsupported("edit a chain")
	}
	return Outcome{MutationResult: writer.ChangeChain(change, a.contextFor(nil).LocalDate())}
}
