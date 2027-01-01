package merge

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/record"
)

// DelegationSide is what one side says about a task's delegation. Its state is
// part of that: completing a task accepts the result waiting on it.
type DelegationSide struct {
	State  string
	Marker json.RawMessage
}

type delegationChoice struct {
	marker   json.RawMessage
	conflict bool
	reason   string
}

// chooseDelegation is the one rule for two copies of a marker, used by the Git
// merge and, through DelegationSettled, by sync. docs/cli-spec.md states it.
//
// Who holds the task is picked by a SINGLE total order over the two values,
// never by asking which side changed it or which record was written last. The
// merge is applied pairwise and its base changes as devices merge, so a rule
// that read either could make three devices converge on DIFFERENT holders
// depending on the order they happened to sync. The base only detects a
// removal, reports conflicts, and settles plain members within one claim.
//
// Progress is display data. It never makes or joins a conflict.
func chooseDelegation(base, ours, theirs DelegationSide) delegationChoice {
	if sameValue(ours.Marker, theirs.Marker) {
		return delegationChoice{marker: ours.Marker}
	}
	live := func(side DelegationSide) DelegationSide {
		if !nilValue(side.Marker) {
			side.Marker = record.LiveDelegation(side.Marker)
		}
		return side
	}
	base, ours, theirs = live(base), live(ours), live(theirs)
	oursChanged := !sameDelegation(ours.Marker, base.Marker)
	theirsChanged := !sameDelegation(theirs.Marker, base.Marker)

	// Completing a task decides on what that side held: the worker, and the
	// result or the lack of one. Nothing the other side brings may be credited
	// with it. Only a removal overrides that, and it contradicts an acceptance.
	for _, pair := range [][2]DelegationSide{{ours, theirs}, {theirs, ours}} {
		done, open := pair[0], pair[1]
		if base.State == "" || terminalStates[base.State] || !terminalStates[done.State] || terminalStates[open.State] {
			continue
		}
		accepted, offered := liveResult(done.Marker), liveResult(open.Marker)
		switch {
		case nilValue(open.Marker):
			if !nilValue(base.Marker) && accepted != nil {
				return delegationChoice{conflict: true, reason: ReasonRemovalWins}
			}
		case offered != nil && (accepted == nil || *accepted != *offered):
			// A copy of the base's result is one this side moved on from, not a
			// competing answer.
			return delegationChoice{marker: done.Marker, reason: ReasonCompleted,
				conflict: !sameDelegation(open.Marker, base.Marker)}
		case delegationClaimed(done.Marker) && !sameClaim(ours.Marker, theirs.Marker):
			return delegationChoice{marker: done.Marker, reason: ReasonCompleted,
				conflict: !sameDelegation(open.Marker, base.Marker)}
		}
	}

	switch {
	case !nilValue(base.Marker) && (nilValue(ours.Marker) || nilValue(theirs.Marker)):
		return delegationChoice{conflict: oursChanged && theirsChanged, reason: ReasonRemovalWins}
	case nilValue(ours.Marker):
		return delegationChoice{marker: theirs.Marker}
	case nilValue(theirs.Marker):
		return delegationChoice{marker: ours.Marker}
	case sameClaim(ours.Marker, theirs.Marker):
		marker, conflict := mergeClaim(base.Marker, ours.Marker, theirs.Marker)
		return delegationChoice{marker: marker, conflict: conflict, reason: ReasonSameClaim}
	}
	winner := delegationMax(ours.Marker, theirs.Marker)
	choice := delegationChoice{marker: winner, reason: delegationReason(ours.Marker, theirs.Marker)}
	// A change only one side made is a conflict only when the order OVERRULES
	// it, as when the other device still holds the claim that was released.
	switch {
	case oursChanged && theirsChanged:
		choice.conflict = !sameDelegation(ours.Marker, theirs.Marker)
	case oursChanged:
		choice.conflict = !sameDelegation(winner, ours.Marker)
	case theirsChanged:
		choice.conflict = !sameDelegation(winner, theirs.Marker)
	}
	return choice
}

// DelegationSettled reports whether merged is the marker the rule gives and no
// edit was overruled to get it.
func DelegationSettled(base, ours, theirs DelegationSide, merged json.RawMessage) bool {
	choice := chooseDelegation(base, ours, theirs)
	if choice.conflict || nilValue(merged) || nilValue(choice.marker) {
		return !choice.conflict && nilValue(merged) && nilValue(choice.marker)
	}
	return sameValue(record.LiveDelegation(merged), record.LiveDelegation(choice.marker))
}

func liveResult(marker json.RawMessage) *record.HandoverNote { return record.HandoverOf(marker).Result }

// sameDelegation compares two live markers apart from their progress lines.
func sameDelegation(left, right json.RawMessage) bool {
	return sameValue(record.WithoutProgress(left), record.WithoutProgress(right))
}

// sameClaim reports two copies of one claim: same round, worker and instant.
func sameClaim(left, right json.RawMessage) bool {
	return delegationClaimed(left) && delegationClaimed(right) &&
		record.DelegationRound(left) == record.DelegationRound(right) &&
		delegationString(left, "assignee") == delegationString(right, "assignee") &&
		delegationString(left, "at") == delegationString(right, "at")
}

// mergeClaim merges two copies of one claim member by member, like a task's
// other fields: nothing in here can change who holds it. Two different changes
// are a conflict settled by the values, not by the newer record, so that three
// devices agree whatever order they merge in.
func mergeClaim(base, ours, theirs json.RawMessage) (json.RawMessage, bool) {
	before, left, right := delegationMembers(base), delegationMembers(ours), delegationMembers(theirs)
	conflict := false
	kept := []record.Field{}
	for _, key := range orderedUnion(left.keys, right.keys) {
		was, here, there := before.values[key], left.values[key], right.values[key]
		value := here
		switch {
		case sameValue(here, there):
		case key == record.ProgressField:
			if laterMember(there, here) {
				value = there
			}
		case key == record.ResultField:
			// A claim hands in once, so a side without one has not seen it yet.
			if !nilValue(here) && !nilValue(there) {
				conflict = true
			}
			if laterMember(there, here) {
				value = there
			}
		case sameValue(here, was):
			value = there
		case sameValue(there, was):
		default:
			conflict = true
			if nilValue(here) || !nilValue(there) && canonical(there) < canonical(here) {
				value = there
			}
		}
		if !nilValue(value) {
			kept = append(kept, record.Field{Key: key, Value: value})
		}
	}
	merged := record.ObjectRaw(kept)
	if text, err := record.NestedCanonical(delegationField, merged); err == nil {
		merged = json.RawMessage(text)
	}
	return merged, conflict
}

func delegationMembers(raw json.RawMessage) *entry {
	members := newEntry()
	if fields, err := record.Fields(raw); err == nil {
		for _, field := range fields {
			members.set(field.Key, field.Value)
		}
	}
	return members
}

// laterMember orders two progress lines or results by their stamp, then bytes.
func laterMember(left, right json.RawMessage) bool {
	if nilValue(left) || nilValue(right) {
		return nilValue(right)
	}
	if byAt := strings.Compare(delegationString(left, "at"), delegationString(right, "at")); byAt != 0 {
		return byAt > 0
	}
	return canonical(left) > canonical(right)
}

func mergeDelegation(merged *entry, base, ours, theirs *entry, event *Event) {
	side := func(of *entry) DelegationSide {
		return DelegationSide{State: of.str("state"), Marker: valueOf(of, delegationField)}
	}
	choice := chooseDelegation(side(base), side(ours), side(theirs))
	merged.assign(delegationField, choice.marker)
	if choice.conflict {
		event.Conflicts = append(event.Conflicts, delegationField)
		event.Delegation = &DelegationEvent{Reason: choice.reason, Holder: delegationAssignee(choice.marker)}
	}
}

// keepResults files a result the merge would otherwise drop: one that a side or
// the base holds and that is neither on the merged marker nor in the merged
// notes gets the entry a local write would have made, and is a conflict.
func keepResults(merged *entry, base, ours, theirs *entry, event *Event) {
	if base != nil && (displayOnly(ours, base) || displayOnly(theirs, base)) {
		return // one side decided alone, and its own notes are the record
	}
	kept := ""
	if result := record.HandoverOf(merged.get(delegationField)).Result; result != nil {
		kept = record.ResultEntry(*result)
	}
	body := merged.str("body")
	missing := []string{}
	for _, side := range []*entry{base, ours, theirs} {
		result := record.HandoverOf(valueOf(side, delegationField)).Result
		if result == nil {
			continue
		}
		if entry := record.ResultEntry(*result); entry != kept && !strings.Contains("\n"+body+"\n", "\n"+entry+"\n") {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return
	}
	sort.Strings(missing)
	for _, entry := range orderedUnion(missing) {
		if body != "" {
			body += "\n"
		}
		body += entry
	}
	merged.assign("body", record.RawString(body))
	event.Conflicts = append(event.Conflicts, delegationField)
	if event.Delegation == nil {
		event.Delegation = &DelegationEvent{}
	}
	event.Delegation.Filed = true
}

// delegationMax is the greater of two markers under one total order, which is
// what makes the choice associative and commutative:
//
//   - the higher round;
//   - a `claimed` marker over any other, so a live claim is never silently
//     downgraded by an edit that did not go through revocation;
//   - two claims: earlier `at`, then the smaller assignee, first claim wins;
//   - two others: later `at`, the most recent owner intent;
//   - then canonical bytes, without progress.
func delegationMax(left, right json.RawMessage) json.RawMessage {
	// The owner's send back, or an accepted occurrence, ends every claim of an
	// earlier round.
	if byRound := record.DelegationRound(left) - record.DelegationRound(right); byRound != 0 {
		if byRound > 0 {
			return left
		}
		return right
	}
	leftClaimed := delegationClaimed(left)
	rightClaimed := delegationClaimed(right)
	if leftClaimed != rightClaimed {
		if leftClaimed {
			return left
		}
		return right
	}

	byAt := strings.Compare(delegationString(left, "at"), delegationString(right, "at"))
	if byAt != 0 {
		// A claim is ranked by when it was TAKEN (first wins); any other marker
		// by when the owner last stated it (most recent wins).
		preferLeft := byAt > 0
		if leftClaimed {
			preferLeft = byAt < 0
		}
		if preferLeft {
			return left
		}
		return right
	}
	if leftClaimed {
		if byAssignee := strings.Compare(delegationString(left, "assignee"), delegationString(right, "assignee")); byAssignee != 0 {
			if byAssignee < 0 {
				return left
			}
			return right
		}
	}
	// Canonical bytes make the order total: two objects that tie on every
	// meaningful key still resolve the same way on both devices.
	if delegationBytes(record.WithoutProgress(left)) <= delegationBytes(record.WithoutProgress(right)) {
		return left
	}
	return right
}

func delegationReason(oursValue, theirsValue json.RawMessage) string {
	if record.DelegationRound(oursValue) != record.DelegationRound(theirsValue) {
		return ReasonLaterRound
	}
	oursClaimed := delegationClaimed(oursValue)
	if oursClaimed != delegationClaimed(theirsValue) {
		return ReasonClaimHolds
	}
	if oursClaimed {
		return ReasonEarlierClaim
	}
	return ReasonLaterIntent
}

// settleDelegationState reconciles the resolved marker with the rest of the
// resolved record, because the parts were decided independently and only some
// combinations are legal:
//
//   - only a task can carry a delegation; a record whose `type` resolved to
//     something else drops it (defensive — no CLI or API operation turns a
//     delegated task into a section — but the alternative is aborting the whole
//     merge, which would block device sync until a hand repair);
//   - closed keeps a claim or a human delegation verbatim (who did it, and
//     where), but drops a marker still merely `ready` — nothing happened, the
//     same normalization a local close performs;
//   - a task the other side turned back into a proposal carries no delegation.
//
// Without this the merge could emit a record Check rejects, failing the whole
// merge over a pair of individually legal sides.
func settleDelegationState(merged *entry, event *Event) {
	delegation := merged.get(delegationField)
	if !delegationObject(delegation) {
		return
	}
	reason := ""
	switch {
	case merged.str("type") != "task":
		reason = ClearedOnNonTask
	case proposedStates[merged.str("state")]:
		reason = ClearedOnProposal
	case terminalStates[merged.str("state")] && delegationReady(delegation):
		reason = ClearedOnClose
	}
	if reason == "" {
		return
	}
	merged.delete(delegationField)
	if event.Delegation == nil {
		event.Delegation = &DelegationEvent{Reason: reason}
		return
	}
	event.Delegation.Cleared = reason
}

// delegationObject is Delegation.object?: a Hash that is not empty.
func delegationObject(raw json.RawMessage) bool {
	value, ok := delegationDecode(raw)
	return ok && len(value) > 0
}

func delegationClaimed(raw json.RawMessage) bool {
	value, ok := delegationDecode(raw)
	return ok && len(value) > 0 && record.DelegationClaimed(value)
}

func delegationReady(raw json.RawMessage) bool {
	value, ok := delegationDecode(raw)
	return ok && len(value) > 0 && record.DelegationReady(value)
}

func delegationDecode(raw json.RawMessage) (map[string]any, bool) {
	if nilValue(raw) {
		return nil, false
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return nil, false
	}
	return value, true
}

func delegationAssignee(raw json.RawMessage) string {
	value, ok := delegationDecode(raw)
	if !ok {
		return ""
	}
	assignee, isText := value["assignee"].(string)
	if !isText {
		return ""
	}
	return assignee
}

// delegationString is Ruby's `marker[key].to_s`: a missing key is the empty
// string, and a value that is not a string still renders rather than aborting
// the comparison.
func delegationString(raw json.RawMessage, key string) string {
	value, ok := delegationDecode(raw)
	if !ok {
		return ""
	}
	switch typed := value[key].(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return rubyNumber(typed)
	default:
		return canonical(mustJSON(typed))
	}
}

func rubyNumber(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return encoded
}

// delegationBytes is JSON.generate(Delegation.ordered(value)) — the canonical
// spelling of a marker, which is what makes the order total.
func delegationBytes(raw json.RawMessage) string {
	canonicalBytes, err := record.NestedCanonical(delegationField, raw)
	if err != nil {
		return string(raw)
	}
	return canonicalBytes
}
