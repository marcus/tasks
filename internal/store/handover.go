package store

import (
	"strings"
	"time"

	"github.com/marcus/tasks/internal/record"
)

// ProgressInterval is the least time between two written progress lines on one
// claim. Each one rewrites the whole file and sends it to every device.
const ProgressInterval = 15 * time.Second

// day is the calendar day a filed result carries.
func (s *Store) day(today string) string {
	if today != "" {
		return today
	}
	return s.now().Format("2006-01-02")
}

// endClaim turns a marker back into unclaimed work: no holder, and nothing the
// last holder said about it.
func (m marker) endClaim() {
	m.set("status", DelegationReady)
	m.set("assignee", "")
	delete(m, record.ProgressField)
	delete(m, record.ResultField)
}

// heldClaim refuses a write only the holding worker may make, or nil.
func heldClaim(target *record.Record, existing marker, worker, what string) *delegationPlan {
	if existing == nil {
		return &delegationPlan{status: MutationInvalid, errors: []string{"task is not delegated"}}
	}
	if plan := delegationIneligible(target, "worked on"); plan != nil {
		return plan
	}
	if worker == "" || markerKind(existing) != "agent" || markerStatus(existing) != DelegationClaimed ||
		existing.text("assignee") != worker {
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
func (s *Store) planProgress(target *record.Record, text, worker string) delegationPlan {
	existing := delegationMarker(*target)
	if plan := heldClaim(target, existing, strings.TrimSpace(worker), "progress"); plan != nil {
		return *plan
	}
	text = strings.TrimSpace(text)
	if problems := record.HandoverErrors(record.ProgressField, text); len(problems) > 0 {
		return delegationPlan{status: MutationInvalid, errors: problems}
	}
	now := handoverOf(*target)
	if now.Result != nil {
		return delegationPlan{status: MutationInvalid,
			errors: []string{"a result is waiting for review; hand in a new result instead"}}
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
		Text: text, At: record.HandoverStamp(s.now(), existing.text("at"), now.Progress)})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, ephemeral: true}
}

// planResult hands the work in. The claim stays, and the task waits for its
// owner to complete it, send it back, or undelegate it. A worker may replace a
// result that is still waiting.
func (s *Store) planResult(target *record.Record, summary, workRef, worker string) delegationPlan {
	existing := delegationMarker(*target)
	if plan := heldClaim(target, existing, strings.TrimSpace(worker), "a result"); plan != nil {
		return *plan
	}
	summary, workRef = strings.TrimSpace(summary), strings.TrimSpace(workRef)
	if problems := record.HandoverErrors(record.ResultField, summary); len(problems) > 0 {
		return delegationPlan{status: MutationInvalid, errors: problems}
	}
	if workRef != "" {
		if problems := record.DelegationWorkRefErrors(workRef); len(problems) > 0 {
			return delegationPlan{status: MutationInvalid, errors: problems[:1]}
		}
	}
	now := handoverOf(*target)
	if now.Result != nil && now.Result.Text == summary && (workRef == "" || workRef == existing.text("work_ref")) {
		return delegationPlan{status: MutationOK, noChange: true}
	}
	candidate := existing.clone()
	if workRef != "" {
		candidate.set("work_ref", workRef)
	}
	candidate[record.ResultField] = record.HandoverRaw(record.ResultField, record.HandoverNote{
		Text: summary, At: record.HandoverStamp(s.now(), existing.text("at"), now.Result)})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "result: " + target.String("title")}
}

// planSendBack returns a result to the agent that handed it in. The task is
// ready again, which is what every agent already looks for, and reserved for
// that agent, because the note answers it.
func (s *Store) planSendBack(target *record.Record, note, today string) delegationPlan {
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
	fileResult(target, today)
	appendNote(target, "- Sent back ["+today+"]: "+note)

	candidate := existing.clone()
	if candidate.text("agent") == "" {
		if worker := record.AgentFromIdentity(existing.text("assignee")); record.AgentNameError(worker) == "" {
			candidate.set("agent", worker)
		}
	}
	candidate.endClaim()
	stamp := record.HandoverStamp(s.now(), existing.text("at"), nil)
	candidate.set("at", stamp)
	candidate[record.SentBackField] = record.HandoverRaw(record.SentBackField, record.HandoverNote{Text: note, At: stamp})
	target.Set(DelegationField, orderedDelegation(candidate, markerOrder(*target)))
	return delegationPlan{status: MutationOK, label: "send back: " + target.String("title")}
}

// fileResult copies a waiting result into the task's notes. Every write that
// takes one off the marker calls it first, so a result is never lost.
func fileResult(target *record.Record, today string) {
	result := handoverOf(*target).Result
	if result == nil {
		return
	}
	worker := delegationMarker(*target).text("assignee")
	if name := record.AgentFromIdentity(worker); name != "" {
		worker = name
	}
	appendNote(target, "- Result from "+worker+" ["+today+"]: "+result.Text)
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
