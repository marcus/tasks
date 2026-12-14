package application

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

func markedItem(marker string) store.Item {
	return store.Item{Delegation: json.RawMessage(marker)}
}

// One entry per target, newest first, the newest mode wins, archived markers
// count, names and addresses compare case-insensitively, and the list is cut
// at twelve.
func TestDelegationTargetsDedupeAndOrder(t *testing.T) {
	live := []store.Item{
		markedItem(`{"kind":"agent","mode":"research","status":"ready","at":"2026-12-10T10:00:00Z","agent":"clara"}`),
		markedItem(`{"kind":"agent","mode":"implement","status":"ready","at":"2026-12-12T10:00:00Z"}`),
		markedItem(`{"kind":"human","status":"delegated","assignee":"pat@example.com","at":"2026-12-11T10:00:00Z"}`),
		{},
	}
	archive := []store.Item{
		markedItem(`{"kind":"agent","mode":"refine","status":"claimed","assignee":"clara","at":"2026-12-13T10:00:00Z","agent":"Clara"}`),
		markedItem(`{"kind":"human","mode":"refine","status":"delegated","assignee":"PAT@example.com","at":"2026-12-01T10:00:00Z"}`),
	}
	got := DelegationTargetsFrom(live, archive)
	want := []DelegationTarget{
		{Kind: "agent", Agent: "Clara", Mode: "refine", At: "2026-12-13T10:00:00Z"},
		{Kind: "agent", Mode: "implement", At: "2026-12-12T10:00:00Z"},
		{Kind: "human", Assignee: "pat@example.com", At: "2026-12-11T10:00:00Z"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("targets = %+v\nwant %+v", got, want)
	}

	many := []store.Item{}
	for index := 0; index < 15; index++ {
		many = append(many, markedItem(fmt.Sprintf(
			`{"kind":"agent","mode":"research","status":"ready","at":"2026-12-%02dT10:00:00Z","agent":"agent%d"}`,
			index+1, index)))
	}
	capped := DelegationTargetsFrom(many)
	if len(capped) != MaxDelegationTargets || capped[0].Agent != "agent14" {
		t.Fatalf("cap = %d, first %+v", len(capped), capped[0])
	}
}

// A named agent with no mode takes the mode last used with that agent, even
// one that dropped out of the twelve shown; with no history it is refused.
func TestNamedAgentModeDefaultsToTheLastOneUsed(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	outcome := h.app.DelegateTask(DelegationCommand{
		ID: fixGarden, Kind: "agent", AgentName: "clara", SetAgent: true,
	}, nil)
	if outcome.OK() || !strings.Contains(outcome.FirstError(), "a mode is required to delegate to clara") {
		t.Fatalf("no history = %q %v", outcome.Status, outcome.Errors)
	}
	if outcome := h.app.DelegateTask(DelegationCommand{
		ID: fixGarden, Kind: "agent", Mode: "refine", AgentName: "clara", SetAgent: true,
	}, nil); !outcome.OK() {
		t.Fatalf("delegate = %q %v", outcome.Status, outcome.Errors)
	}
	outcome = h.app.DelegateTask(DelegationCommand{
		ID: fixPlants, Kind: "agent", AgentName: "Clara", SetAgent: true,
	}, nil)
	if !outcome.OK() || outcome.Delegation.Delegation["mode"] != "refine" {
		t.Fatalf("defaulted = %q %v %+v", outcome.Status, outcome.Errors, outcome.Delegation)
	}
	// The pool spelling is not a named agent, so nothing is defaulted.
	if outcome := h.app.DelegateTask(DelegationCommand{
		ID: fixPR, Kind: "agent", AgentName: "any", SetAgent: true,
	}, nil); outcome.OK() {
		t.Fatal("a pool delegation with no mode must be refused")
	}
	h.assertChecks()
}

// Approve and delegate through the application: the kind is inferred from an
// assignee, a clearing word in the note leaves none, and the mode defaults for
// a named agent.
func TestApproveAndDelegateThroughTheApplication(t *testing.T) {
	h := newHarness(t, harnessOptions{live: fixtureStore +
		`{"type":"task","id":"aaaa00b1","parent":"aaaa0009","state":"PROPOSED","title":"Proposal one"}
{"type":"task","id":"aaaa00b2","parent":"aaaa0009","state":"PROPOSED","title":"Proposal two"}
`})
	outcome := h.app.DecideProposal(ProposalDecision{ID: "aaaa00b1", Action: ProposalApprove,
		Delegate: &DelegationIntent{Assignee: "pat@example.com", Note: "off"}}, nil)
	if !outcome.OK() || outcome.Summary.To != "WAITING" {
		t.Fatalf("person = %q %v %+v", outcome.Status, outcome.Errors, outcome.Summary)
	}
	if marker := h.markerOfRecord("aaaa00b1"); marker["kind"] != "human" || marker["note"] != "" {
		t.Fatalf("marker = %v", marker)
	}
	outcome = h.app.DecideProposal(ProposalDecision{ID: "aaaa00b2", Action: ProposalReject,
		Delegate: &DelegationIntent{Mode: "research"}}, nil)
	if outcome.OK() || outcome.FirstError() != "only an approval can also delegate the task" {
		t.Fatalf("reject with delegate = %q %v", outcome.Status, outcome.Errors)
	}
	h.assertChecks()
}

// Notes on an approval are reject's rationale; an approve-and-delegate must
// refuse them as an ordinary approval does rather than drop them.
func TestApproveAndDelegateRefusesNotes(t *testing.T) {
	h := newHarness(t, harnessOptions{live: fixtureStore +
		`{"type":"task","id":"aaaa00b1","parent":"aaaa0009","state":"PROPOSED","title":"Proposal one"}
`})
	before := h.read()
	outcome := h.app.DecideProposal(ProposalDecision{ID: "aaaa00b1", Action: ProposalApprove,
		Notes: []string{"why"}, Delegate: &DelegationIntent{Mode: "research"}}, nil)
	if outcome.OK() || outcome.FirstError() != "notes are only allowed when rejecting a proposal" {
		t.Fatalf("notes = %q %v", outcome.Status, outcome.Errors)
	}
	if h.read() != before {
		t.Fatal("a refusal wrote")
	}
}

// A history that cannot be read is the store being unavailable, not an agent
// with no history.
func TestAgentModeReportsAnUnreadableStore(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	if err := os.Remove(h.org); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h.org, 0o755); err != nil {
		t.Fatal(err)
	}
	outcome := h.app.DelegateTask(DelegationCommand{
		ID: fixGarden, Kind: "agent", AgentName: "clara", SetAgent: true,
	}, nil)
	if outcome.Status == store.MutationInvalid || strings.Contains(outcome.FirstError(), "a mode is required") {
		t.Fatalf("unreadable store read as no history: %q %v", outcome.Status, outcome.Errors)
	}
}
