package store

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

const handoverID = "1a2b3c02"

// handoverStore is a store whose clock the test moves, holding one task with
// the given marker.
func handoverStore(t *testing.T, marker, more string) (*Store, *time.Time) {
	t.Helper()
	store, _ := writerFixture(t, `{"type":"meta","version":2}
{"type":"section","id":"1a2b3c01","title":"Next Actions"}
{"type":"task","id":"1a2b3c02","parent":"1a2b3c01","state":"TODO","title":"Compare quotes"`+more+`,"delegation":`+marker+`}
{"type":"task","id":"1a2b3c03","parent":"1a2b3c01","state":"TODO","title":"Other"}
`)
	now := pinnedNow
	store.options.Now = func() time.Time { return now }
	return store, &now
}

const (
	claimedMarker = `{"kind":"agent","mode":"research","status":"claimed","assignee":"clara/opus/1","at":"2026-03-14T15:00:00Z","note":"Three quotes"}`
	worker        = "clara/opus/1"
	claimedAt     = "2026-03-14T15:00:00Z"
)

func write(t *testing.T, store *Store, want MutationStatus, request DelegationRequest) MutationResult {
	t.Helper()
	request.ID = handoverID
	if request.ClaimedAt == "" {
		request.ClaimedAt = claimedAt
	}
	result := store.WriteDelegation(request)
	if result.Status != want {
		t.Fatalf("%s: status = %q (%v), want %q", request.Verb, result.Status, result.Errors, want)
	}
	return result
}

func field(t *testing.T, store *Store, key string) string {
	t.Helper()
	for _, row := range freshRecords(store.org) {
		if row.String("id") == handoverID {
			if key == DelegationField {
				raw, _ := row.Get(key)
				return string(raw)
			}
			return row.String(key)
		}
	}
	t.Fatal("task is gone")
	return ""
}

func clean(t *testing.T, store *Store) {
	t.Helper()
	if result := store.checkFile(store.org); !result.OK() || len(result.Warnings) > 0 {
		t.Fatalf("check: errors %v warnings %v", result.Errors, result.Warnings)
	}
}

func TestHandoverRoundTrip(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, `,"body":"Call first."`)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: " Reading the first quote ", Worker: worker})
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Go with two.\n\nIt has a warranty.", WorkRef: "https://x.y/z", Worker: worker})
	want := `{"kind":"agent","mode":"research","status":"claimed","assignee":"clara/opus/1","at":"2026-03-14T15:00:00Z","work_ref":"https://x.y/z","note":"Three quotes",` +
		`"progress":{"text":"Reading the first quote","at":"2026-03-14T15:09:26Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"},"result":{"summary":"Go with two.\n\nIt has a warranty.","at":"2026-03-14T15:10:26Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"}}`
	if got := field(t, store, DelegationField); got != want {
		t.Fatalf("marker\n got %s\nwant %s", got, want)
	}
	clean(t, store)

	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbSendBack, Text: "  "})
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "How long is it?"})
	want = `{"kind":"agent","mode":"research","status":"ready","at":"2026-03-14T15:11:26Z","work_ref":"https://x.y/z","note":"Three quotes","agent":"clara",` +
		`"sent_back":{"note":"How long is it?","at":"2026-03-14T15:11:26Z"},"round":1}`
	if got := field(t, store, DelegationField); got != want {
		t.Fatalf("sent back\n got %s\nwant %s", got, want)
	}
	body := "Call first.\n- Result from clara: Go with two.\n\n  It has a warranty.\n- Sent back: How long is it?"
	if got := field(t, store, "body"); got != body {
		t.Fatalf("notes\n got %q\nwant %q", got, body)
	}
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbSendBack, Text: "Again"})

	// The pool task now waits for the agent that did the work, which still
	// reads the note once it has claimed.
	write(t, store, MutationConflict, DelegationRequest{Verb: VerbClaim, Worker: "codex/1"})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: "clara/opus/2"})
	if got := handoverOf(row(t, store)); got.SentBack == nil || got.Progress != nil || got.Result != nil {
		t.Fatalf("after the second claim: %+v", got)
	}
	// One undo step per decision: the claim, then the send back.
	undoOne(t, store)
	undoOne(t, store)
	if got := handoverOf(row(t, store)); got.Result == nil || field(t, store, "body") != "Call first." {
		t.Fatalf("undoing the send back left %+v, %q", got, field(t, store, "body"))
	}
	clean(t, store)
}

func row(t *testing.T, store *Store) record.Record {
	t.Helper()
	rows := freshRecords(store.org)
	return rows[locateStableIndex(rows, handoverID)]
}

func undoOne(t *testing.T, store *Store) {
	t.Helper()
	if outcome, label := store.HistoryStep(-1); outcome != HistoryOK {
		t.Fatalf("undo: %q %q", outcome, label)
	}
}

func TestOnlyTheHoldingWorkerReports(t *testing.T) {
	for _, verb := range []DelegationVerb{VerbProgress, VerbResult} {
		store, _ := handoverStore(t, claimedMarker, "")
		for _, other := range []string{"", "clara", "clara/opus/2"} {
			if got := write(t, store, MutationConflict, DelegationRequest{Verb: verb, Text: "x", Worker: other}); got.Summary.Holder != worker {
				t.Errorf("holder = %q", got.Summary.Holder)
			}
		}
		ready, _ := handoverStore(t, `{"kind":"agent","mode":"research","status":"ready","at":"2026-03-14T15:00:00Z"}`, "")
		write(t, ready, MutationConflict, DelegationRequest{Verb: verb, Text: "x", Worker: worker})
	}
	store, _ := handoverStore(t, claimedMarker, "")
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Done", Worker: worker})
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbProgress, Text: "More", Worker: worker})
	write(t, store, MutationNoChange, DelegationRequest{Verb: VerbResult, Text: "Done", Worker: worker})
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbResult, Text: "Done, better", Worker: worker})
	if got := patch(t, store, handoverID, FieldState, TextValue("DONE")); got.Status != MutationOK {
		t.Fatalf("accept: %v %v", got.Status, got.Errors)
	}
	if got := handoverOf(row(t, store)); got.Result == nil || got.Result.Text != "Done" {
		t.Fatalf("an accepted result is kept with the task: %+v", got)
	}
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbProgress, Text: "More", Worker: worker})
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbSendBack, Text: "More"})
}

func TestProgressIsThrottledAndBounded(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, "")
	say := func(want MutationStatus, text string) MutationResult {
		return write(t, store, want, DelegationRequest{Verb: VerbProgress, Text: text, Worker: worker})
	}
	say(MutationInvalid, strings.Repeat("é", record.ProgressLimit+1))
	say(MutationInvalid, "two\nlines")
	say(MutationOK, strings.Repeat("é", record.ProgressLimit))
	*now = now.Add(4 * time.Second)
	before := readStore(t, store)
	if got := say(MutationNoChange, "Too soon"); got.Summary.RetryAfter != 11 {
		t.Fatalf("retry after = %d", got.Summary.RetryAfter)
	}
	if readStore(t, store) != before {
		t.Fatal("a throttled line was written")
	}
	*now = now.Add(-6 * time.Second) // a clock a little behind is no way around it
	if got := say(MutationNoChange, "Still too soon"); got.Summary.RetryAfter != 17 {
		t.Fatalf("retry after = %d", got.Summary.RetryAfter)
	}
	*now = now.Add(17 * time.Second)
	say(MutationOK, "Next")
	if got := say(MutationNoChange, "Next"); got.Summary.RetryAfter != 0 {
		t.Fatalf("repeating a line asked for a retry in %d", got.Summary.RetryAfter)
	}

	// A device whose clock is behind still writes a line that counts and that
	// is later than the one it replaces.
	*now = pinnedNow.Add(-time.Hour)
	say(MutationOK, "From a slow clock")
	if got := handoverOf(row(t, store)).Progress; got == nil || got.At != "2026-03-14T15:09:42Z" {
		t.Fatalf("slow clock progress = %+v", got)
	}
}

// A progress line is not an edit: it moves neither the revision an open editor
// holds nor the update stamp, and undo still reverts what the owner did last.
func TestProgressLeavesRevisionStampAndUndoAlone(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, "")
	revision := func() string {
		snapshot, err := store.ReadSnapshot(false)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range snapshot.Items() {
			if item.ID == handoverID {
				return snapshot.RevisionFor(item)
			}
		}
		t.Fatal("task is gone")
		return ""
	}
	retitle := func(title string) {
		if got := patch(t, store, handoverID, FieldTitle, TextValue(title)); got.Status != MutationOK {
			t.Fatal(got)
		}
	}
	retitle("Compare three quotes")
	retitle("Compare four quotes")
	undoOne(t, store)
	was, stamp := revision(), field(t, store, "updated")
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: "One", Worker: worker})
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: "Two", Worker: worker})
	if revision() != was || field(t, store, "updated") != stamp {
		t.Fatalf("progress moved the revision or the stamp: %q → %q", stamp, field(t, store, "updated"))
	}
	if outcome, label := store.HistoryStep(1); outcome != HistoryOK || field(t, store, "title") != "Compare four quotes" {
		t.Fatalf("redo after progress: %q %q", outcome, label)
	}
	undoOne(t, store)
	undoOne(t, store)
	if got := field(t, store, "title"); got != "Compare quotes" {
		t.Fatalf("undo after progress left %q", got)
	}
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Done", Worker: worker})
	if revision() == was {
		t.Fatal("a result must move the revision")
	}
}

// Whatever takes a waiting result off the marker files it in the notes once.
func TestAResultIsNeverDropped(t *testing.T) {
	result := claimedMarker[:len(claimedMarker)-1] + `,"result":{"summary":"Go with two","at":"2026-03-14T15:05:00Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"}}`
	const filed = "- Result from clara: Go with two"
	for _, verb := range []DelegationRequest{{Verb: VerbUndelegate}, {Verb: VerbRelease, Worker: worker}, {Verb: VerbRelease, Force: true}} {
		store, _ := handoverStore(t, result, "")
		write(t, store, MutationOK, verb)
		if got := field(t, store, "body"); got != filed {
			t.Errorf("%s notes = %q", verb.Verb, got)
		}
		clean(t, store)
	}
	store, _ := handoverStore(t, result, `,"scheduled":"2026-03-14","recur":"+1w"`)
	if got := patch(t, store, handoverID, FieldState, TextValue("DONE")); got.Status != MutationOK {
		t.Fatal(got)
	}
	if got := field(t, store, "body"); got != "- Did [2026-06-10].\n- Result from clara: Go with two" {
		t.Errorf("rollover notes = %q", got)
	}
	if got := field(t, store, DelegationField); got != `{"kind":"agent","mode":"research","status":"ready","at":"2026-03-14T15:09:26Z","note":"Three quotes","round":1}` {
		t.Errorf("next occurrence = %s", got)
	}
}

// Tasks 1.22 to 1.28 rewrite object members as strings and leave them behind
// on a released marker.
func TestMembersAnOlderTasksRewrote(t *testing.T) {
	strung := claimedMarker[:len(claimedMarker)-1] +
		`,"progress":"{\"text\":\"Reading\",\"at\":\"2026-03-14T15:04:00Z\",\"worker\":\"clara/opus/1\",\"claimed_at\":\"2026-03-14T15:00:00Z\",\"step\":2}","result":"{\"summary\":\"Two\",\"at\":\"2026-03-14T15:05:00Z\",\"worker\":\"clara/opus/1\",\"claimed_at\":\"2026-03-14T15:00:00Z\"}","later":{"x":1}}`
	store, _ := handoverStore(t, strung, "")
	if got := handoverOf(row(t, store)); got.Progress == nil || got.Result == nil || got.Result.Text != "Two" {
		t.Fatalf("string spelling: %+v", got)
	}
	write(t, store, MutationOK, DelegationRequest{Verb: VerbWorkRef, WorkRef: "pr/1"})
	if got := field(t, store, DelegationField); !strings.HasSuffix(got,
		`"progress":{"text":"Reading","at":"2026-03-14T15:04:00Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z","step":2},"result":{"summary":"Two","at":"2026-03-14T15:05:00Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"},"later":{"x":1}}`) {
		t.Fatalf("rewritten as %s", got)
	}

	// Leftovers of an earlier claim say nothing about this one, and the next
	// write drops them.
	stale := strings.Replace(strung, `"at":"2026-03-14T15:00:00Z"`, `"at":"2026-03-14T15:08:00Z"`, 1)
	store, _ = handoverStore(t, stale, "")
	if got := handoverOf(row(t, store)); got != (record.Handover{}) {
		t.Fatalf("leftovers count: %+v", got)
	}
	write(t, store, MutationInvalid, DelegationRequest{Verb: VerbSendBack, Text: "No"})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbRelease, Worker: worker})
	if got := field(t, store, DelegationField); strings.Contains(got, "progress") || strings.Contains(got, "result") || field(t, store, "body") != "" {
		t.Fatalf("released as %s", got)
	}
}

// A member nobody can read is a warning and absent. It never blocks a write.
func TestMalformedMembersNeverBlockTheLibrary(t *testing.T) {
	for _, bad := range []string{`"progress":"Reading"`, `"progress":["x"]`, `"result":{"summary":"x"}`, `"result":{"summary":5,"at":"2026-03-14T15:05:00Z","worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"}`, `"result":{"summary":"x","at":"2026-03-14T15:05:00Z"}`, `"sent_back":{"note":"x","at":"today"}`} {
		store, _ := handoverStore(t, claimedMarker[:len(claimedMarker)-1]+","+bad+"}", "")
		result := check.CheckText([]byte(readStore(t, store)))
		if !result.OK() || len(result.Warnings) != 1 {
			t.Errorf("%s: errors %v, warnings %v", bad, result.Errors, result.Warnings)
		}
		if got := handoverOf(row(t, store)); got != (record.Handover{}) {
			t.Errorf("%s counts: %+v", bad, got)
		}
		write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Fine", Worker: worker})
	}
}

// The worker id can hold the task twice. A retry from the first round must not
// speak for the second, even when every write falls in one second.
func TestALateRetryDoesNotAnswerTheNextRound(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, "")
	*now = now.Add(-time.Hour) // a clock far behind the marker's
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "First", Worker: worker})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "More"})
	if got := delegationMarker(row(t, store)).text("at"); got != "2026-03-14T15:00:01Z" {
		t.Fatalf("sent back at %s, want a second after the claim", got)
	}
	write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: worker})
	again := delegationMarker(row(t, store)).text("at")
	if again != "2026-03-14T15:00:01Z" {
		t.Fatalf("claimed again at %s", again)
	}
	for _, verb := range []DelegationVerb{VerbProgress, VerbResult} {
		write(t, store, MutationConflict, DelegationRequest{Verb: verb, Text: "First", Worker: worker})
		write(t, store, MutationOK, DelegationRequest{Verb: verb, Text: "Second", Worker: worker, ClaimedAt: again})
	}
}

// Neither a briefing edit on a slow clock nor the next occurrence leads back to
// the identity of a claim that has ended.
func TestAnEndedClaimIsNeverNamedAgain(t *testing.T) {
	for _, more := range []string{"", `,"scheduled":"2026-03-14","recur":"+1w"`} {
		store, now := handoverStore(t, claimedMarker, more)
		*now, _ = time.Parse(time.RFC3339, claimedAt)
		write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "First", Worker: worker})
		if more == "" {
			write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "More"})
			write(t, store, MutationOK, DelegationRequest{Verb: VerbDelegationNote, Note: "Clarified"})
			write(t, store, MutationOK, DelegationRequest{Verb: VerbDelegate, Kind: "agent", Mode: "implement"})
		} else if got := patch(t, store, handoverID, FieldState, TextValue("DONE")); got.Status != MutationOK {
			t.Fatal(got)
		}
		write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: worker})
		write(t, store, MutationConflict, DelegationRequest{Verb: VerbResult, Text: "First", Worker: worker})
	}
}

// The same, when the worker releases on a clock that is behind.
func TestAReleasedClaimIsNeverNamedAgain(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, "")
	*now, _ = time.Parse(time.RFC3339, claimedAt)
	*now = now.Add(-5 * time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbRelease, Worker: worker})
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: worker})
	write(t, store, MutationConflict, DelegationRequest{Verb: VerbResult, Text: "Old", Worker: worker})
}

// One device goes through a second round and accepts it; the other, still on
// the first result, only renames the task. Nothing there needs a person.
func TestAnOldResultIsNotACompetingOne(t *testing.T) {
	store, _ := handoverStore(t, claimedMarker, "")
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "First", Worker: worker})
	base := store.SyncLibrary(nil).Pair
	other, _ := writerFixture(t, base.Live)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "More"})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: worker})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Second", Worker: worker,
		ClaimedAt: delegationMarker(row(t, store)).text("at")})
	patch(t, store, handoverID, FieldState, TextValue("DONE"))
	patch(t, other, handoverID, FieldTitle, TextValue("Renamed"))
	got := store.SyncLibrary(&SyncMerge{ExpectedRevision: store.SyncLibrary(nil).Pair.Revision, Base: &base,
		Remote: other.SyncLibrary(nil).Pair})
	if got.Status != MutationOK || field(t, store, "title") != "Renamed" || handoverOf(row(t, store)).Result.Text != "Second" ||
		strings.Count(field(t, store, "body"), "First") != 1 {
		t.Fatalf("%v: %s", got.Status, readStore(t, store))
	}
}

// What an older Tasks wrote as strings is respelled by the next write, which
// may be a progress line and must not move the revision.
func TestProgressRespellsWithoutMovingTheRevision(t *testing.T) {
	store, _ := handoverStore(t, claimedMarker[:len(claimedMarker)-1]+`,"round":"1"}`, "")
	digest := func() string {
		snapshot, err := store.ReadSnapshot(false)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range snapshot.Items() {
			if item.ID == handoverID {
				return snapshot.RevisionFor(item)
			}
		}
		return ""
	}
	before := digest()
	write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: "Reading", Worker: worker})
	if digest() != before {
		t.Fatal("the revision moved")
	}
}

// An Undo notice, a move or a list edit made on a list that was read before a
// progress line arrived still works, whichever device wrote the line.
func TestProgressLeavesLibraryRevisionsUsable(t *testing.T) {
	arrive := map[string]func(*testing.T, *Store, *time.Time){
		"local": func(t *testing.T, store *Store, now *time.Time) {
			*now = now.Add(time.Minute)
			write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: now.Format(time.RFC3339), Worker: worker})
		},
		"sync": func(t *testing.T, store *Store, now *time.Time) {
			*now = now.Add(time.Minute)
			base := store.SyncLibrary(nil).Pair
			other, _ := writerFixture(t, base.Live)
			other.options.Now = store.options.Now
			write(t, other, MutationOK, DelegationRequest{Verb: VerbProgress, Text: now.Format(time.RFC3339), Worker: worker})
			result := store.SyncLibrary(&SyncMerge{ExpectedRevision: base.Revision, Base: &base, Remote: other.SyncLibrary(nil).Pair})
			if result.Status != MutationOK || !strings.Contains(result.Pair.Live, now.Format(time.RFC3339)) {
				t.Fatalf("sync: %v", result.Status)
			}
		},
	}
	for name, line := range arrive {
		t.Run(name, func(t *testing.T) {
			store, now := handoverStore(t, claimedMarker, "")
			patch(t, store, handoverID, FieldTitle, TextValue("Compare three quotes"))
			read := revisionOfSnapshot(store.FileSnapshot())
			line(t, store, now)
			line(t, store, now)
			if !store.StoreRevisionHolds(read) {
				t.Fatal("two progress lines made the revision stale")
			}
			// Sync itself still compares the exact bytes.
			if got := store.SyncLibrary(&SyncMerge{ExpectedRevision: read, Remote: store.SyncLibrary(nil).Pair}); got.Status != MutationStale {
				t.Fatalf("sync accepted an older revision: %v", got.Status)
			}
			if step := store.GuardedHistoryStep(-1, read); step.Outcome != HistoryOK || field(t, store, "title") != "Compare quotes" {
				t.Fatalf("undo from the old notice: %+v, %q", step, field(t, store, "title"))
			}
			if store.StoreRevisionHolds(read) {
				t.Fatal("the revision outlived an edit")
			}
		})
	}
}

// A sync that brings anything besides progress is still a checkpoint.
func TestSyncWithProgressAndAnEditBlocksUndo(t *testing.T) {
	store, _ := handoverStore(t, claimedMarker, "")
	patch(t, store, handoverID, FieldTitle, TextValue("Compare three quotes"))
	base := store.SyncLibrary(nil).Pair
	other, _ := writerFixture(t, base.Live)
	write(t, other, MutationOK, DelegationRequest{Verb: VerbProgress, Text: "Reading", Worker: worker})
	patch(t, other, "1a2b3c03", FieldTitle, TextValue("Another"))
	if got := store.SyncLibrary(&SyncMerge{ExpectedRevision: base.Revision, Base: &base, Remote: other.SyncLibrary(nil).Pair}); got.Status != MutationOK {
		t.Fatal(got.Status)
	}
	if outcome, _ := store.HistoryStep(-1); outcome != HistoryEmpty || store.StoreRevisionHolds(base.Revision) {
		t.Fatalf("undo crossed the sync: %v", outcome)
	}
}

// Completing a task accepts the result that was read, and nothing newer.
func TestCompletingGuardsTheResultRead(t *testing.T) {
	store, now := handoverStore(t, claimedMarker, "")
	baseline := func() string {
		rows := freshRecords(store.org)
		digest, err := lifecycleFingerprint(rows, locateStableIndex(rows, handoverID))
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	start := baseline()
	write(t, store, MutationOK, DelegationRequest{Verb: VerbProgress, Text: "Reading", Worker: worker})
	if baseline() != start {
		t.Fatal("a progress line changed the completion baseline")
	}
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Two", Worker: worker})
	first := baseline()
	write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "More"})
	*now = now.Add(time.Minute)
	write(t, store, MutationOK, DelegationRequest{Verb: VerbClaim, Worker: worker})
	again := delegationMarker(row(t, store)).text("at")
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Two", Worker: worker, ClaimedAt: again})
	if first == start || baseline() == first {
		t.Fatal("the completion baseline ignores the result")
	}
}

// The table in docs/cli-spec.md as Daymark's sync sees it: what merges, and
// what stops for a person with nothing installed.
func TestSyncOfHandedWork(t *testing.T) {
	type device func(*testing.T, *Store)
	do := func(request DelegationRequest) device {
		return func(t *testing.T, store *Store) { write(t, store, MutationOK, request) }
	}
	set := func(field PatchField, value string) device {
		return func(t *testing.T, store *Store) {
			if got := patch(t, store, handoverID, field, TextValue(value)); got.Status != MutationOK {
				t.Fatal(got.Status, got.Errors)
			}
		}
	}
	accept, rename := set(FieldState, "DONE"), set(FieldTitle, "Renamed")
	sendBack := do(DelegationRequest{Verb: VerbSendBack, Text: "More"})
	keepOpen := do(DelegationRequest{Verb: VerbUndelegate})
	reference := do(DelegationRequest{Verb: VerbWorkRef, WorkRef: "pr/1"})
	release := do(DelegationRequest{Verb: VerbRelease, Worker: worker})
	// The line was written before the result, and reaches the others after it.
	line := func(t *testing.T, store *Store) {
		text := strings.Replace(readStore(t, store), `"result":{`, `"progress":{"text":"Reading","at":"2026-03-14T15:04:00Z",`+
			`"worker":"clara/opus/1","claimed_at":"2026-03-14T15:00:00Z"},"result":{`, 1)
		if err := os.WriteFile(store.org, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start, _ := handoverStore(t, claimedMarker, "")
	write(t, start, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Two", Worker: worker})
	base := start.SyncLibrary(nil).Pair
	for _, c := range []struct {
		name        string
		left, right device
		want        MutationStatus
		holds       string
	}{
		{"accept, progress", accept, line, MutationOK, `"state":"DONE"`},
		{"accept, other fields", accept, rename, MutationOK, `"result":{"summary":"Two"`},
		{"accept, send back", accept, sendBack, MutationConflict, ""},
		{"accept, release", accept, release, MutationConflict, ""},
		{"accept, keep open", accept, keepOpen, MutationConflict, ""},
		{"finished unseen, a result", nil, nil, MutationConflict, ""},
		{"send back, progress", sendBack, line, MutationOK, `"round":1`},
		{"send back, other fields", sendBack, rename, MutationOK, `"sent_back":{"note":"More"`},
		{"send back, work reference", sendBack, reference, MutationConflict, ""},
		{"keep open, progress", keepOpen, line, MutationOK, `- Result from clara: Two`},
		{"keep open, send back", keepOpen, sendBack, MutationConflict, ""},
		{"work reference, progress", reference, line, MutationOK, `"work_ref":"pr/1"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := base
			if c.left == nil {
				before, _ := handoverStore(t, claimedMarker, "")
				base = before.SyncLibrary(nil).Pair
				c.left, c.right = accept, do(DelegationRequest{Verb: VerbResult, Text: "Two", Worker: worker})
			}
			for _, sides := range [][2]device{{c.left, c.right}, {c.right, c.left}} {
				stores := [2]*Store{}
				for index, change := range sides {
					stores[index], _ = writerFixture(t, base.Live)
					now := pinnedNow.Add(time.Minute)
					stores[index].options.Now = func() time.Time { return now }
					change(t, stores[index])
				}
				local := stores[0].SyncLibrary(nil).Pair
				got := stores[0].SyncLibrary(&SyncMerge{ExpectedRevision: local.Revision, Base: &base, Remote: stores[1].SyncLibrary(nil).Pair})
				// The other side may have had nothing this one lacks.
				if got.Status != c.want && !(c.want == MutationOK && got.Status == MutationNoChange) {
					t.Fatalf("status %v, want %v", got.Status, c.want)
				}
				text := readStore(t, stores[0])
				if c.want == MutationConflict && text != local.Live || !strings.Contains(text, c.holds) {
					t.Fatalf("library after %v:\n%s", got.Status, text)
				}
			}
		})
	}
}

// The round follows the delegation through a new mode or person, and no
// surface's marker mentions it.
func TestTheRoundOutlivesARestatedDelegation(t *testing.T) {
	store, _ := handoverStore(t, claimedMarker, "")
	write(t, store, MutationOK, DelegationRequest{Verb: VerbResult, Text: "Two", Worker: worker})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbSendBack, Text: "More"})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbDelegate, Kind: "agent", Mode: "implement"})
	write(t, store, MutationOK, DelegationRequest{Verb: VerbDelegate, Kind: "human", Assignee: "pat@example.com"})
	if got := field(t, store, DelegationField); !strings.HasSuffix(got, `"round":1}`) {
		t.Fatalf("marker = %s", got)
	}
	clean(t, store)
}
