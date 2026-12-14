package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The batch fixture: three flat proposals, a proposal tree (a parent with a
// proposed child and an accepted open child), and one task that was never
// proposed.
const proposalBatchFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Book the dentist","body":"Seen in the reminder mail."}
{"type":"task","id":"ccee0004","parent":"ccee0001","state":"PROPOSED","title":"Order printer ink"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0006","parent":"ccee0005","state":"PROPOSED","title":"Pick a venue"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates"}
{"type":"task","id":"ccee0008","parent":"ccee0001","state":"TODO","title":"Accepted work"}
`

func batchItems(ids ...string) []ProposalBatchItem {
	items := make([]ProposalBatchItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, ProposalBatchItem{ID: id})
	}
	return items
}

func stateOf(t *testing.T, store *Store, title string) string {
	t.Helper()
	parsed, found := recordFor(t, store.org, title)
	if !found {
		t.Fatalf("no record titled %q", title)
	}
	return parsed.String("state")
}

func refusedIDs(result MutationResult) []string {
	ids := []string{}
	for _, refusal := range result.Summary.Refusals {
		ids = append(ids, refusal.ID)
	}
	return ids
}

// The acceptance test of the whole feature: N approvals are ONE history entry,
// one undo restores every one of them to PROPOSED, and one redo reapplies.
func TestBatchApproveIsOneJournalEntryAndOneUndo(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	before := readStore(t, store)
	revisionBefore, _ := store.StoreRevision()

	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0003", "ccee0004"),
	}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("batch approve = %q %v", result.Status, result.Errors)
	}
	if got := strings.Join(result.TouchedIDs, ","); got != "ccee0002,ccee0003,ccee0004" {
		t.Errorf("touched = %s", got)
	}
	if result.Summary.Action != ProposalApprove || result.Summary.From != "PROPOSED" || result.Summary.To != "INBOX" {
		t.Errorf("summary = %+v", result.Summary)
	}
	if result.StoreRevision == "" || result.StoreRevision == revisionBefore {
		t.Errorf("store revision = %q, before %q", result.StoreRevision, revisionBefore)
	}
	for _, title := range []string{"Renew the passport", "Book the dentist", "Order printer ink"} {
		if got := stateOf(t, store, title); got != "INBOX" {
			t.Errorf("%s = %s, want INBOX", title, got)
		}
	}
	after := readStore(t, store)

	peek := store.PeekHistory()
	if peek.Undo == nil || *peek.Undo != "approve 3 proposals" {
		t.Fatalf("undo label = %v", peek.Undo)
	}
	if outcome, label := store.HistoryStep(-1); outcome != HistoryOK || label != "approve 3 proposals" {
		t.Fatalf("undo = %q %q", outcome, label)
	}
	if got := readStore(t, store); got != before {
		t.Errorf("one undo did not restore every proposal:\n%s", got)
	}
	// There was exactly one entry: nothing is left to undo.
	if outcome, _ := store.HistoryStep(-1); outcome != HistoryEmpty {
		t.Errorf("a second undo = %q, want empty — the batch must be ONE entry", outcome)
	}
	if outcome, label := store.HistoryStep(1); outcome != HistoryOK || label != "approve 3 proposals" {
		t.Fatalf("redo = %q %q", outcome, label)
	}
	if got := readStore(t, store); got != after {
		t.Error("one redo did not reapply every decision")
	}
}

func TestBatchRejectStampsAndAnnotatesEveryTask(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	result := store.DecideProposals(ProposalBatch{
		Action: ProposalReject, Items: batchItems("ccee0003", "ccee0004"),
		Notes: []string{"Not this quarter.", "Ask again in spring."},
	}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("batch reject = %q %v", result.Status, result.Errors)
	}
	if result.Summary.To != "CANCELLED" {
		t.Errorf("summary = %+v", result.Summary)
	}
	dentist, _ := recordFor(t, store.org, "Book the dentist")
	if dentist.String("state") != "CANCELLED" || dentist.String("closed") != sweepDay ||
		dentist.String("rejected") != sweepDay {
		t.Errorf("dentist = %s closed %q rejected %q", dentist.String("state"),
			dentist.String("closed"), dentist.String("rejected"))
	}
	if dentist.String("body") != "Seen in the reminder mail.\nNot this quarter.\nAsk again in spring." {
		t.Errorf("body = %q", dentist.String("body"))
	}
	ink, _ := recordFor(t, store.org, "Order printer ink")
	if ink.String("body") != "Not this quarter.\nAsk again in spring." || ink.String("rejected") != sweepDay {
		t.Errorf("ink body = %q rejected %q", ink.String("body"), ink.String("rejected"))
	}
	if _, label := store.HistoryStep(-1); label != "reject 2 proposals" {
		t.Errorf("history label = %q", label)
	}
}

func TestBatchApproveAndCompleteClosesEveryTaskAndReportsTheCascade(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	before := readStore(t, store)
	// The tree is listed parent first on purpose: the store decides it leaves
	// first whatever order the caller used.
	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Complete: true,
		Items: batchItems("ccee0005", "ccee0006", "ccee0002"),
	}, sweepDay)
	if result.Status != MutationOK {
		t.Fatalf("batch approve+complete = %q %v", result.Status, result.Errors)
	}
	if result.Summary.Action != ProposalApproveComplete || result.Summary.To != "DONE" {
		t.Errorf("summary = %+v", result.Summary)
	}
	// The decided proposals in request order, then the accepted child the
	// parent's completion cascaded over.
	if got := strings.Join(result.TouchedIDs, ","); got != "ccee0005,ccee0006,ccee0002,ccee0007" {
		t.Errorf("touched = %s", got)
	}
	for _, title := range []string{"Plan the offsite", "Pick a venue", "Ask about dates", "Renew the passport"} {
		parsed, _ := recordFor(t, store.org, title)
		if parsed.String("state") != "DONE" || parsed.String("closed") != sweepDay {
			t.Errorf("%s = %s closed %q", title, parsed.String("state"), parsed.String("closed"))
		}
	}
	if outcome, label := store.HistoryStep(-1); outcome != HistoryOK || label != "approve + complete 3 proposals" {
		t.Fatalf("undo = %q %q", outcome, label)
	}
	if got := readStore(t, store); got != before {
		t.Error("one undo did not restore the tree")
	}
}

// A proposal tree selected whole is decided in one write, leaves first,
// whichever way round the caller listed it.
func TestBatchDecidesAWholeTreeInAnyListedOrder(t *testing.T) {
	for _, action := range []string{ProposalApprove, ProposalReject} {
		for _, ids := range [][]string{{"ccee0005", "ccee0006"}, {"ccee0006", "ccee0005"}} {
			store, _ := writerFixture(t, proposalBatchFixture)
			result := store.DecideProposals(ProposalBatch{Action: action, Items: batchItems(ids...)}, sweepDay)
			if result.Status != MutationOK {
				t.Fatalf("%s %v = %q %v", action, ids, result.Status, result.Errors)
			}
			if got := strings.Join(result.TouchedIDs, ","); got != strings.Join(ids, ",") {
				t.Errorf("%s %v touched %s — the caller's order is the answer's order", action, ids, got)
			}
			want := "INBOX"
			if action == ProposalReject {
				want = "CANCELLED"
			}
			for _, title := range []string{"Plan the offsite", "Pick a venue"} {
				if got := stateOf(t, store, title); got != want {
					t.Errorf("%s %v: %s = %s, want %s", action, ids, title, got, want)
				}
			}
		}
	}
}

// Leaves first still holds for what the batch leaves OUT: a parent whose
// proposed child is not in the batch refuses the whole batch.
func TestBatchRefusesAParentWhoseProposedChildIsLeftOut(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	before := readStore(t, store)

	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0005"),
	}, sweepDay)
	if result.Status != MutationConflict {
		t.Fatalf("batch = %q %v, want conflict", result.Status, result.Errors)
	}
	refusals := result.Summary.Refusals
	if len(refusals) != 1 || refusals[0].ID != "ccee0005" || refusals[0].Status != MutationConflict ||
		refusals[0].Message != "decide proposed descendants first" {
		t.Fatalf("refusals = %+v", refusals)
	}
	if got := refusals[0].ProposedDescendantIDs; len(got) != 1 || got[0] != "ccee0006" {
		t.Errorf("proposed descendants = %v", got)
	}
	if got := readStore(t, store); got != before {
		t.Error("a refused batch writes nothing, the decidable items included")
	}
	if peek := store.PeekHistory(); peek.Undo != nil {
		t.Errorf("a refused batch left a history entry: %q", *peek.Undo)
	}
}

// One stale revision refuses the batch and changes nothing.
func TestBatchRefusesEverythingWhenOneRevisionIsStale(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	passport, _ := store.TaskRevision("ccee0002")
	dentist, _ := store.TaskRevision("ccee0003")
	ink, _ := store.TaskRevision("ccee0004")

	// Another writer retitles one of them after the caller read it.
	expected, _ := store.ExpectedFor("ccee0003", FieldTitle)
	if edit := store.PatchTask("ccee0003", FieldTitle, "Book the hygienist", expected, "", sweepDay); edit.Status != MutationOK {
		t.Fatalf("concurrent edit = %q %v", edit.Status, edit.Errors)
	}
	before := readStore(t, store)
	historyBefore := store.PeekHistory()

	result := store.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: []ProposalBatchItem{
		{ID: "ccee0002", ExpectedRevision: passport},
		{ID: "ccee0003", ExpectedRevision: dentist},
		{ID: "ccee0004", ExpectedRevision: ink},
	}}, sweepDay)
	if result.Status != MutationStale {
		t.Fatalf("batch = %q %v, want stale", result.Status, result.Errors)
	}
	if got := strings.Join(refusedIDs(result), ","); got != "ccee0003" {
		t.Errorf("refused ids = %s, want only the stale one", got)
	}
	if got := readStore(t, store); got != before {
		t.Error("a stale batch writes nothing")
	}
	if after := store.PeekHistory(); *after.Undo != *historyBefore.Undo || after.StoreRevision != historyBefore.StoreRevision {
		t.Errorf("history moved: %q at %s", *after.Undo, after.StoreRevision)
	}

	// With the fresh revision the same batch lands.
	fresh, _ := store.TaskRevision("ccee0003")
	retry := store.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: []ProposalBatchItem{
		{ID: "ccee0002", ExpectedRevision: passport},
		{ID: "ccee0003", ExpectedRevision: fresh},
		{ID: "ccee0004", ExpectedRevision: ink},
	}}, sweepDay)
	if retry.Status != MutationOK {
		t.Fatalf("retry = %q %v", retry.Status, retry.Errors)
	}
}

// Every refused item is named, in the caller's order, and the batch answers
// with the most fundamental status among them.
func TestBatchNamesEveryRefusedItemAndRanksTheStatus(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	stale, _ := store.TaskRevision("ccee0004")
	expected, _ := store.ExpectedFor("ccee0004", FieldTitle)
	if edit := store.PatchTask("ccee0004", FieldTitle, "Order toner", expected, "", sweepDay); edit.Status != MutationOK {
		t.Fatalf("concurrent edit = %q", edit.Status)
	}
	before := readStore(t, store)

	result := store.DecideProposals(ProposalBatch{Action: ProposalReject, Items: []ProposalBatchItem{
		{ID: "ccee0008"}, // never proposed
		{ID: "ccee0002"}, // fine
		{ID: "ccee0004", ExpectedRevision: stale}, // stale
		{ID: "ffff0000"}, // missing
		{ID: "ccee0003", ExpectedRevision: "v1.x"}, // not a revision this store produced
	}}, sweepDay)
	if result.Status != MutationNotFound {
		t.Fatalf("batch = %q, want not_found to outrank stale and invalid", result.Status)
	}
	want := []ProposalRefusal{
		{ID: "ccee0008", Status: MutationInvalid, Message: "task is TODO, not PROPOSED"},
		{ID: "ccee0004", Status: MutationStale, Message: "task changed after it was loaded"},
		{ID: "ffff0000", Status: MutationNotFound, Message: "no live task with that id"},
		{ID: "ccee0003", Status: MutationInvalid, Message: "malformed expected_revision"},
	}
	got := result.Summary.Refusals
	if len(got) != len(want) {
		t.Fatalf("refusals = %+v", got)
	}
	for index := range want {
		if got[index].ID != want[index].ID || got[index].Status != want[index].Status ||
			got[index].Message != want[index].Message {
			t.Errorf("refusal %d = %+v, want %+v", index, got[index], want[index])
		}
	}
	if result.Errors[0] != "ccee0008: task is TODO, not PROPOSED" {
		t.Errorf("errors = %v", result.Errors)
	}
	if after := readStore(t, store); after != before {
		t.Error("a refused batch writes nothing")
	}

	// Without the missing id the stale one decides the status; without that,
	// the invalid ones do.
	ranked := store.DecideProposals(ProposalBatch{Action: ProposalReject, Items: []ProposalBatchItem{
		{ID: "ccee0008"}, {ID: "ccee0004", ExpectedRevision: stale},
	}}, sweepDay)
	if ranked.Status != MutationStale {
		t.Errorf("batch = %q, want stale to outrank invalid", ranked.Status)
	}
	if invalid := store.DecideProposals(ProposalBatch{
		Action: ProposalReject, Items: batchItems("ccee0008", "ccee0002"),
	}, sweepDay); invalid.Status != MutationInvalid {
		t.Errorf("batch = %q, want invalid", invalid.Status)
	}

	// The leaves-first refusal is named in the same answer as the others, so a
	// caller never fixes one kind of failure only to be told about the next.
	mixed := store.DecideProposals(ProposalBatch{Action: ProposalReject, Items: []ProposalBatchItem{
		{ID: "ccee0005"}, // its proposed child is left out
		{ID: "ccee0008"}, // never proposed
		{ID: "ccee0004", ExpectedRevision: stale},
	}}, sweepDay)
	if mixed.Status != MutationStale {
		t.Errorf("batch = %q, want stale to outrank invalid and conflict", mixed.Status)
	}
	if got := strings.Join(refusedIDs(mixed), ","); got != "ccee0005,ccee0008,ccee0004" {
		t.Errorf("refused ids = %s, want every item at fault in the caller's order", got)
	}
	if first := mixed.Summary.Refusals[0]; first.Status != MutationConflict ||
		strings.Join(first.ProposedDescendantIDs, ",") != "ccee0006" {
		t.Errorf("leaves-first refusal = %+v", first)
	}
	// Invalid outranks conflict when those are the only two.
	if lower := store.DecideProposals(ProposalBatch{
		Action: ProposalReject, Items: batchItems("ccee0005", "ccee0008"),
	}, sweepDay); lower.Status != MutationInvalid || len(lower.Summary.Refusals) != 2 {
		t.Errorf("batch = %q %+v, want invalid naming both", lower.Status, lower.Summary.Refusals)
	}
	if after := readStore(t, store); after != before {
		t.Error("a refused batch writes nothing")
	}
}

// A listed child that is itself refused is the item at fault. Its parent, which
// lists it, is not named for a proposal the batch did not leave out.
func TestBatchDoesNotBlameAParentForAListedChildThatIsStale(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	stale, _ := store.TaskRevision("ccee0006")
	expected, _ := store.ExpectedFor("ccee0006", FieldTitle)
	if edit := store.PatchTask("ccee0006", FieldTitle, "Pick two venues", expected, "", sweepDay); edit.Status != MutationOK {
		t.Fatalf("concurrent edit = %q", edit.Status)
	}
	before := readStore(t, store)

	result := store.DecideProposals(ProposalBatch{Action: ProposalApprove, Items: []ProposalBatchItem{
		{ID: "ccee0005"}, {ID: "ccee0006", ExpectedRevision: stale},
	}}, sweepDay)
	if result.Status != MutationStale {
		t.Fatalf("batch = %q %v, want stale", result.Status, result.Errors)
	}
	if got := strings.Join(refusedIDs(result), ","); got != "ccee0006" {
		t.Errorf("refused ids = %s, want only the stale child", got)
	}
	if after := readStore(t, store); after != before {
		t.Error("a refused batch writes nothing")
	}
}

// The request-shape refusals: nothing here depends on the file, and none of
// them writes.
func TestBatchRefusesAMalformedRequestWithoutWriting(t *testing.T) {
	tooMany := make([]ProposalBatchItem, 0, MaxProposalBatch+1)
	for index := 0; index <= MaxProposalBatch; index++ {
		tooMany = append(tooMany, ProposalBatchItem{ID: fmt.Sprintf("%08x", index)})
	}
	cases := []struct {
		name  string
		batch ProposalBatch
		want  string
	}{
		{"an unknown action", ProposalBatch{Action: "maybe", Items: batchItems("ccee0002")},
			"proposal action must be approve or reject"},
		{"the restore verb", ProposalBatch{Action: ProposalUnreject, Items: batchItems("ccee0002")},
			"proposal action must be approve or reject"},
		{"complete on a reject", ProposalBatch{Action: ProposalReject, Complete: true, Items: batchItems("ccee0002")},
			"only an approval can also complete the task"},
		{"no items", ProposalBatch{Action: ProposalApprove}, "a batch needs at least one proposal"},
		{"too many items", ProposalBatch{Action: ProposalApprove, Items: tooMany},
			"a batch decides at most 200 proposals"},
		{"a blank id", ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0002", "")},
			"task id is required"},
		{"notes on an approval", ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0002"), Notes: []string{"why"}},
			"notes are only allowed when rejecting a proposal"},
		{"notes that are not text", ProposalBatch{Action: ProposalReject, Items: batchItems("ccee0002"), Notes: []string{"\xff"}},
			"reject notes must be valid UTF-8 text"},
	}
	for _, test := range cases {
		store, _ := writerFixture(t, proposalBatchFixture)
		before := readStore(t, store)
		result := store.DecideProposals(test.batch, sweepDay)
		if result.Status != MutationInvalid || result.FirstError() != test.want {
			t.Errorf("%s = %q %v, want invalid %q", test.name, result.Status, result.Errors, test.want)
		}
		if got := readStore(t, store); got != before {
			t.Errorf("%s wrote to the store", test.name)
		}
	}
}

// An id listed more than once is refused rather than collapsed, and named
// once however many times it appears. It does not hide the other items at
// fault: they are named in the same answer and rank as they always do.
func TestBatchRefusesARepeatedID(t *testing.T) {
	store, _ := writerFixture(t, proposalBatchFixture)
	before := readStore(t, store)
	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0003", "ccee0002", "ccee0002"),
	}, sweepDay)
	if result.Status != MutationInvalid {
		t.Fatalf("batch = %q %v", result.Status, result.Errors)
	}
	refusals := result.Summary.Refusals
	if len(refusals) != 1 || refusals[0].ID != "ccee0002" || refusals[0].Message != "task is listed more than once" {
		t.Errorf("refusals = %+v, want the repeated id named once", refusals)
	}
	if len(result.Errors) != 1 {
		t.Errorf("errors = %v, want one line for the repeated id", result.Errors)
	}

	mixed := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0008", "ccee0002", "ccee0002", "ffff0000"),
	}, sweepDay)
	if mixed.Status != MutationNotFound {
		t.Errorf("batch = %q, want the missing id to outrank the repeated one", mixed.Status)
	}
	if got := strings.Join(refusedIDs(mixed), ","); got != "ccee0008,ccee0002,ffff0000" {
		t.Errorf("refused ids = %s, want every item at fault once, in the caller's order", got)
	}
	if got := readStore(t, store); got != before {
		t.Error("a refused batch writes nothing")
	}
}

// A batch of one is the single decision: the same bytes and the same label, so
// a client that always sends a batch costs its user nothing in the history.
func TestBatchOfOneWritesWhatTheSingleDecisionWrites(t *testing.T) {
	cases := []struct {
		name   string
		single func(*Store) MutationResult
		batch  ProposalBatch
		label  string
	}{
		{"approve",
			func(s *Store) MutationResult { return s.DecideProposal("ccee0003", ProposalApprove, nil, "", sweepDay) },
			ProposalBatch{Action: ProposalApprove, Items: batchItems("ccee0003")},
			"approve proposal: Book the dentist"},
		{"reject",
			func(s *Store) MutationResult {
				return s.DecideProposal("ccee0003", ProposalReject, []string{"no"}, "", sweepDay)
			},
			ProposalBatch{Action: ProposalReject, Items: batchItems("ccee0003"), Notes: []string{"no"}},
			"reject proposal: Book the dentist"},
		{"approve + complete",
			func(s *Store) MutationResult { return s.ApproveAndCompleteProposal("ccee0003", "", sweepDay) },
			ProposalBatch{Action: ProposalApprove, Complete: true, Items: batchItems("ccee0003")},
			"approve + complete proposal: Book the dentist"},
	}
	for _, test := range cases {
		single, _ := writerFixture(t, proposalBatchFixture)
		batched, _ := writerFixture(t, proposalBatchFixture)
		one := test.single(single)
		many := batched.DecideProposals(test.batch, sweepDay)
		if one.Status != MutationOK || many.Status != MutationOK {
			t.Fatalf("%s: single %q, batch %q %v", test.name, one.Status, many.Status, many.Errors)
		}
		if readStore(t, single) != readStore(t, batched) {
			t.Errorf("%s: the batch of one wrote different bytes:\n%s", test.name, readStore(t, batched))
		}
		if one.Summary.Action != many.Summary.Action || one.Summary.To != many.Summary.To ||
			strings.Join(one.TouchedIDs, ",") != strings.Join(many.TouchedIDs, ",") {
			t.Errorf("%s: single %+v %v, batch %+v %v", test.name,
				one.Summary, one.TouchedIDs, many.Summary, many.TouchedIDs)
		}
		if _, label := batched.HistoryStep(-1); label != test.label {
			t.Errorf("%s: history label = %q, want %q", test.name, label, test.label)
		}
	}
}

// The batch runs behind the same preflight every decision does: a file that
// does not validate is refused before any item is looked at.
func TestBatchRefusesAnInvalidStore(t *testing.T) {
	invalid := proposalBatchFixture + `{"type":"task","parent":"ccee0001","state":"TODO","title":"No id"}` + "\n"
	store, _ := writerFixture(t, invalid)
	before := readStore(t, store)
	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002"),
	}, sweepDay)
	if result.Status != MutationStoreInvalid {
		t.Fatalf("batch = %q %v, want store_invalid", result.Status, result.Errors)
	}
	if got := readStore(t, store); got != before {
		t.Error("nothing was written")
	}
}

// The cascade fixture: proposals whose completion would close a task that may
// not be closed that way. "Plan the offsite" and "Book a room" each hold an
// accepted task with follow-ups, and "Tidy the shed" holds a chain step.
const proposalCascadeFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Plan the offsite"}
{"type":"task","id":"ccee0007","parent":"ccee0005","state":"INBOX","title":"Ask about dates","flow":{"current_id":"ask","steps":[{"id":"ask","title":"Ask about dates","next":[{"id":"confirm","delay_days":2}],"max_open":0,"checklist":[]},{"id":"confirm","title":"Confirm the dates","next":[],"max_open":0,"checklist":[]}]},"flow_origin":{"flow_id":"ccee0007","step_id":"ask"}}
{"type":"task","id":"ccee0009","parent":"ccee0001","state":"PROPOSED","title":"Tidy the shed"}
{"type":"task","id":"ccee000a","parent":"ccee0009","state":"TODO","title":"Sort the tools","chain":{"next_id":"ccee000b","delay_days":2,"active":true,"repeating":true}}
{"type":"task","id":"ccee000b","parent":"ccee0001","state":"TODO","title":"Oil the hinges","tags":["defer"],"chain":{"next_id":"ccee000a","delay_days":0,"active":false,"repeating":true}}
{"type":"task","id":"ccee000c","parent":"ccee0001","state":"PROPOSED","title":"Host the review"}
{"type":"task","id":"ccee000d","parent":"ccee000c","state":"PROPOSED","title":"Book a room"}
{"type":"task","id":"ccee000e","parent":"ccee000d","state":"INBOX","title":"Check the projector","flow":{"current_id":"check","steps":[{"id":"check","title":"Check the projector","next":[{"id":"report","delay_days":1}],"max_open":0,"checklist":[]},{"id":"report","title":"Report a fault","next":[],"max_open":0,"checklist":[]}]},"flow_origin":{"flow_id":"ccee000e","step_id":"check"}}
`

const (
	followUpRefusal = "resolve follow-ups or weather holds before closing this task"
	chainRefusal    = "chain steps must be open tasks. Remove the chain before closing a step."
)

// Every item can pass its own checks and the batch still be refused when it is
// committed: completing a proposal cascades DONE over the accepted tasks under
// it, and one with follow-ups or a place in a chain may not be closed that way.
// The commit judges the whole file, so the batch works out whose decision it
// was and names it like any other refusal.
func TestBatchNamesTheItemACommitTimeRefusalBelongsTo(t *testing.T) {
	store, _ := writerFixture(t, proposalCascadeFixture)
	before := readStore(t, store)
	decide := func(complete bool, ids ...string) MutationResult {
		return store.DecideProposals(ProposalBatch{
			Action: ProposalApprove, Complete: complete, Items: batchItems(ids...),
		}, sweepDay)
	}
	named := func(result MutationResult) string {
		parts := []string{}
		for _, refusal := range result.Summary.Refusals {
			parts = append(parts, fmt.Sprintf("%s %s: %s", refusal.ID, refusal.Status, refusal.Message))
		}
		return strings.Join(parts, " | ")
	}

	// The single decision is the reference: it refuses with this sentence.
	if single := store.ApproveAndCompleteProposal("ccee0005", "", sweepDay); single.Status != MutationInvalid ||
		single.FirstError() != followUpRefusal {
		t.Fatalf("single decision = %q %v", single.Status, single.Errors)
	}

	followUps := decide(true, "ccee0002", "ccee0005")
	if followUps.Status != MutationInvalid {
		t.Fatalf("batch = %q %v, want invalid", followUps.Status, followUps.Errors)
	}
	if got := named(followUps); got != "ccee0005 invalid: "+followUpRefusal {
		t.Errorf("refusals = %s, want the proposal whose completion closes the task with follow-ups", got)
	}
	if got := followUps.Errors; len(got) != 1 || got[0] != "ccee0005: "+followUpRefusal {
		t.Errorf("errors = %v", got)
	}

	chain := decide(true, "ccee0009", "ccee0002")
	if got := named(chain); got != "ccee0009 invalid: "+chainRefusal {
		t.Errorf("refusals = %s, want the proposal whose completion closes the chain step", got)
	}

	// Both at fault are named in one answer, in the caller's order, and the
	// one that is fine is not.
	both := decide(true, "ccee0009", "ccee0002", "ccee0005")
	if got := named(both); got != "ccee0009 invalid: "+chainRefusal+" | ccee0005 invalid: "+followUpRefusal {
		t.Errorf("refusals = %s", got)
	}

	// A parent is not blamed for the refusal of a proposal listed beneath it.
	tree := decide(true, "ccee000c", "ccee000d", "ccee0002")
	if got := named(tree); got != "ccee000d invalid: "+followUpRefusal {
		t.Errorf("refusals = %s, want only the child whose own completion is refused", got)
	}

	if got := readStore(t, store); got != before {
		t.Fatal("a batch refused at commit wrote to the store")
	}
	if peek := store.PeekHistory(); peek.Undo != nil {
		t.Errorf("a batch refused at commit left a history entry: %q", *peek.Undo)
	}

	// Without the completion nothing cascades, and the same batch lands.
	if plain := decide(false, "ccee0009", "ccee0002", "ccee0005"); plain.Status != MutationOK {
		t.Fatalf("plain approval = %q %v", plain.Status, plain.Errors)
	}
}

// A three-level proposal tree. Leaving the middle out refuses the top, which
// names only the proposal the batch left out; the listed leaf does not count
// against it. Leaving the leaf out refuses both proposals above it.
func TestBatchHoldsAThreeLevelTreeToLeavesFirst(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0010","parent":"ccee0001","state":"PROPOSED","title":"Plan the launch"}
{"type":"task","id":"ccee0011","parent":"ccee0010","state":"PROPOSED","title":"Draft the notes"}
{"type":"task","id":"ccee0012","parent":"ccee0011","state":"PROPOSED","title":"Collect screenshots"}
`
	store, _ := writerFixture(t, tree)
	before := readStore(t, store)
	descendants := func(refusal ProposalRefusal) string {
		return strings.Join(refusal.ProposedDescendantIDs, ",")
	}

	middleOut := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0012", "ccee0010"),
	}, sweepDay)
	if middleOut.Status != MutationConflict {
		t.Fatalf("batch = %q %v, want conflict", middleOut.Status, middleOut.Errors)
	}
	refusals := middleOut.Summary.Refusals
	if len(refusals) != 1 || refusals[0].ID != "ccee0010" || descendants(refusals[0]) != "ccee0011" {
		t.Errorf("refusals = %+v, want the top naming only the middle", refusals)
	}

	leafOut := store.DecideProposals(ProposalBatch{
		Action: ProposalReject, Items: batchItems("ccee0010", "ccee0011"),
	}, sweepDay)
	refusals = leafOut.Summary.Refusals
	if leafOut.Status != MutationConflict || len(refusals) != 2 ||
		refusals[0].ID != "ccee0010" || descendants(refusals[0]) != "ccee0012" ||
		refusals[1].ID != "ccee0011" || descendants(refusals[1]) != "ccee0012" {
		t.Errorf("batch = %q %+v, want both naming the leaf", leafOut.Status, refusals)
	}
	if got := readStore(t, store); got != before {
		t.Fatal("a refused batch wrote to the store")
	}

	// The whole tree, listed middle first, is one write.
	whole := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0011", "ccee0010", "ccee0012"),
	}, sweepDay)
	if whole.Status != MutationOK {
		t.Fatalf("whole tree = %q %v", whole.Status, whole.Errors)
	}
	for _, title := range []string{"Plan the launch", "Draft the notes", "Collect screenshots"} {
		if got := stateOf(t, store, title); got != "INBOX" {
			t.Errorf("%s = %s", title, got)
		}
	}
	if peek := store.PeekHistory(); peek.Undo == nil || *peek.Undo != "approve 3 proposals" {
		t.Errorf("history = %v", peek.Undo)
	}
}

// A task that lives only in the archive is not a live proposal: its id is
// missing as far as a decision is concerned, and the batch is refused.
func TestBatchRefusesAnArchivedID(t *testing.T) {
	store, root := writerFixture(t, proposalBatchFixture)
	archive := `{"type":"meta","version":2}
{"type":"task","id":"ccee00a1","state":"CANCELLED","title":"Rent a projector","closed":"2026-05-02","rejected":"2026-05-02","archived":"2026-05-31"}
`
	if err := os.WriteFile(filepath.Join(root, "archive.jsonl"), []byte(archive), 0o644); err != nil {
		t.Fatal(err)
	}
	before := readStore(t, store)

	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Items: batchItems("ccee0002", "ccee00a1"),
	}, sweepDay)
	if result.Status != MutationNotFound {
		t.Fatalf("batch = %q %v, want not_found", result.Status, result.Errors)
	}
	refusals := result.Summary.Refusals
	if len(refusals) != 1 || refusals[0].ID != "ccee00a1" || refusals[0].Message != "no live task with that id" {
		t.Errorf("refusals = %+v", refusals)
	}
	if got := readStore(t, store); got != before {
		t.Error("a refused batch writes nothing")
	}
}

// A proposal whose accepted subtask repeats by a cookie a newer Tasks wrote
// (ADR 0020), beside one that is fine, and a proposal tree whose leaf carries
// the same kind of subtask. Approving is fine; approving as done would close
// the repeating subtask, which this engine may not do.
const proposalNewerFixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Plan the holidays"}
{"type":"task","id":"ccee0004","parent":"ccee0003","state":"INBOX","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Host the review"}
{"type":"task","id":"ccee0006","parent":"ccee0005","state":"PROPOSED","title":"Book a room"}
{"type":"task","id":"ccee0007","parent":"ccee0006","state":"INBOX","title":"Water the plants","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`

// The batch commits through the same newer-value guard as a single decision,
// and names the item whose completion the guard refused, like any other
// commit-time refusal. Nothing is written and no history step is left.
func TestBatchNamesTheItemTheNewerValueGuardRefuses(t *testing.T) {
	store, _ := writerFixture(t, proposalNewerFixture)
	before := readStore(t, store)
	decide := func(complete bool, ids ...string) MutationResult {
		return store.DecideProposals(ProposalBatch{
			Action: ProposalApprove, Complete: complete, Items: batchItems(ids...),
		}, sweepDay)
	}

	// The single decision is the reference sentence.
	single := store.ApproveAndCompleteProposal("ccee0003", "", sweepDay)
	if single.Status != MutationInvalid || !strings.Contains(single.FirstError(), "was written by a newer Tasks") ||
		!strings.Contains(single.FirstError(), `"Send the cards"`) ||
		!strings.Contains(single.FirstError(), "upgrade Tasks to complete it") {
		t.Fatalf("single decision = %q %v, want the newer-Tasks refusal", single.Status, single.Errors)
	}
	refusal := single.FirstError()

	batch := decide(true, "ccee0002", "ccee0003")
	if batch.Status != MutationInvalid {
		t.Fatalf("batch = %q %v, want invalid", batch.Status, batch.Errors)
	}
	if got := refusedIDs(batch); strings.Join(got, ",") != "ccee0003" {
		t.Fatalf("refused = %v, want only the proposal whose completion reaches the newer repeat", got)
	}
	if got := batch.Summary.Refusals[0]; got.Status != MutationInvalid || got.Message != refusal {
		t.Errorf("refusal = %+v, want the single decision's sentence %q", got, refusal)
	}
	if got := batch.Errors; len(got) != 1 || got[0] != "ccee0003: "+refusal {
		t.Errorf("errors = %v", got)
	}

	// A parent is not blamed for the listed child whose completion is refused.
	tree := decide(true, "ccee0005", "ccee0006")
	if got := refusedIDs(tree); strings.Join(got, ",") != "ccee0006" {
		t.Errorf("refused = %v, want only the child", got)
	}

	if got := readStore(t, store); got != before {
		t.Fatal("a batch refused by the newer-value guard wrote to the store")
	}
	if peek := store.PeekHistory(); peek.Undo != nil {
		t.Errorf("a refused batch left a history entry: %q", *peek.Undo)
	}

	// Without the completion nothing closes the repeating subtasks: the batch
	// lands and they keep the newer value as written.
	if plain := decide(false, "ccee0002", "ccee0003", "ccee0005", "ccee0006"); plain.Status != MutationOK {
		t.Fatalf("plain approval = %q %v", plain.Status, plain.Errors)
	}
	for _, id := range []string{"ccee0004", "ccee0007"} {
		if got := line(t, store, id); !strings.Contains(got, `"state":"INBOX"`) || !strings.Contains(got, newerRecurLine) {
			t.Errorf("%s after a plain approval: %s", id, got)
		}
	}
}

// Two listed proposals whose completions each reach a different task that
// repeats by a newer cookie: the batch names both, in the order listed, each
// with the sentence its own single decision gives, and writes nothing.
func TestBatchNamesEveryItemTheNewerValueGuardRefuses(t *testing.T) {
	store, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport"}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Plan the holidays"}
{"type":"task","id":"ccee0004","parent":"ccee0003","state":"INBOX","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"ccee0008","parent":"ccee0001","state":"PROPOSED","title":"Look after the garden"}
{"type":"task","id":"ccee0009","parent":"ccee0008","state":"INBOX","title":"Water the plants","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`)
	before := readStore(t, store)
	sentences := map[string]string{}
	for _, id := range []string{"ccee0008", "ccee0003"} {
		single := store.ApproveAndCompleteProposal(id, "", sweepDay)
		if single.Status != MutationInvalid || !strings.Contains(single.FirstError(), "was written by a newer Tasks") {
			t.Fatalf("single %s = %q %v, want the newer-Tasks refusal", id, single.Status, single.Errors)
		}
		sentences[id] = single.FirstError()
	}
	if sentences["ccee0008"] == sentences["ccee0003"] {
		t.Fatalf("both sentences are %q; the fixture should give each its own", sentences["ccee0008"])
	}

	result := store.DecideProposals(ProposalBatch{
		Action: ProposalApprove, Complete: true, Items: batchItems("ccee0008", "ccee0002", "ccee0003"),
	}, sweepDay)
	if result.Status != MutationInvalid {
		t.Fatalf("batch = %q %v, want invalid", result.Status, result.Errors)
	}
	if got := refusedIDs(result); strings.Join(got, ",") != "ccee0008,ccee0003" {
		t.Fatalf("refused = %v, want both proposals in the order listed", got)
	}
	for position, id := range []string{"ccee0008", "ccee0003"} {
		if got := result.Summary.Refusals[position]; got.Status != MutationInvalid || got.Message != sentences[id] {
			t.Errorf("refusal %d = %+v, want %q", position, got, sentences[id])
		}
	}
	if got := result.Errors; len(got) != 2 || got[0] != "ccee0008: "+sentences["ccee0008"] ||
		got[1] != "ccee0003: "+sentences["ccee0003"] {
		t.Errorf("errors = %v", got)
	}
	if got := readStore(t, store); got != before {
		t.Fatal("a refused batch wrote to the store")
	}
	if peek := store.PeekHistory(); peek.Undo != nil {
		t.Errorf("a refused batch left a history entry: %q", *peek.Undo)
	}
}

// A listed parent and its listed child, each over its own task that repeats by
// a newer cookie: the parent's completion would trip the guard too, but a
// parent is not blamed for a listed child, so only the child is named.
func TestBatchBlamesOnlyTheChildWhenParentAndChildTripTheNewerValueGuard(t *testing.T) {
	store, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0005","parent":"ccee0001","state":"PROPOSED","title":"Host the review"}
{"type":"task","id":"ccee0006","parent":"ccee0005","state":"PROPOSED","title":"Book a room"}
{"type":"task","id":"ccee0007","parent":"ccee0006","state":"INBOX","title":"Water the plants","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
{"type":"task","id":"ccee000a","parent":"ccee0005","state":"INBOX","title":"Send the cards","scheduled":"2026-07-04","recur":"y:07-04@09:00"}
`)
	before := readStore(t, store)
	for _, ids := range [][]string{{"ccee0005", "ccee0006"}, {"ccee0006", "ccee0005"}} {
		result := store.DecideProposals(ProposalBatch{
			Action: ProposalApprove, Complete: true, Items: batchItems(ids...),
		}, sweepDay)
		if result.Status != MutationInvalid {
			t.Fatalf("%v: batch = %q %v, want invalid", ids, result.Status, result.Errors)
		}
		if got := refusedIDs(result); strings.Join(got, ",") != "ccee0006" {
			t.Errorf("%v: refused = %v, want only the child", ids, got)
		}
		if got := result.Summary.Refusals; len(got) == 1 && !strings.Contains(got[0].Message, `on "Water the plants"`) {
			t.Errorf("%v: refusal = %q, want the child's own sentence", ids, got[0].Message)
		}
	}
	if got := readStore(t, store); got != before {
		t.Fatal("a refused batch wrote to the store")
	}
	if peek := store.PeekHistory(); peek.Undo != nil {
		t.Errorf("a refused batch left a history entry: %q", *peek.Undo)
	}
}

// A batch changes state, the decline marker and notes, and nothing else: per-view
// ranks (ADR 0019) on a decided proposal and a start-date repeat anchor on a task
// it doesn't decide are carried through byte for byte, as a single decision
// carries them.
func TestBatchCarriesRanksAndRecurAnchorUntouched(t *testing.T) {
	const fixture = `{"type":"meta","version":2}
{"type":"section","id":"ccee0001","title":"Inbox"}
{"type":"task","id":"ccee0002","parent":"ccee0001","state":"PROPOSED","title":"Renew the passport","ranks":{"anytime":"F","today":"k"}}
{"type":"task","id":"ccee0003","parent":"ccee0001","state":"PROPOSED","title":"Book the dentist","ranks":{"today":"3"}}
{"type":"task","id":"ccee0004","parent":"ccee0001","state":"TODO","title":"Water the plants","scheduled":"2026-07-04","deadline":"2026-07-06","recur":".+1w","recur_anchor":"scheduled","ranks":{"anytime":"V"}}
`
	keeps := map[string][]string{
		"ccee0002": {`"ranks":{"anytime":"F","today":"k"}`},
		"ccee0003": {`"ranks":{"today":"3"}`},
		"ccee0004": {`"recur":".+1w","recur_anchor":"scheduled","ranks":{"anytime":"V"}`},
	}
	for _, batch := range []ProposalBatch{
		{Action: ProposalApprove, Items: batchItems("ccee0002", "ccee0003")},
		{Action: ProposalReject, Items: batchItems("ccee0002", "ccee0003"), Notes: []string{"not now"}},
		{Action: ProposalApprove, Complete: true, Items: batchItems("ccee0002", "ccee0003")},
	} {
		store, _ := writerFixture(t, fixture)
		if result := store.DecideProposals(batch, sweepDay); result.Status != MutationOK {
			t.Fatalf("%s complete=%v: %q %v", batch.Action, batch.Complete, result.Status, result.Errors)
		}
		for id, wants := range keeps {
			got := line(t, store, id)
			for _, want := range wants {
				if !strings.Contains(got, want) {
					t.Errorf("%s complete=%v: %s lost %s: %s", batch.Action, batch.Complete, id, want, got)
				}
			}
		}
	}
}
