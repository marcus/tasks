package store

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// A proposal records who proposed it in the create's own record, in canonical
// key order, and one undo removes the task with it.
func TestCreateProposalWritesWhoProposedIt(t *testing.T) {
	store, _ := writerFixture(t, fixtureStore)
	before := readStore(t, store)
	result := store.CreateTask(CreateCommand{
		Title: "review the PR", State: "PROPOSED", Priority: "B",
		ProposedBy: &record.Proposer{Name: "Wren", Kind: record.ProposerAgent},
	}, "2026-03-14")
	if result.Status != MutationOK {
		t.Fatalf("status = %q, errors = %v", result.Status, result.Errors)
	}
	want := `"state":"PROPOSED","priority":"B","title":"review the PR",` +
		`"proposed_by":{"name":"Wren","kind":"agent"},"body":"Captured [2026-03-14]."`
	if got := readStore(t, store); !strings.Contains(got, want) {
		t.Fatalf("store bytes missing the proposer:\n%s", got)
	}
	if outcome, _ := store.HistoryStep(-1); outcome != HistoryOK {
		t.Fatalf("undo outcome = %v", outcome)
	}
	if got := readStore(t, store); got != before {
		t.Error("one undo should remove the proposal and its proposer")
	}
}

func TestCreateRefusesAProposerOffAProposalOrInvalid(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command CreateCommand
		want    string
	}{
		{"accepted state", CreateCommand{Title: "x", State: "INBOX",
			ProposedBy: &record.Proposer{Name: "Wren"}}, "proposed_by is only for a PROPOSED task"},
		{"default state", CreateCommand{Title: "x",
			ProposedBy: &record.Proposer{Name: "Wren"}}, "proposed_by is only for a PROPOSED task"},
		{"blank name", CreateCommand{Title: "x", State: "PROPOSED",
			ProposedBy: &record.Proposer{Name: ""}}, "proposed_by.name must be a non-empty string"},
		{"bad kind", CreateCommand{Title: "x", State: "PROPOSED",
			ProposedBy: &record.Proposer{Name: "Wren", Kind: "person"}}, "proposed_by.kind must be agent or human"},
	} {
		store, _ := writerFixture(t, fixtureStore)
		before := readStore(t, store)
		result := store.CreateTask(tc.command, "2026-03-14")
		if result.Status != MutationInvalid || result.FirstError() != tc.want {
			t.Errorf("%s: status = %q, errors = %v, want %q", tc.name, result.Status, result.Errors, tc.want)
		}
		if readStore(t, store) != before {
			t.Errorf("%s: a refused create wrote", tc.name)
		}
	}
}

const proposerFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccdd0001","title":"Inbox"}
{"type":"task","id":"ccdd0002","parent":"ccdd0001","state":"PROPOSED","title":"Agent idea","proposed_by":{"name":"Wren","kind":"agent"}}
{"type":"task","id":"ccdd0003","parent":"ccdd0001","state":"PROPOSED","title":"Other idea","proposed_by":{"name":"Pat","kind":"human"}}
`

// Provenance outlives the decision: approve, reject and unreject keep it, and
// the snapshot reads it back typed.
func TestDecisionsKeepTheProposer(t *testing.T) {
	store, _ := writerFixture(t, proposerFixture)
	if result := store.DecideProposal("ccdd0002", ProposalApprove, nil, "", sweepDay); result.Status != MutationOK {
		t.Fatalf("approve = %q %v", result.Status, result.Errors)
	}
	if result := store.DecideProposal("ccdd0003", ProposalReject, []string{"no"}, "", sweepDay); result.Status != MutationOK {
		t.Fatalf("reject = %q %v", result.Status, result.Errors)
	}
	if result := store.UnrejectProposal("ccdd0003", "", sweepDay); result.Status != MutationOK {
		t.Fatalf("unreject = %q %v", result.Status, result.Errors)
	}
	approved, _ := recordFor(t, store.org, "Agent idea")
	if raw, _ := approved.Get(record.ProposedByField); approved.String("state") != "INBOX" || !strings.Contains(string(raw), `"Wren"`) {
		t.Fatalf("approved record lost its proposer: %v", approved)
	}
	restored, _ := recordFor(t, store.org, "Other idea")
	if raw, _ := restored.Get(record.ProposedByField); !strings.Contains(string(raw), `"Pat"`) {
		t.Fatalf("unrejected record lost its proposer: %v", restored)
	}
	if result := check.CheckText([]byte(readStore(t, store))); !result.OK() || len(result.Warnings) != 0 {
		t.Fatalf("check = %+v", result)
	}
}

// A side that spelled the proposer kind-first still equals the canonical,
// name-first bytes a merge or archive writes, so an independent edit is not a
// false conflict (Codex review of td-57e5fe).
func TestComparableFieldsUseTheCanonicalProposerOrder(t *testing.T) {
	kindFirst := record.Parse([]byte(`{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"kind":"agent","name":"Wren"}}` + "\n")).Records[1]
	nameFirst := record.Parse([]byte(`{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0001","state":"PROPOSED","title":"t","proposed_by":{"name":"Wren","kind":"agent"}}` + "\n")).Records[1]
	left, ok := comparableFields(kindFirst)
	right, ok2 := comparableFields(nameFirst)
	if !ok || !ok2 || left[record.ProposedByField] != right[record.ProposedByField] {
		t.Fatalf("kind-first %q != name-first %q", left[record.ProposedByField], right[record.ProposedByField])
	}
}
