package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/query"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

// approve accepts a proposal into INBOX; reject declines it into CANCELLED.
//
// Both are thin adapters over one store transaction. Everything that makes a
// decision safe — the PROPOSED-only target, the leaves-first descendant gate,
// the note that lands in the SAME write as the state change — belongs to the
// store, so the two verbs cannot drift apart from each other or from the API.
//
// Several refs are one decision about several proposals: one write and one
// undo step, through the application command `POST /proposals/decisions` runs.
func (s *surfaceContext) approve(args []string) int {
	return s.decideProposal(args, store.ProposalApprove)
}

func (s *surfaceContext) reject(args []string) int {
	return s.decideProposal(args, store.ProposalReject)
}

// unreject returns a declined proposal to PROPOSED, in place.
//
// `approve` is the wrong verb after a reject — it would accept work nobody has
// re-reviewed — and `undo` only rewinds the LAST write, so a reject from
// yesterday needs a verb of its own. The row keeps its id, title, notes and
// links: this restores a decision, it does not recapture the task.
func (s *surfaceContext) unreject(args []string) int {
	flags, positional, err := takeFlags(args, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(positional) != 1 || strings.TrimSpace(positional[0]) == "" {
		return abort("usage: tasks unreject <ref> [--json]")
	}
	queries, status := s.readQueries(args, store.ProposalUnreject)
	if status != 0 {
		return status
	}
	// An archived reject is cold storage: restoring it would mean moving records
	// between files, which this verb deliberately does not do. `resolveRef` only
	// ever sees live rows, so the archived case has to be recognised BEFORE it —
	// otherwise a row `list --rejected` just printed comes back as "no match",
	// which is the least actionable answer there is.
	if namesArchivedReject(queries, positional[0]) {
		return abort("that rejected proposal is archived; restore is only available while it is live")
	}
	item, code := resolveRef(queries, positional[0], refScope{includeDone: true})
	if code != 0 {
		return code
	}
	today, status := s.today()
	if status != 0 {
		return status
	}

	result := s.writeStore().UnrejectProposal(item.ID, "", today)
	if result.Status == store.MutationInvalid && result.FirstError() != "" {
		return mutationFailed(result, result.FirstError())
	}
	if status := mutationResultFailed(result, args, store.ProposalUnreject,
		"failed to restore rejected proposal"); status != 0 {
		return status
	}
	if flags["--json"] {
		return s.reportTouched(result, result.TouchedIDs, true)
	}
	out("restored → PROPOSED: " + item.Title)
	return 0
}

// namesArchivedReject reports whether a ref names an archived declined proposal
// and nothing live. A live row always wins, so this only ever speaks up where
// `resolveRef` would otherwise have said "no match" — it narrows a wrong answer
// into the right refusal, and never shadows a task that can still be restored.
func namesArchivedReject(queries *taskquery.Queries, ref string) bool {
	needle := query.Downcase(strings.TrimSpace(ref))
	if needle == "" {
		return false
	}
	for _, item := range queries.LiveItems() {
		if (item.HasID && query.Downcase(item.ID) == needle) ||
			strings.Contains(query.Downcase(item.Title), needle) {
			return false
		}
	}
	for _, item := range queries.ArchiveItems() {
		if item.State != "CANCELLED" || item.Rejected == "" {
			continue
		}
		if (item.HasID && query.Downcase(item.ID) == needle) ||
			strings.Contains(query.Downcase(item.Title), needle) {
			return true
		}
	}
	return false
}

func (s *surfaceContext) decideProposal(args []string, action string) int {
	notes := []string{}
	rest := args
	var delegation *application.DelegationIntent
	if action == store.ProposalApprove {
		intent, remaining, status := approveDelegation(args)
		if status != 0 {
			return status
		}
		delegation, rest = intent, remaining
	}
	if action == store.ProposalReject {
		var ok bool
		notes, rest, ok = extractRepeatableFlag(args, "--note")
		if !ok {
			return abort("missing value for --note")
		}
	}
	allowed := []string{"--json"}
	if action == store.ProposalApprove {
		allowed = append(allowed, "--done")
		if delegation != nil {
			allowed = append(allowed, "--keep-state")
		}
	}
	flags, positional, err := takeFlags(rest, allowed...)
	if err != nil {
		return abort(err.Error())
	}
	usage := "usage: tasks approve <ref>... [--done | --delegate <mode> [--agent <name>] | " +
		"--to <email> [--delegate <mode>] [--keep-state]] [--note <text>|--note-file <path|->] [--json]"
	if action == store.ProposalReject {
		usage = `usage: tasks reject <ref>... [--note "reason"] [--json]`
	}
	if len(positional) == 0 {
		return abort(usage)
	}
	for _, ref := range positional {
		if strings.TrimSpace(ref) == "" {
			return abort(usage)
		}
	}

	if delegation != nil && flags["--done"] {
		return abort("approve takes --done or a delegation, not both: a completed task cannot be delegated")
	}
	if delegation != nil {
		delegation.KeepState = flags["--keep-state"]
	}

	queries, status := s.readQueries(args, action)
	if status != 0 {
		return status
	}
	if delegation != nil {
		return s.approveAndDelegate(args, positional, *delegation, flags["--json"], queries)
	}
	if len(positional) > 1 {
		return s.decideProposals(args, action, positional, notes, flags, queries)
	}
	item, code := resolveRef(queries, positional[0], refScope{includeDone: true})
	if code != 0 {
		return code
	}
	today, status := s.today()
	if status != 0 {
		return status
	}

	// `--done` is one write, not approve-then-complete: the accepted task is
	// completed inside the same transaction, so a failure leaves the proposal
	// untouched and `undo` restores PROPOSED in one step.
	result := store.MutationResult{}
	if flags["--done"] {
		result = s.writeStore().ApproveAndCompleteProposal(item.ID, "", today)
	} else {
		result = s.writeStore().DecideProposal(item.ID, action, notes, "", today)
	}
	if result.Status == store.MutationConflict && len(result.Summary.ProposedDescendantIDs) > 0 {
		return mutationFailed(result, "decide proposed descendants first")
	}
	if result.Status == store.MutationInvalid && result.FirstError() != "" {
		return mutationFailed(result, result.FirstError())
	}
	if status := mutationResultFailed(result, args, action,
		"failed to "+action+" proposal"); status != 0 {
		return status
	}

	if flags["--json"] {
		return s.reportTouched(result, result.TouchedIDs, true)
	}
	target, verb := "INBOX", "approved"
	switch {
	case action == store.ProposalReject:
		target, verb = "CANCELLED", "rejected"
	case flags["--done"]:
		target, verb = "DONE", "approved + completed"
	}
	out(verb + " → " + target + ": " + item.Title)
	return 0
}

// approveDelegation reads the delegation an approval carries, or nil when it
// carries none: `--delegate <mode>` and `--agent <name>` for an agent,
// `--to <email>` for a person (with an optional mode), and the briefing as
// `--note` or `--note-file`. Without a delegation `--note` is not an approve
// flag at all, so it is left for the usual unknown-flag refusal.
func approveDelegation(args []string) (*application.DelegationIntent, []string, int) {
	mode, rest, hasMode := extractValue(args, "--delegate")
	to, rest, hasTo := extractValue(rest, "--to")
	agent, rest, hasAgent := extractValue(rest, "--agent")
	if !hasMode && !hasTo && !hasAgent {
		return nil, args, 0
	}
	for flag, value := range map[string]string{"--delegate": mode, "--to": to, "--agent": agent} {
		if err := refuseFlagAsValue(flag, value); err != nil {
			return nil, nil, abort(err.Error())
		}
	}
	if hasTo && hasAgent {
		return nil, nil, abort("a named agent belongs to an agent delegation, not a person (--agent with --to)")
	}
	note, rest, hasNote, err := noteInput(rest)
	if err != nil {
		return nil, nil, abort(err.Error())
	}
	if !utf8.ValidString(note) {
		return nil, nil, abort("delegation note is not valid UTF-8 text")
	}
	intent := &application.DelegationIntent{Kind: "agent", Mode: strings.TrimSpace(mode), Agent: agent}
	if hasTo {
		intent.Kind, intent.Assignee = "human", to
	}
	if hasNote && !clearsNote(note) {
		intent.Note = note
	}
	return intent, rest, 0
}

// approveAndDelegate approves one or several proposals AND delegates them in
// one write and one undo step, through the same application command the API's
// approve and decisions routes run.
func (s *surfaceContext) approveAndDelegate(args, refs []string, intent application.DelegationIntent,
	asJSON bool, queries *taskquery.Queries) int {

	items := make([]store.Item, 0, len(refs))
	for _, ref := range refs {
		item, code := resolveRef(queries, ref, refScope{includeDone: true})
		if code != 0 {
			return code
		}
		items = append(items, item)
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	var result store.MutationResult
	if len(items) == 1 {
		result = app.DecideProposal(application.ProposalDecision{
			ID: items[0].ID, Action: application.ProposalApprove, Delegate: &intent,
		}, nil).MutationResult
		if result.Status == store.MutationConflict && len(result.Summary.ProposedDescendantIDs) > 0 {
			return mutationFailed(result, "decide proposed descendants first")
		}
		if result.Status == store.MutationInvalid && result.FirstError() != "" {
			return mutationFailed(result, result.FirstError())
		}
	} else {
		batch := application.ProposalBatch{Action: application.ProposalApprove, Delegate: &intent}
		for _, item := range items {
			batch.Items = append(batch.Items, application.ProposalBatchItem{ID: item.ID})
		}
		result = app.DecideProposals(batch, nil).MutationResult
		if decisionRefused(result) && len(result.Summary.Refusals) > 0 {
			return reportBatchRefusal(result, store.ProposalApprove, "approved", items, asJSON)
		}
		if result.Status == store.MutationInvalid && result.FirstError() != "" {
			return mutationFailed(result, result.FirstError())
		}
	}
	if status := mutationResultFailed(result, args, store.ProposalApprove,
		"failed to approve and delegate"); status != 0 {
		return status
	}
	if asJSON {
		return s.reportTouched(result, result.TouchedIDs, true)
	}
	snapshot := s.delegationSnapshot(result)
	decided := make([]store.Item, 0, len(items))
	for _, item := range items {
		if snapshot != nil {
			for _, candidate := range snapshot.Items() {
				if candidate.HasID && candidate.ID == item.ID {
					item = candidate
					break
				}
			}
		}
		decided = append(decided, item)
	}
	// The roots are the tasks that carry the marker; a proposed child decided
	// with its parent is approved beneath it, undelegated.
	if len(decided) == 1 {
		out("approved → " + delegationHeadline(queries, decided[0]))
		return 0
	}
	for _, item := range decided {
		if delegationFields(item.Delegation) != nil {
			out("approved " + itoa(len(decided)) + " proposals → " + delegationTarget(item))
			return 0
		}
	}
	out("approved " + itoa(len(decided)) + " proposals")
	return 0
}

// delegationTarget is a delegation headline without the title: where the
// work went and in what state it waits.
func delegationTarget(item store.Item) string {
	headline := delegationHeadline(nil, item)
	return strings.TrimSuffix(headline, ": "+item.Title)
}

// decideProposals is approve or reject over several refs: ONE write and one
// undo step, all or nothing.
//
// Every ref is resolved before anything is written, so a ref that does not
// resolve exits 2 with nothing changed — the same answer a single ref gets —
// rather than leaving the refs before it decided. The write itself is the
// application's batch command, which is what `POST /proposals/decisions` runs:
// a proposal that cannot be decided refuses every one of them.
func (s *surfaceContext) decideProposals(args []string, action string, refs, notes []string,
	flags map[string]bool, queries *taskquery.Queries) int {

	items := make([]store.Item, 0, len(refs))
	for _, ref := range refs {
		item, code := resolveRef(queries, ref, refScope{includeDone: true})
		if code != 0 {
			return code
		}
		items = append(items, item)
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	batch := application.ProposalBatch{
		Action: application.ProposalAction(action), Complete: flags["--done"], Notes: notes,
	}
	for _, item := range items {
		batch.Items = append(batch.Items, application.ProposalBatchItem{ID: item.ID})
	}
	result := app.DecideProposals(batch, nil).MutationResult

	target, verb := "INBOX", "approved"
	switch {
	case action == store.ProposalReject:
		target, verb = "CANCELLED", "rejected"
	case flags["--done"]:
		target, verb = "DONE", "approved + completed"
	}
	if decisionRefused(result) {
		return reportBatchRefusal(result, action, verb, items, flags["--json"])
	}
	if status := mutationResultFailed(result, args, action,
		"failed to "+action+" proposals"); status != 0 {
		return status
	}

	if flags["--json"] {
		return s.reportTouched(result, result.TouchedIDs, true)
	}
	for _, item := range items {
		out(verb + " → " + target + ": " + item.Title)
	}
	return 0
}

// decisionRefused reports a refusal of the decision itself, as opposed to a
// failure to write at all: the store read the batch, judged it, and wrote
// nothing. An unhealthy file, a lock or a rolled-back write is not one, and
// keeps the wording every other mutation gives it.
func decisionRefused(result store.MutationResult) bool {
	if result.RolledBack {
		return false
	}
	switch result.Status {
	case store.MutationInvalid, store.MutationConflict, store.MutationNotFound, store.MutationStale:
		return true
	}
	return false
}

// reportBatchRefusal prints a refused batch: one line per task at fault, then
// the line that says nothing was written.
//
// Each line leads with the task's id. Two proposals may share a title, and a
// title is what the caller typed, not what tells them apart.
//
// Under --json the same refusal is also one error object on stdout, in the
// shape the CLI's other structured refusals use, with the ids at fault as
// data: an agent that sent twelve refs should not have to parse prose to learn
// which two to drop. A single ref keeps its long-standing prose-only refusal.
//
// A refusal that names no task is about the batch as a whole. It prints the
// store's sentence, and still says nothing was written.
func reportBatchRefusal(result store.MutationResult, action, verb string, items []store.Item, asJSON bool) int {
	titles := make(map[string]string, len(items))
	for _, item := range items {
		titles[item.ID] = item.Title
	}
	refusals := result.Summary.Refusals
	lines := make([]string, 0, len(refusals)+2)
	for _, refusal := range refusals {
		lines = append(lines, strings.TrimSpace(refusal.ID+" "+titles[refusal.ID])+": "+refusal.Message)
	}
	if len(refusals) == 0 {
		sentence := result.FirstError()
		if sentence == "" {
			sentence = "failed to " + action + " proposals"
		}
		lines = append(lines, sentence)
	}
	lines = append(lines, "no proposal was "+verb+" (nothing was written)")
	message := strings.Join(lines, "\n")

	if asJSON {
		w := jsonWriter()
		w.BeginObject()
		w.KeyStr("error", mutationErrorCode(result.Status))
		w.KeyStr("action", action)
		w.Key("ids")
		w.BeginArray()
		for _, refusal := range refusals {
			w.Str(refusal.ID)
		}
		w.EndArray()
		w.Key("items")
		w.BeginArray()
		for _, refusal := range refusals {
			w.BeginObject()
			w.KeyStr("id", refusal.ID)
			w.KeyStr("title", titles[refusal.ID])
			w.KeyStr("error", mutationErrorCode(refusal.Status))
			w.KeyStr("message", refusal.Message)
			if len(refusal.ProposedDescendantIDs) > 0 {
				w.Key("proposed_descendant_ids")
				w.Strings(refusal.ProposedDescendantIDs)
			}
			w.EndObject()
		}
		w.EndArray()
		w.KeyStr("message", message)
		w.EndObject()
		out(w.String())
	}
	fmt.Fprintln(os.Stderr, message)
	return result.ExitCode()
}

// mutationFailed is Ruby's mutation_failed: the command's own wording, plus the
// rollback hint when — and only when — bytes were written and restored. The two
// leave identical files behind, so the recorded rollback is the only thing that
// can tell them apart.
func mutationFailed(result store.MutationResult, message string) int {
	if result.RolledBack {
		return abort(message + "\n" + rollbackHint(result.RollbackStage))
	}
	return abort(message)
}

// extractRepeatableFlag pulls every `--name <value>` pair out of the argument
// list, returning the values in order and the remaining arguments. It reports
// ok=false for a trailing flag with no value, which is a usage error rather than
// a silently dropped note.
func extractRepeatableFlag(args []string, name string) (values, rest []string, ok bool) {
	values, rest = []string{}, []string{}
	for index := 0; index < len(args); index++ {
		if args[index] != name {
			rest = append(rest, args[index])
			continue
		}
		index++
		if index >= len(args) {
			return nil, nil, false
		}
		values = append(values, args[index])
	}
	return values, rest, true
}

func itoa(value int) string { return strconv.Itoa(value) }

func init() {
	register("approve", (*surfaceContext).approve)
	register("reject", (*surfaceContext).reject)
	register("unreject", (*surfaceContext).unreject)
}
