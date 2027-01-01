package store

import (
	"strings"
	"time"

	"github.com/marcus/tasks/internal/record"
)

// ProgressInterval is the least time between two written progress lines on one
// claim. Each one rewrites the whole file and sends it to every device.
const ProgressInterval = 15 * time.Second

// endClaim turns a marker back into unclaimed work: no holder, and nothing the
// last holder said about it.
func (m marker) endClaim() {
	m.set("status", DelegationReady)
	m.set("assignee", "")
	delete(m, record.ProgressField)
	delete(m, record.ResultField)
}

// heldClaim refuses a write that only the claim the caller names may make, or
// nil. The worker id alone is not enough: the same agent can hold the task
// again after a send back, and a delayed retry must not answer the new round.
func heldClaim(target *record.Record, existing marker, request DelegationRequest, what string) *delegationPlan {
	if existing == nil {
		return &delegationPlan{status: MutationInvalid, errors: []string{"task is not delegated"}}
	}
	if plan := delegationIneligible(target, "worked on"); plan != nil {
		return plan
	}
	worker, claimedAt := strings.TrimSpace(request.Worker), strings.TrimSpace(request.ClaimedAt)
	if worker == "" || markerKind(existing) != "agent" || markerStatus(existing) != DelegationClaimed ||
		existing.text("assignee") != worker || existing.text("at") != claimedAt {
		return &delegationPlan{
			status: MutationConflict, errors: []string{what + " requires a matching claim"},
			holder: existing.text("assignee"), at: existing.text("at"),
		}
	}
	return nil
}

func handoverOf(target record.Record) record.Handover {
	raw, _ := target.Get(DelegationField)
	return record.HandoverOf(raw)
}

// planProgress writes the one line the holding worker says about its work. It
// is display data: not an undo step, not an edit, and written at most once per
// ProgressInterval. A line sent sooner is dropped without an error, so an
// agent never has to wait or retry.
func (s *Store) planProgress(target *record.Record, request DelegationRequest) delegationPlan {
	existing := delegationMarker(*target)
	if plan := heldClaim(target, existing, request, "progress"); plan != nil {
		return *plan
	}
	text := strings.TrimSpace(request.Text)
	if problems := record.HandoverErrors(record.ProgressField, text); len(problems) > 0 {
		return delegationPlan{status: MutationInvalid, errors: problems}
	}
	now := handoverOf(*target)
	if now.Result != nil {
		return delegationPlan{status: MutationInvalid,
			errors: []string{"a result is waiting for review"}}
	}
	if now.Progress != nil {
		if now.Progress.Text == text {
			return delegationPlan{status: MutationOK, noChange: true}
		}
		if last, err := time.Parse(time.RFC3339, now.Progress.At); err == nil {
			if since := s.now().Sub(last); since >= 0 && since < ProgressInterval {
				wait := ProgressInterval - since
				return delegationPlan{status: MutationOK, noChange: true,
					retryAfter: int((wait + time.Second - 1) / time.Second)}
			}
		}
	}
	candidate := existing.clone()
	candidate[record.ProgressField] = record.HandoverRaw(record.ProgressField, record.HandoverNote{
		Text: text, At: record.HandoverStamp(s.now(), existing.text("at"), now.Progress),
		Worker: existing.text("assignee"), ClaimedAt: existing.text("at")})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, ephemeral: true}
}

// planResult hands the work in. The claim stays, and the task waits for its
// owner to complete it, send it back, or undelegate it. A claim hands in once:
// the owner may already be reading the result, so a worker that wants it back
// releases and claims again.
func (s *Store) planResult(target *record.Record, request DelegationRequest) delegationPlan {
	existing := delegationMarker(*target)
	if plan := heldClaim(target, existing, request, "a result"); plan != nil {
		return *plan
	}
	summary, workRef := strings.TrimSpace(request.Text), strings.TrimSpace(request.WorkRef)
	if problems := record.HandoverErrors(record.ResultField, summary); len(problems) > 0 {
		return delegationPlan{status: MutationInvalid, errors: problems}
	}
	if workRef != "" {
		if problems := record.DelegationWorkRefErrors(workRef); len(problems) > 0 {
			return delegationPlan{status: MutationInvalid, errors: problems[:1]}
		}
	}
	if waiting := handoverOf(*target).Result; waiting != nil {
		if waiting.Text == summary && (workRef == "" || workRef == existing.text("work_ref")) {
			return delegationPlan{status: MutationOK, noChange: true}
		}
		return delegationPlan{status: MutationInvalid,
			errors: []string{"a result is already waiting for review; release the claim to take it back"}}
	}
	candidate := existing.clone()
	if workRef != "" {
		candidate.set("work_ref", workRef)
	}
	candidate[record.ResultField] = record.HandoverRaw(record.ResultField, record.HandoverNote{
		Text: summary, At: record.HandoverStamp(s.now(), existing.text("at"), nil),
		Worker: existing.text("assignee"), ClaimedAt: existing.text("at")})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "result: " + target.String("title")}
}

// planSendBack returns a result to the agent that handed it in. The task is
// ready again, which is what every agent already looks for, and reserved for
// that agent, because the note answers it.
func (s *Store) planSendBack(target *record.Record, note string) delegationPlan {
	existing := delegationMarker(*target)
	if plan := delegationIneligible(target, "sent back"); plan != nil {
		return *plan
	}
	if handoverOf(*target).Result == nil {
		return delegationPlan{status: MutationInvalid, errors: []string{"no result is waiting for review"}}
	}
	note = strings.TrimSpace(note)
	if problems := record.HandoverErrors(record.SentBackField, note); len(problems) > 0 {
		return delegationPlan{status: MutationInvalid, errors: problems}
	}
	fileResult(target)
	appendNote(target, "- Sent back: "+note)

	candidate := existing.clone()
	if candidate.text("agent") == "" {
		if worker := record.AgentFromIdentity(existing.text("assignee")); record.AgentNameError(worker) == "" {
			candidate.set("agent", worker)
		}
	}
	candidate.endClaim()
	// Later than the claim it ends, so neither that claim's identity nor the
	// `ready` stamp a wake looks for can come round again.
	stamp := record.HandoverStamp(s.now(), "", &record.HandoverNote{At: existing.text("at")})
	candidate.set("at", stamp)
	candidate[record.SentBackField] = record.HandoverRaw(record.SentBackField, record.HandoverNote{Text: note, At: stamp})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "send back: " + target.String("title")}
}

// fileResult copies a waiting result into the task's notes. Every write that
// takes one off the marker calls it first, so a result is never lost. The entry
// has no date, so that every device writes the same text for the same result.
func fileResult(target *record.Record) {
	result := handoverOf(*target).Result
	if result == nil {
		return
	}
	worker := result.Worker
	if name := record.AgentFromIdentity(worker); name != "" {
		worker = name
	}
	appendNote(target, "- Result from "+worker+": "+result.Text)
}

// appendNote adds one list entry to the notes, its later lines indented under
// the first.
func appendNote(target *record.Record, entry string) {
	lines := strings.Split(entry, "\n")
	for index := 1; index < len(lines); index++ {
		if lines[index] != "" {
			lines[index] = "  " + lines[index]
		}
	}
	target.SetOptional("body", record.RawString(appendBodyLine(target.String("body"), strings.Join(lines, "\n"))))
}
