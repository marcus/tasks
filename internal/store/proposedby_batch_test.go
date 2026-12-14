package store

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/record"
)

// A batch decision keeps provenance exactly as a single one does: every
// approved, completed or rejected proposal still says who proposed it.
func TestBatchDecisionsKeepTheProposer(t *testing.T) {
	const fixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"First idea","proposed_by":{"name":"Wren","kind":"agent"}}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Second idea","proposed_by":{"name":"Pat","kind":"human"}}
{"type":"task","id":"ccee0004","parent":"ccee0001","state":"PROPOSED","title":"Third idea","proposed_by":{"name":"Wren"}}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Fourth idea","proposed_by":{"name":"Wren","kind":"agent"}}
`
	for _, tc := range []struct {
		name  string
		batch ProposalBatch
		state string
	}{
		{"approve", ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0003")}, "INBOX"},
		{"approve and complete", ProposalBatch{Action: ProposalApprove, Complete: true, Items: batchItems("ccee0002", "ccee0003")}, "DONE"},
		{"reject", ProposalBatch{Action: ProposalReject, Items: batchItems("ccee0002", "ccee0003")}, "CANCELLED"},
	} {
		store, _ := writerFixture(t, fixture)
		if result := store.DecideProposals(tc.batch, sweepDay); result.Status != MutationOK {
			t.Fatalf("%s: status = %q, errors = %v", tc.name, result.Status, result.Errors)
		}
		for title, name := range map[string]string{"First idea": `"Wren"`, "Second idea": `"Pat"`} {
			parsed, _ := recordFor(t, store.org, title)
			raw, _ := parsed.Get(record.ProposedByField)
			if parsed.String("state") != tc.state || !strings.Contains(string(raw), name) {
				t.Fatalf("%s: %s = %s with proposed_by %s", tc.name, title, parsed.String("state"), raw)
			}
		}
	}
}
