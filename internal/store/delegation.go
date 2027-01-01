package store

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// The delegation vocabulary, spelled as lib/tasks/delegation.rb spells it.
const (
	DelegationField     = record.DelegationField
	DelegationDelegated = "delegated" // human, awaiting the person
	DelegationReady     = "ready"     // agent pool, unclaimed
	DelegationClaimed   = "claimed"   // agent pool, held by one worker
	// AssigneeLimit bounds both an assignee address and a worker id.
	AssigneeLimit = 200
)

// DelegationKinds is the closed kind vocabulary a refusal quotes back.
var DelegationKinds = []string{"human", "agent"}

// modes is the delegation mode vocabulary THIS store validates against: the
// value it was constructed with, or the built-in set. The store holds no list
// of its own and reads no configuration; a configured vocabulary arrives as
// Options.Modes, which is one field rather than process-wide state.
func (s *Store) Modes() record.ModeVocabulary { return record.Modes(s.options.Modes) }

// checkOptions passes the store's own decisions down to the checker, so a
// post-write validation cannot refuse a marker the write path just accepted.
func (s *Store) checkOptions() check.Options { return check.Options{Modes: s.options.Modes} }

// delegationPlan is what a plan function decides: whether to write, what the
// history entry is called, and the facts a refusal reports.
type delegationPlan struct {
	status   MutationStatus
	errors   []string
	label    string
	noChange bool
	// holder and at describe the delegation that BLOCKED this one. They are the
	// whole content of a conflict: a caller retrying blindly needs to know who
	// holds the work and since when.
	holder string
	at     string
	// previous is the marker this plan replaced, as stored JSON. Captured by
	// the plan, which is the only place that sees the record before and after.
	previous string
	// ephemeral is a write that is not an undo step of its own.
	ephemeral bool
	// retryAfter is the seconds until a throttled progress line would be written.
	retryAfter int
	// reserved is the named agent a claim was refused for.
	reserved string
}

// delegationMutation is the shared transaction every delegation verb runs in.
// It mirrors the patch transaction with one addition that matters: the marker
// is shape-checked BEFORE the write.
//
// That ordering is deliberate. The post-write check would catch a malformed
// marker too, but only by rolling the whole file back and reporting a
// validation failure — a far worse diagnostic than the shape error itself.
// DelegationRequest is one delegation write of any verb, with everything the
// verb can carry.
//
// It exists because the delegation surface grew two things the six positional
// signatures below could not express without another parameter each: the
// three-part marker's note, and the optimistic-concurrency token an HTTP
// If-Match carries. One request object keeps the store's delegation entry point
// singular, so a surface that grows a field does not fan out into six new
// method spellings.
type DelegationRequest struct {
	ID   string
	Verb DelegationVerb

	// Kind, Mode and Assignee are the delegate verb's inputs.
	Kind     string
	Mode     string
	Assignee string

	// Note is the receiver-facing briefing on delegate and delegation_note.
	// SetNote distinguishes "leave the existing note alone" (false) from "write
	// this note, clearing it when empty" (true) — a delegate that did not say
	// anything about the note must not silently erase one.
	Note    string
	SetNote bool

	// Agent is the named agent an agent delegation is reserved for. SetAgent
	// distinguishes "leave the existing reservation alone" (false) from "write
	// this one, clearing it back to the pool when empty" (true), the same rule
	// the note follows. The reserved clearing words are resolved before the
	// store; here an empty Agent is the only clearing spelling.
	Agent    string
	SetAgent bool

	// Worker is the claiming or releasing worker id; on work_ref it is the
	// worker proving its claim, and empty means the owner.
	Worker string
	// WorkRef is the reference to record; empty clears it. On a result it is
	// written with the result, and empty leaves the stored one alone.
	WorkRef string
	// Text is the progress line, the result, or the send-back note.
	Text string
	// ClaimedAt is the marker's `at` as the worker's own claim returned it. With
	// Worker it names the claim a progress line or a result belongs to.
	ClaimedAt string
	// Force is the owner override on release.
	Force bool

	// ExpectedRevision is the task revision the caller read before deciding. An
	// empty value skips the check; a value that no longer matches refuses stale
	// rather than overwriting a decision made against different facts.
	ExpectedRevision string

	// CoalesceKey merges a composed follow-up write into this write's undo step.
	//
	// Three verbs deliberately IGNORE it — see coalescingDelegationVerbs — and
	// the dispatcher below is where that is enforced rather than at each call
	// site. Delegate, release and claim forward it, exactly as their
	// pre-consolidation signatures did.
	CoalesceKey string
}

// DelegationVerb is the closed set of delegation writes the store performs.
type DelegationVerb string

// The delegation writes.
const (
	VerbDelegate       DelegationVerb = "delegate"
	VerbUndelegate     DelegationVerb = "undelegate"
	VerbClaim          DelegationVerb = "claim"
	VerbRelease        DelegationVerb = "release"
	VerbWorkRef        DelegationVerb = "work_ref"
	VerbDelegationNote DelegationVerb = "delegation_note"
	VerbProgress       DelegationVerb = "progress"
	VerbResult         DelegationVerb = "result"
	VerbSendBack       DelegationVerb = "send_back"
)

// coalescingDelegationVerbs are the verbs that carry a caller's coalescing key
// into the journal.
//
// The three absent from this set — undelegate, work_ref and delegation_note —
// ignore it DELIBERATELY, and each says so in its own doc comment: Ruby's
// `undelegate_task!`, `set_work_ref!` and the note writer take no key, so
// honouring one would merge an unrelated neighbouring edit into this write's
// undo entry and make one undo revert two decisions.
//
// Claim is here even though it composes no second write of its own. It is what
// the pre-consolidation `Store.Claim` did — it forwarded the key it was handed
// — and the consolidation must not quietly change a signature's meaning. The
// key is minted per operation, so forwarding it can never merge anything that
// was not this claim's own.
var coalescingDelegationVerbs = map[DelegationVerb]bool{
	VerbDelegate: true, VerbRelease: true, VerbClaim: true,
}

// WriteDelegation performs one delegation verb. Every method below is a thin
// spelling of this call, and every new input reaches the store through it.
func (s *Store) WriteDelegation(request DelegationRequest) MutationResult {
	coalesceKey := ""
	if coalescingDelegationVerbs[request.Verb] {
		coalesceKey = request.CoalesceKey
	}
	var plan func(*record.Record) delegationPlan
	switch request.Verb {
	case VerbDelegate:
		plan = func(target *record.Record) delegationPlan { return s.planDelegate(target, request) }
	case VerbUndelegate:
		plan = planUndelegate
	case VerbClaim:
		plan = func(target *record.Record) delegationPlan { return s.planClaim(target, request.Worker) }
	case VerbRelease:
		plan = func(target *record.Record) delegationPlan {
			return s.planRelease(target, request.Worker, request.Force)
		}
	case VerbWorkRef:
		plan = func(target *record.Record) delegationPlan {
			return planWorkRef(target, request.WorkRef, request.Worker)
		}
	case VerbDelegationNote:
		plan = func(target *record.Record) delegationPlan {
			return s.planDelegationNote(target, request.Note)
		}
	case VerbProgress:
		plan = func(target *record.Record) delegationPlan {
			return s.planProgress(target, request)
		}
	case VerbResult:
		plan = func(target *record.Record) delegationPlan {
			return s.planResult(target, request)
		}
	case VerbSendBack:
		plan = func(target *record.Record) delegationPlan {
			return s.planSendBack(target, request.Text)
		}
	default:
		return MutationResult{Status: MutationInvalid,
			Errors: []string{"unknown delegation verb " + rubyInspectText(string(request.Verb))}}
	}
	result := s.delegationMutation(request.ID, coalesceKey, request.ExpectedRevision, plan)
	result.Summary.Action = string(request.Verb)
	result.Summary.TaskID = request.ID
	return result
}

func (s *Store) delegationMutation(id, coalesceKey, expectedRevision string,
	plan func(*record.Record) delegationPlan) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		preflight := s.checkFile(s.org)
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

		records := freshRecords(s.org)
		index := locateStableIndex(records, id)
		if index < 0 {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}

		// The precondition is checked HERE, inside the same lock the write runs
		// in, and before the plan decides anything. That ordering is the whole
		// value of the guard: a caller that read the task, decided, and only then
		// sent the write must be refused if the task moved underneath, and it must
		// be refused before an eligibility or conflict verdict computed against
		// facts it never saw. A delegation marker is part of a task's OWN
		// revision component, so that component alone is what has to match —
		// an unrelated sibling capture must not refuse a delegation.
		if expectedRevision != "" {
			if status, message := delegationRevisionError(records, index, expectedRevision); status != "" {
				errors := []string(nil)
				if message != "" {
					errors = []string{message}
				}
				result = MutationResult{Status: status, Errors: errors}
				return nil
			}
		}

		working := record.CloneAll(records)
		previousMarker := ""
		if marker, present := working[index].Get(DelegationField); present {
			previousMarker = string(marker)
		}
		planned := plan(&working[index])
		if planned.previous == "" {
			planned.previous = previousMarker
		}
		if planned.status != MutationOK {
			result = MutationResult{
				Status: planned.status, Errors: planned.errors,
				Summary: MutationSummary{
					Holder: planned.holder, At: planned.at, Previous: planned.previous,
					ReservedFor: planned.reserved},
			}
			return nil
		}
		if planned.noChange {
			result = MutationResult{Status: MutationNoChange,
				Summary: MutationSummary{Previous: planned.previous, RetryAfter: planned.retryAfter}}
			return nil
		}
		if marker, present := working[index].Get(DelegationField); present {
			if shape := record.DelegationErrorsWith(decodeAny(marker), s.Modes()); len(shape) > 0 {
				result = MutationResult{Status: MutationInvalid, Errors: shape}
				return nil
			}
		}
		if _, err := record.Dump(working); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}

		if planned.ephemeral {
			result = s.commitUnlisted(before, working)
		} else {
			result = s.commit(before, working, planned.label, coalesceKey)
		}
		if result.Status == MutationOK {
			result.TouchedIDs = []string{id}
		}
		result.Summary.Previous = planned.previous
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// delegationRevisionError compares the caller's expected task revision against
// the live one. It returns "" when the write may proceed.
func delegationRevisionError(records []record.Record, index int, expected string) (MutationStatus, string) {
	want, ok := revisionParts(expected)
	if !ok {
		return MutationInvalid, "malformed expected_revision"
	}
	current, err := taskRevision(records, index, siblingIDsFor(records, index))
	if err != nil {
		return MutationInvalid, err.Error()
	}
	have, ok := revisionParts(current)
	if !ok {
		return MutationInvalid, "malformed expected_revision"
	}
	// Component 0 is the task's own semantic value, which is where the
	// delegation marker is digested.
	if have[0] != want[0] {
		return MutationStale, ""
	}
	return "", ""
}

// Delegate hands a task to the agent pool or to a named person, leaving any
// existing note alone. WriteDelegation is the spelling that can also write one.
func (s *Store) Delegate(id, kind, mode, assignee, coalesceKey string) MutationResult {
	return s.WriteDelegation(DelegationRequest{
		ID: id, Verb: VerbDelegate, Kind: kind, Mode: mode, Assignee: assignee,
		CoalesceKey: coalesceKey,
	})
}

// Claim takes an agent-pool task for one worker.
func (s *Store) Claim(id, worker, coalesceKey string) MutationResult {
	return s.WriteDelegation(DelegationRequest{
		ID: id, Verb: VerbClaim, Worker: worker, CoalesceKey: coalesceKey,
	})
}

// Undelegate clears the marker: an ordinary undelegate, or the revocation of a
// live claim. Revocation wins — afterwards the stale worker's release and
// work-ref calls fail their worker match. It is allowed whatever the marker's
// status and whatever the task's state, because clearing provenance from a
// closed task is an owner's prerogative; an undelegated task is no_change.
//
// The coalesce key is accepted and DELIBERATELY IGNORED. Ruby's
// `undelegate_task!` takes none — only `delegate` and `release` compose a second
// write that has to share an undo step — so honouring one here would merge a
// revocation into whatever unrelated delegation write happened to precede it,
// and one undo would then revert two decisions. The parameter stays in the
// signature because the application layer's optional interface declares it.
func (s *Store) Undelegate(id, _ string) MutationResult {
	return s.WriteDelegation(DelegationRequest{ID: id, Verb: VerbUndelegate})
}

// Release hands a claim back to the ready queue: claimed → ready, dropping the
// assignee. A worker must supply the id that matches the live claim; the owner
// passes force (with no worker id) to clear a stale claim without undelegating.
func (s *Store) Release(id, worker string, force bool, coalesceKey string) MutationResult {
	return s.WriteDelegation(DelegationRequest{
		ID: id, Verb: VerbRelease, Worker: worker, Force: force, CoalesceKey: coalesceKey,
	})
}

// SetWorkRef records where the work lives, or clears it with an empty ref. One
// reference: setting overwrites. The owner (an empty worker) may always set it;
// a worker only while its own claim stands. It is not a status transition, so
// `at` is deliberately left alone.
//
// The coalesce key is accepted and DELIBERATELY IGNORED, for the same reason it
// is on Undelegate: Ruby's `set_work_ref!` takes none, and merging a reference
// update into a neighbouring delegation write would make one undo revert both.
func (s *Store) SetWorkRef(id, workRef, worker, _ string) MutationResult {
	return s.WriteDelegation(DelegationRequest{
		ID: id, Verb: VerbWorkRef, WorkRef: workRef, Worker: worker,
	})
}

// SetDelegationNote records the briefing the receiver reads — how to work on
// the task, where the work should land — or clears it with an empty note. It is
// an OWNER decision, unlike work_ref, which the holding worker may also write:
// the note is the instruction, and a worker rewriting its own instructions is
// not a thing the model should allow. Like SetWorkRef the coalesce key is
// deliberately ignored.
//
// Unlike SetWorkRef it DOES restamp `at`. A note is owner intent about the
// delegation, and the multi-device order resolves competing intent by later
// `at`. Leaving the original delegation's stamp would make every note edit tie
// there and fall through to the canonical-byte tiebreak, so a device that
// cleared a stale briefing could silently lose to an older edit on another
// device — and an agent would then read a retracted instruction as live.
func (s *Store) SetDelegationNote(id, note, _ string) MutationResult {
	return s.WriteDelegation(DelegationRequest{ID: id, Verb: VerbDelegationNote, Note: note})
}

func (s *Store) planDelegationNote(target *record.Record, note string) delegationPlan {
	existing := delegationMarker(*target)
	if existing == nil {
		return delegationPlan{status: MutationInvalid, errors: []string{"task is not delegated"}}
	}
	text := strings.TrimSpace(note)
	if text != "" {
		if problems := record.DelegationNoteErrors(text); len(problems) > 0 {
			return delegationPlan{status: MutationInvalid, errors: problems[:1]}
		}
	}
	candidate := existing.clone()
	if candidate.text("note") == text {
		// Settled: comparing BEFORE the restamp, so re-stating the same briefing
		// is not a write and does not move the delegation's instant.
		return delegationPlan{status: MutationOK, noChange: true}
	}
	candidate.set("note", text)
	// Restamp — EXCEPT on a claim. `at` means two different things depending on
	// status: on a delegated or ready marker it is when the owner last stated
	// their intent, which a note IS, so it moves. On a claimed marker it is when
	// the claim was TAKEN, and the merge ranks two claims by the earlier one, so
	// moving it would make briefing a worker that already holds the task lose to
	// an untouched copy of the same claim on another device — the note would
	// silently evaporate on sync, and a one-sided note write would be reported
	// as a conflict. For a claim the byte tiebreak already resolves in the
	// note-bearing marker's favour, which is the outcome we want.
	if markerStatus(candidate) != DelegationClaimed {
		candidate.set("at", s.markerStamp(existing))
	}
	encoded := orderedDelegation(candidate, markerOrder(*target))
	target.Set(DelegationField, encoded)
	label := "clear delegation note: " + target.String("title")
	if text != "" {
		label = "delegation note: " + target.String("title")
	}
	return delegationPlan{status: MutationOK, label: label}
}

func planUndelegate(target *record.Record) delegationPlan {
	existing, present := target.Get(DelegationField)
	if !present {
		return delegationPlan{status: MutationOK, noChange: true}
	}
	fileResult(target)
	target.Delete(DelegationField)
	return delegationPlan{
		status: MutationOK, label: "undelegate: " + target.String("title"),
		previous: string(existing),
	}
}

func (s *Store) planRelease(target *record.Record, worker string, force bool) delegationPlan {
	worker = strings.TrimSpace(worker)
	existing := delegationMarker(*target)
	if existing == nil || markerKind(existing) != "agent" || markerStatus(existing) != DelegationClaimed {
		return delegationPlan{status: MutationInvalid, errors: []string{"task is not claimed"}}
	}
	if plan := delegationIneligible(target, "released"); plan != nil {
		return *plan
	}
	if !force && worker != existing.text("assignee") {
		return delegationPlan{
			status: MutationConflict,
			errors: []string{"claim is held by " + existing.text("assignee") + ", not " +
				rubyInspectText(worker)},
			holder: existing.text("assignee"), at: existing.text("at"),
		}
	}
	fileResult(target)
	released := existing.clone()
	released.endClaim()
	// On a clock that is behind, later than the claim it ends, so a retry from it
	// cannot match the next one. Within the claim's own second the stamp stays
	// what every Tasks before this one wrote.
	stamp := DelegationStamp(s.now())
	if stamp < existing.text("at") {
		stamp = record.StampAfter(stamp, existing.text("at"))
	}
	released.set("at", stamp)
	target.Set(DelegationField, orderedDelegation(released, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "release: " + target.String("title")}
}

func planWorkRef(target *record.Record, workRef, worker string) delegationPlan {
	existing := delegationMarker(*target)
	if existing == nil {
		return delegationPlan{status: MutationInvalid, errors: []string{"task is not delegated"}}
	}
	if worker != "" {
		held := strings.TrimSpace(worker)
		if markerKind(existing) != "agent" || markerStatus(existing) != DelegationClaimed ||
			existing.text("assignee") != held {
			return delegationPlan{
				status: MutationConflict,
				errors: []string{"a work reference from a worker requires a matching claim"},
				holder: existing.text("assignee"), at: existing.text("at"),
			}
		}
	}
	reference := strings.TrimSpace(workRef)
	if reference != "" {
		if problems := record.DelegationWorkRefErrors(reference); len(problems) > 0 {
			return delegationPlan{status: MutationInvalid, errors: problems[:1]}
		}
	}
	candidate := existing.clone()
	candidate.set("work_ref", reference)
	encoded := orderedDelegation(candidate, markerOrder(*target))
	if current, present := target.Get(DelegationField); present && string(current) == string(encoded) {
		return delegationPlan{status: MutationOK, noChange: true}
	}
	target.Set(DelegationField, encoded)
	label := "clear work ref: " + target.String("title")
	if reference != "" {
		label = "work ref → " + reference + ": " + target.String("title")
	}
	return delegationPlan{status: MutationOK, label: label}
}

func (s *Store) planDelegate(target *record.Record, request DelegationRequest) delegationPlan {
	kind := request.Kind
	mode := strings.TrimSpace(request.Mode)
	assignee := strings.TrimSpace(request.Assignee)
	agent := strings.TrimSpace(request.Agent)
	// The agent this delegation WILL name: the one stated, or, when none was,
	// the reservation a same-kind restatement keeps. Whether a mode may be
	// left out depends on it.
	effectiveAgent := agent
	if !request.SetAgent {
		effectiveAgent = ""
		if current := delegationMarker(*target); current != nil && current.text("kind") == kind {
			effectiveAgent = current.text("agent")
		}
	}
	if message := delegateInputErrorWith(kind, mode, assignee, effectiveAgent, s.Modes()); message != "" {
		return delegationPlan{status: MutationInvalid, errors: []string{message}}
	}
	// A named agent given no mode decides how far to go, which is stored as the
	// mode word `open` so older readers keep loading the file.
	if kind == "agent" && mode == "" {
		mode = record.ModeOpen
	}
	// The note is validated BEFORE eligibility and before the marker is built, so
	// an over-long briefing reads as its own problem rather than as a
	// whole-marker shape report.
	note := strings.TrimSpace(request.Note)
	if request.SetNote && note != "" {
		if problems := record.DelegationNoteErrors(note); len(problems) > 0 {
			return delegationPlan{status: MutationInvalid, errors: problems[:1]}
		}
	}
	if request.SetAgent && agent != "" {
		if kind != "agent" {
			return delegationPlan{status: MutationInvalid,
				errors: []string{"a named agent belongs to an agent delegation, not a person"}}
		}
		if message := record.AgentNameError(agent); message != "" {
			return delegationPlan{status: MutationInvalid, errors: []string{message}}
		}
	}
	if plan := delegationIneligible(target, "delegated"); plan != nil {
		return *plan
	}

	existing := delegationMarker(*target)
	if markerStatus(existing) == DelegationClaimed && markerKind(existing) == "agent" {
		return delegationPlan{
			status: MutationConflict,
			errors: []string{"already claimed by " + existing.text("assignee") + " at " + existing.text("at") +
				"; undelegate to revoke the claim first"},
			holder: existing.text("assignee"), at: existing.text("at"),
		}
	}

	// A mode update or a new assignee of the SAME kind still points at the same
	// work, so the work reference survives; a human↔agent replacement is a
	// different delegation and drops it.
	// The note briefs whoever holds the work, so it survives the same way and
	// for the same reason: same kind keeps it, a human↔agent replacement drops
	// it along with the reference.
	//
	// A delegation that STATES a note overrides that retention in both
	// directions: it writes what it was given, and an empty one clears. A
	// delegation that says nothing about the note leaves it exactly as it was —
	// silently erasing a briefing because the owner re-stated the mode would be
	// the worst possible reading of an omitted field.
	retained := ""
	retainedNote := ""
	retainedAgent := ""
	if existing != nil && existing.text("kind") == kind {
		retained = existing.text("work_ref")
		retainedNote = existing.text("note")
		// The reservation is intent about the same agent delegation, so a
		// restated mode keeps it; a person replacing the pool drops it.
		retainedAgent = existing.text("agent")
	}
	if request.SetNote {
		retainedNote = note
	}
	if request.SetAgent {
		retainedAgent = agent
	}
	status := DelegationReady
	if kind == "human" {
		status = DelegationDelegated
	}
	candidate := marker{}
	for key, value := range map[string]string{
		"kind": kind, "mode": mode, "assignee": assignee,
		"at": s.markerStamp(existing), "status": status, "work_ref": retained,
		"note": retainedNote, "agent": retainedAgent,
	} {
		candidate.set(key, value)
	}
	// What the last result was sent back with still briefs the next agent.
	if sent := existing[record.SentBackField]; sent != nil && kind == "agent" && existing.text("kind") == kind {
		candidate[record.SentBackField] = sent
	}
	// The round outlives a restated delegation, to a person too: without it the
	// untouched copy on another device would outrank this one.
	if round := record.DelegationRound(orderedDelegation(existing, nil)); round > 0 {
		candidate[record.RoundField] = record.RawInt(round)
	}
	// Two delegations describe the same state when only the transition stamp
	// differs: re-delegating at the current mode must not burn an undo slot.
	if existing != nil && settledDelegation(existing, candidate) {
		return delegationPlan{status: MutationOK, noChange: true}
	}

	target.Set(DelegationField, orderedDelegation(candidate, nil))
	label := "delegate " + mode + ": " + target.String("title")
	if retainedAgent != "" {
		label = "delegate " + mode + " → " + retainedAgent + ": " + target.String("title")
		if mode == record.ModeOpen {
			label = "delegate → " + retainedAgent + " (agent decides): " + target.String("title")
		}
	}
	if kind == "human" {
		label = "delegate → " + assignee + ": " + target.String("title")
	}
	return delegationPlan{status: MutationOK, label: label}
}

func (s *Store) planClaim(target *record.Record, worker string) delegationPlan {
	worker = strings.TrimSpace(worker)
	if !validIdentifier(worker) {
		return delegationPlan{status: MutationInvalid, errors: []string{
			"worker id " + rubyInspectText(worker) + " must be non-empty, whitespace-free, " +
				"free of control characters, and at most " + itoa(AssigneeLimit) + " chars"}}
	}
	if plan := delegationIneligible(target, "claimed"); plan != nil {
		return *plan
	}

	existing := delegationMarker(*target)
	if existing == nil || markerKind(existing) != "agent" {
		return delegationPlan{status: MutationInvalid, errors: []string{"task is not delegated to the agent pool"}}
	}
	if markerStatus(existing) != DelegationReady {
		return delegationPlan{
			status: MutationConflict,
			errors: []string{"already claimed by " + existing.text("assignee") + " at " + existing.text("at")},
			holder: existing.text("assignee"), at: existing.text("at"),
		}
	}
	// A reserved task waits for the agent it names. The worker's agent is
	// what the identity rule (docs/agent-slug.md) reads from its id, so
	// `claude-code/claude-opus-5/9a11d0c2` claims work reserved for
	// claude-code. A worker naming no agent, or another agent, is refused, so
	// the pool cannot pick up work sent to someone in particular. Release and
	// work_ref stay bound to the exact worker id that holds the claim.
	if reserved := existing.text("agent"); reserved != "" && !reservedFor(reserved, worker) {
		return delegationPlan{
			status:   MutationConflict,
			errors:   []string{"reserved for " + reserved},
			reserved: reserved, at: existing.text("at"),
		}
	}

	claimed := existing.clone()
	claimed.endClaim()
	claimed.set("status", DelegationClaimed)
	claimed.set("assignee", worker)
	claimed.set("at", s.markerStamp(existing))
	target.Set(DelegationField, orderedDelegation(claimed, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "claim: " + target.String("title")}
}

// markerStamp is now, but never before the marker it replaces. A claim is named
// by its instant, so a slow clock must not lead back to an earlier one.
func (s *Store) markerStamp(existing marker) string {
	return max(DelegationStamp(s.now()), existing.text("at"))
}

// reservedFor reports whether a worker id may claim work reserved for agent.
func reservedFor(agent, worker string) bool {
	claimer := record.AgentFromIdentity(worker)
	return claimer != "" && record.SameAgent(agent, claimer)
}

// delegationIneligible refuses everything that is not accepted live work, and
// names the state it is refusing: a proposal is an undecided suggestion, a
// closed task's marker is inert provenance, and an archived record is history.
func delegationIneligible(target *record.Record, verb string) *delegationPlan {
	if !target.Truthy("archived") && contains(check.OpenStates, target.String("state")) {
		return nil
	}
	state := target.String("state")
	if target.Truthy("archived") {
		state = "archived"
	}
	return &delegationPlan{
		status: MutationInvalid,
		errors: []string{"task is " + state + "; only accepted live tasks can be " + verb},
	}
}

// delegateInputErrorWith validates the caller's input against the vocabulary
// the store was given. There is no vocabulary-free spelling on purpose: a
// refusal has to quote the set that was actually enforced.
//
// agent is the named agent the delegation will carry. A mode is optional for a
// named agent, which then decides how far to go, and required for the pool.
func delegateInputErrorWith(kind, mode, assignee, agent string, modes record.ModeVocabulary) string {
	modes = record.Modes(modes)
	if !contains(DelegationKinds, kind) {
		return "delegation kind " + rubyInspectText(kind) + " must be " + strings.Join(DelegationKinds, " or ")
	}
	if kind == "human" {
		if mode == record.ModeOpen {
			return "mode \"open\" (agent decides) belongs to a named agent, not a person"
		}
		// A mode is optional for a person — it says what KIND of delegation this
		// is, not who holds it — but it is still a member of the vocabulary.
		if mode != "" && !modes.Valid(mode) {
			return "mode " + rubyInspectText(mode) + " must be one of " + modes.Quoted()
		}
		if !validEmail(assignee) {
			return "assignee " + rubyInspectText(assignee) + " must be an email address " +
				"(local@domain.tld, no whitespace or control characters, at most " +
				itoa(AssigneeLimit) + " chars)"
		}
		return ""
	}
	switch {
	case (mode == "" || mode == record.ModeOpen) && agent != "":
		// Left to the named agent: stored as record.ModeOpen.
	case mode == "" || mode == record.ModeOpen:
		return "an agent-pool delegation needs a mode, one of " + modes.Quoted() +
			"; name an agent (--agent) to leave the mode to it"
	case !modes.Valid(mode):
		return "mode " + rubyInspectText(mode) + " must be one of " + modes.Quoted()
	}
	if assignee != "" {
		return "an agent delegation is claimed by a worker, not assigned"
	}
	return ""
}

// settleDelegationOnClose drops an UNCLAIMED agent marker when a task closes.
// A claimed marker stays: it records who did the work.
func settleDelegationOnClose(target *record.Record) {
	existing := delegationMarker(*target)
	if existing != nil && markerKind(existing) == "agent" && markerStatus(existing) == DelegationReady {
		target.Delete(DelegationField)
	}
}

func settledDelegation(existing, candidate marker) bool {
	for _, key := range record.DelegationKeyOrder {
		if key != "at" && existing.text(key) != candidate.text(key) {
			return false
		}
	}
	// A key the existing marker carries that the candidate does not is a real
	// difference, so an unknown forward-compatible member cannot be silently
	// dropped by a "settled" verdict.
	for key := range existing {
		if _, kept := candidate[key]; key != "at" && !kept {
			return false
		}
	}
	return true
}

// orderedDelegation is Delegation.ordered: the declared key order first with
// absent members dropped, then any forward-compatible member in source order.
func orderedDelegation(values marker, sourceOrder []string) json.RawMessage {
	ordered := []record.Field{}
	emitted := map[string]bool{}
	for _, key := range append(append([]string{}, record.DelegationKeyOrder...), sourceOrder...) {
		if emitted[key] || values.text(key) == "" {
			continue
		}
		emitted[key] = true
		ordered = append(ordered, record.Field{Key: key, Value: values[key]})
	}
	return record.ObjectRaw(ordered)
}

// marker is one stored delegation by member, each value as JSON. The plans read
// and write its text members; an object member, ours or one a newer Tasks
// added, passes through a rewrite as the object it is.
type marker map[string]json.RawMessage

// text is a string member's value, any other member's JSON, and "" when absent.
func (m marker) text(key string) string {
	raw := m[key]
	var text string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		return text
	}
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// set writes a text member. Empty text is absent.
func (m marker) set(key, value string) {
	if value == "" {
		delete(m, key)
		return
	}
	m[key] = record.RawString(value)
}

func (m marker) clone() marker { return maps.Clone(m) }

// delegationMarker reads a record's marker. A value that is not an object is
// not a marker.
func delegationMarker(parsed record.Record) marker {
	raw, present := parsed.Get(DelegationField)
	if !present {
		return nil
	}
	fields, err := record.Fields(raw)
	if err != nil {
		return nil
	}
	members := marker{}
	for _, field := range fields {
		members[field.Key] = bytes.TrimSpace(field.Value)
	}
	return members
}

func markerOrder(parsed record.Record) []string {
	raw, present := parsed.Get(DelegationField)
	if !present {
		return nil
	}
	fields, err := record.Fields(raw)
	if err != nil {
		return nil
	}
	order := make([]string, 0, len(fields))
	for _, field := range fields {
		order = append(order, field.Key)
	}
	return order
}

func markerKind(m marker) string   { return m.text("kind") }
func markerStatus(m marker) string { return m.text("status") }

// DelegationStamp is the second-resolution UTC instant every marker records.
func DelegationStamp(instant time.Time) string { return record.DelegationStamp(instant) }

func decodeAny(raw json.RawMessage) any {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func validIdentifier(value string) bool { return record.DelegationIdentifier(value) }
func validEmail(value string) bool      { return record.DelegationEmail(value) }
func rubyInspectText(value string) string {
	return record.RubyInspect(value)
}
