package store

import (
	"strings"
	"testing"
)

func delegatedLine(t *testing.T, store *Store, id string) string {
	t.Helper()
	for _, line := range strings.Split(readStore(t, store), "\n") {
		if strings.Contains(line, `"id":"`+id+`"`) {
			return line
		}
	}
	t.Fatalf("no line for %s", id)
	return ""
}

// The acceptance test: approve and delegate is one write, one journal entry,
// one undo that restores the exact prior bytes, and a redo that reapplies.
func TestApproveAndDelegateIsOneWriteAndOneUndo(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	before := readStore(t, store)

	result := store.ApproveAndDelegateProposal("ccee0002", "", ProposalDelegation{
		Kind: "agent", Mode: "research", Agent: "clara", Note: "Find the form.",
	}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("status = %q %v", result.Status, result.Errors)
	}
	if result.Summary.Action != ProposalApproveDelegate || result.Summary.From != "PROPOSED" || result.Summary.To != "TODO" {
		t.Errorf("summary = %+v", result.Summary)
	}
	line := delegatedLine(t, store, "ccee0002")
	want := `"delegation":{"kind":"agent","mode":"research","status":"ready","at":"2026-03-14T15:09:26Z","note":"Find the form.","agent":"clara"}`
	if !strings.Contains(line, `"state":"TODO"`) || !strings.Contains(line, want) {
		t.Fatalf("line = %s", line)
	}
	after := readStore(t, store)
	label := "approve and delegate proposal: Renew the passport → clara (research)"
	if outcome, got := store.HistoryStep(-1); outcome != HistoryOK || got != label {
		t.Fatalf("undo = %q %q", outcome, got)
	}
	if got := readStore(t, store); got != before {
		t.Fatalf("undo did not restore the exact bytes:\n%s", got)
	}
	if outcome, _ := store.HistoryStep(-1); outcome != HistoryEmpty {
		t.Fatalf("second undo = %q, want one entry", outcome)
	}
	if outcome, _ := store.HistoryStep(1); outcome != HistoryOK || readStore(t, store) != after {
		t.Fatal("redo did not reapply")
	}
}

// A batch: every decided task lands in TODO, only the roots carry the marker,
// and a person's root waits in WAITING unless KeepState.
func TestBatchApproveAndDelegateMarksOnlyTheRoots(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0005", "ccee0006", "ccee0002"),
		Delegate: &ProposalDelegation{Kind: "human", Assignee: "pat@example.com"},
	}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("status = %q %v", result.Status, result.Errors)
	}
	if result.Summary.To != "WAITING" {
		t.Errorf("summary = %+v", result.Summary)
	}
	for id, state := range map[string]string{"ccee0005": "WAITING", "ccee0002": "WAITING", "ccee0006": "TODO", "ccee0007": "INBOX"} {
		if line := delegatedLine(t, store, id); !strings.Contains(line, `"state":"`+state+`"`) {
			t.Errorf("%s: want %s: %s", id, state, line)
		}
	}
	for id, marked := range map[string]bool{"ccee0005": true, "ccee0002": true, "ccee0006": false} {
		if got := strings.Contains(delegatedLine(t, store, id), `"delegation"`); got != marked {
			t.Errorf("%s marker = %v, want %v", id, got, marked)
		}
	}
	if peek := store.PeekHistory(); peek.Undo == nil || *peek.Undo != "approve and delegate 3 proposals → pat@example.com" {
		t.Fatalf("label = %v", peek.Undo)
	}

	kept, _ := writerFixture(t, proposalBatchFixture)
	result = kept.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002"),
		Delegate: &ProposalDelegation{Kind: "human", Assignee: "pat@example.com", Mode: "refine", KeepState: true},
	}, sweepDay)
	if result.Status != MutationOK || result.Summary.To != "TODO" {
		t.Fatalf("keep state = %q %+v", result.Status, result.Summary)
	}
	if line := delegatedLine(t, kept, "ccee0002"); !strings.Contains(line, `"state":"TODO"`) {
		t.Fatalf("keep state line = %s", line)
	}
}

// All or nothing: a bad intent, a stale revision, a non-proposal or a left-out
// proposed descendant refuses the whole batch with nothing written.
func TestApproveAndDelegateRefusesTheWholeBatch(t *testing.T) {
	cases := []struct {
		name     string
		items    []ProposalBatchItem
		delegate ProposalDelegation
		complete bool
		want     string
	}{
		{"bad mode", batchItems("ccee0002", "ccee0003"), ProposalDelegation{Kind: "agent", Mode: "vibes"}, false, `mode "vibes"`},
		{"bad address", batchItems("ccee0002"), ProposalDelegation{Kind: "human", Assignee: "@work"}, false, `assignee "@work"`},
		{"bad agent", batchItems("ccee0002"), ProposalDelegation{Kind: "agent", Mode: "research", Agent: "pat@localhost"}, false, `agent "pat@localhost"`},
		{"reserved agent", batchItems("ccee0002"), ProposalDelegation{Kind: "agent", Mode: "research", Agent: "pool"}, false, "reserved"},
		{"agent on a person", batchItems("ccee0002"), ProposalDelegation{Kind: "human", Assignee: "pat@example.com", Agent: "clara"}, false, "named agent"},
		{"long note", batchItems("ccee0002"), ProposalDelegation{Kind: "agent", Mode: "research", Note: strings.Repeat("x", 2001)}, false, "at most 2000"},
		{"complete", batchItems("ccee0002"), ProposalDelegation{Kind: "agent", Mode: "research"}, true, "a completed task cannot be delegated"},
		{"non-proposal", batchItems("ccee0002", "ccee0008"), ProposalDelegation{Kind: "agent", Mode: "research"}, false, "not PROPOSED"},
		{"left-out child", batchItems("ccee0005"), ProposalDelegation{Kind: "agent", Mode: "research"}, false, "decide proposed descendants first"},
		{"stale", []ProposalBatchItem{{ID: "ccee0002"}, {ID: "ccee0003", ExpectedRevision: "v1:0000000000000000:0000000000000000:0000000000000000"}}, ProposalDelegation{Kind: "agent", Mode: "research"}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := writerFixture(t, proposalBatchFixture)
			before := readStore(t, store)
			delegate := tc.delegate
			result := store.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: tc.items,
				Complete: tc.complete, Delegate: &delegate}, sweepDay)
			if result.Status == MutationOK {
				t.Fatal("refusal expected")
			}
			if tc.want != "" && !strings.Contains(strings.Join(result.Errors, "\n"), tc.want) {
				t.Errorf("errors = %v, want %q", result.Errors, tc.want)
			}
			if readStore(t, store) != before {
				t.Error("a refused batch wrote")
			}
		})
	}
	store, _ := writerFixture(t, proposalBatchFixture)
	result := store.DecideProposals(ProposalBatch{Action: ProposalReject, Items: batchItems("ccee0002"),
		Delegate: &ProposalDelegation{Kind: "agent", Mode: "research"}}, sweepDay)
	if result.Status != MutationInvalid || result.FirstError() != "only an approval can also delegate the task" {
		t.Fatalf("reject with delegate = %q %v", result.Status, result.Errors)
	}
}

// A batch of one writes what the single route writes, label included.
func TestApproveAndDelegateBatchOfOneMatchesTheSingleRoute(t *testing.T) {
	intent := ProposalDelegation{Kind: "agent", Mode: "implement"}
	single, _ := writerFixture(t, proposalBatchFixture)
	batch, _ := writerFixture(t, proposalBatchFixture)
	if result := single.ApproveAndDelegateProposal("ccee0003", "", intent, sweepDay); result.Status != MutationOK {
		t.Fatalf("single = %q %v", result.Status, result.Errors)
	}
	if result := batch.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0003"),
		Delegate: &intent}, sweepDay); result.Status != MutationOK {
		t.Fatalf("batch = %q %v", result.Status, result.Errors)
	}
	if readStore(t, single) != readStore(t, batch) {
		t.Fatal("single and batch of one wrote different bytes")
	}
	if a, b := single.PeekHistory(), batch.PeekHistory(); *a.Undo != *b.Undo ||
		*a.Undo != "approve and delegate proposal: Book the dentist → agent pool (implement)" {
		t.Fatalf("labels = %q, %q", *a.Undo, *b.Undo)
	}
}

// A reservation: only the named agent (any case) may claim; release keeps it;
// a restated mode keeps it; any clears it; a person replacing it drops it.
func TestNamedAgentReservationLifecycle(t *testing.T) {
	store, _ := writerFixture(t, fixtureStore)
	delegate := func(request DelegationRequest) MutationResult {
		request.ID, request.Verb = "1a2b3c02", VerbDelegate
		return store.WriteDelegation(request)
	}
	if result := delegate(DelegationRequest{Kind: "agent", Mode: "research", Agent: "Clara", SetAgent: true}); result.Status != MutationOK {
		t.Fatalf("delegate = %q %v", result.Status, result.Errors)
	}
	if peek := store.PeekHistory(); *peek.Undo != "delegate research → Clara: Skim the release notes" {
		t.Errorf("label = %q", *peek.Undo)
	}
	claim := store.Claim("1a2b3c02", "wren", "")
	if claim.Status != MutationConflict || claim.Summary.ReservedFor != "Clara" || claim.FirstError() != "reserved for Clara" {
		t.Fatalf("claim by another worker = %q %+v %v", claim.Status, claim.Summary, claim.Errors)
	}
	if result := store.Claim("1a2b3c02", "clara", ""); result.Status != MutationOK {
		t.Fatalf("claim by the reserved agent = %q %v", result.Status, result.Errors)
	}
	if line := delegatedLine(t, store, "1a2b3c02"); !strings.Contains(line, `"status":"claimed","assignee":"clara","at":"2026-03-14T15:09:26Z","agent":"Clara"}`) {
		t.Fatalf("claimed line = %s", line)
	}
	if result := store.Release("1a2b3c02", "clara", false, ""); result.Status != MutationOK {
		t.Fatalf("release = %q", result.Status)
	}
	if line := delegatedLine(t, store, "1a2b3c02"); !strings.Contains(line, `"status":"ready","at":"2026-03-14T15:09:26Z","agent":"Clara"}`) {
		t.Fatalf("release dropped the reservation: %s", line)
	}
	if result := delegate(DelegationRequest{Kind: "agent", Mode: "implement"}); result.Status != MutationOK {
		t.Fatalf("restate = %q", result.Status)
	}
	if line := delegatedLine(t, store, "1a2b3c02"); !strings.Contains(line, `"agent":"Clara"`) {
		t.Fatalf("an omitted agent cleared the reservation: %s", line)
	}
	if result := delegate(DelegationRequest{Kind: "agent", Mode: "implement", SetAgent: true}); result.Status != MutationOK {
		t.Fatalf("clear = %q", result.Status)
	}
	if line := delegatedLine(t, store, "1a2b3c02"); strings.Contains(line, `"agent":"`) {
		t.Fatalf("clearing kept the reservation: %s", line)
	}
	if result := store.Claim("1a2b3c02", "wren", ""); result.Status != MutationOK {
		t.Fatalf("pool claim = %q", result.Status)
	}
	if result := store.Undelegate("1a2b3c02", ""); result.Status != MutationOK {
		t.Fatalf("undelegate = %q", result.Status)
	}
	if result := delegate(DelegationRequest{Kind: "agent", Mode: "implement", Agent: "clara", SetAgent: true}); result.Status != MutationOK {
		t.Fatalf("re-reserve = %q", result.Status)
	}
	if result := delegate(DelegationRequest{Kind: "human", Assignee: "pat@example.com"}); result.Status != MutationOK {
		t.Fatalf("to a person = %q %v", result.Status, result.Errors)
	}
	if line := delegatedLine(t, store, "1a2b3c02"); strings.Contains(line, `"agent":"`) {
		t.Fatalf("a person kept the agent reservation: %s", line)
	}
	for _, bad := range []string{"@work", "any", strings.Repeat("a", 65)} {
		result := delegate(DelegationRequest{Kind: "agent", Mode: "implement", Agent: bad, SetAgent: true})
		if result.Status != MutationInvalid || !strings.HasPrefix(result.FirstError(), "agent ") {
			t.Errorf("agent %q = %q %v", bad, result.Status, result.Errors)
		}
	}
}

// The reservation is standing intent, like the mode: a recurring task's next
// occurrence waits for the same named agent.
func TestRecurrenceRollCarriesTheNamedAgent(t *testing.T) {
	store, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"aa000001","title":"Inbox"}
{"type":"task","id":"aa000010","parent":"aa000001","state":"TODO","title":"Agent work","scheduled":"2026-06-08","recur":".+1w","delegation":{"kind":"agent","mode":"research","status":"claimed","assignee":"clara","at":"2026-06-01T10:00:00Z","agent":"clara"}}
`)
	mustOK(t, patch(t, store, "aa000010", FieldState, TextValue("DONE")))
	stored := line(t, store, "aa000010")
	if !strings.Contains(stored, `"status":"ready","at":"2026-03-14T15:09:26Z","agent":"clara"}`) {
		t.Fatalf("the roll lost the reservation: %s", stored)
	}
}

// A named agent may be sent no mode; it then decides how far to go. The pool
// may not, and the refusal says how to leave the mode to an agent.
func TestNamedAgentMayBeSentNoMode(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	result := store.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0003"),
		Delegate: &ProposalDelegation{Kind: "agent", Agent: "clara"}}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("modeless approve = %q %v", result.Status, result.Errors)
	}
	if line := delegatedLine(t, store, "ccee0002"); !strings.Contains(line,
		`"delegation":{"kind":"agent","mode":"open","status":"ready","at":"2026-03-14T15:09:26Z","agent":"clara"}`) {
		t.Fatalf("line = %s", line)
	}
	if peek := store.PeekHistory(); *peek.Undo != "approve and delegate 2 proposals → clara (agent decides)" {
		t.Fatalf("label = %q", *peek.Undo)
	}
	if claim := store.Claim("ccee0002", "clara", ""); claim.Status != MutationOK {
		t.Fatalf("claim of a modeless reservation = %q %v", claim.Status, claim.Errors)
	}

	pool := store.WriteDelegation(DelegationRequest{ID: "ccee0008", Verb: VerbDelegate, Kind: "agent"})
	if pool.Status != MutationInvalid || !strings.Contains(pool.FirstError(), "an agent-pool delegation needs a mode") {
		t.Fatalf("modeless pool = %q %v", pool.Status, pool.Errors)
	}
	named := store.WriteDelegation(DelegationRequest{ID: "ccee0008", Verb: VerbDelegate, Kind: "agent",
		Agent: "wren", SetAgent: true})
	if named.Status != MutationOK {
		t.Fatalf("modeless delegate = %q %v", named.Status, named.Errors)
	}
	if peek := store.PeekHistory(); *peek.Undo != "delegate → wren (agent decides): Accepted work" {
		t.Fatalf("label = %q", *peek.Undo)
	}
	// Restating with no agent keeps wren, so the mode may still be left out.
	if kept := store.WriteDelegation(DelegationRequest{ID: "ccee0008", Verb: VerbDelegate, Kind: "agent",
		Note: "Take your time.", SetNote: true}); kept.Status != MutationOK {
		t.Fatalf("restated modeless reservation = %q %v", kept.Status, kept.Errors)
	}
	// open on the pool, or on a person, is refused.
	for _, request := range []DelegationRequest{
		{ID: "ccee0007", Verb: VerbDelegate, Kind: "agent", Mode: "open"},
		{ID: "ccee0007", Verb: VerbDelegate, Kind: "human", Mode: "open", Assignee: "pat@example.com"},
	} {
		if refused := store.WriteDelegation(request); refused.Status != MutationInvalid {
			t.Fatalf("open without a named agent = %q", refused.Status)
		}
	}
	// Clearing the agent with no mode would leave a modeless pool task.
	if cleared := store.WriteDelegation(DelegationRequest{ID: "ccee0008", Verb: VerbDelegate, Kind: "agent",
		SetAgent: true}); cleared.Status != MutationInvalid {
		t.Fatalf("modeless pool by clearing = %q", cleared.Status)
	}
}
