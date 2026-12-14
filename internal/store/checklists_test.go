package store

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/merge"
)

// ADR 0018, review of the first cut: independent ticks survive a real sync,
// the migration is once per library and undoable, and the merge is symmetric.
func TestSyncKeepsIndependentChecklistTicks(t *testing.T) {
	task := func(first, second string) string {
		return `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","checklist":[` + first + `,` + second + `]}` + "\n"
	}
	open1, open2 := `{"title":"one"}`, `{"title":"two"}`
	done1, done2 := `{"title":"one","done":true}`, `{"title":"two","done":true}`
	base := syncTestPair(syncHead + task(open1, open2))
	remote := syncTestPair(syncHead + task(open1, done2))
	s, _ := writerFixture(t, syncHead+task(done1, open2))
	start := s.SyncLibrary(nil)
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	if result.Status != MutationOK {
		t.Fatalf("sync refused independent ticks: %+v", result.Status)
	}
	if !strings.Contains(result.Pair.Live, `"checklist":[{"title":"one","done":true},{"title":"two","done":true}]`) {
		t.Fatalf("merged %s", result.Pair.Live)
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("merged library invalid")
	}
}

func TestChecklistItemwiseIsSymmetricAndKeepsUnknownMembers(t *testing.T) {
	base := json.RawMessage(`[{"title":"a","color":"red"},{"title":"b"}]`)
	ticked := json.RawMessage(`[{"title":"a","color":"red","done":true},{"title":"b"}]`)
	recolored := json.RawMessage(`[{"title":"a","color":"blue"},{"title":"b"}]`)
	if _, ok := merge.ChecklistItemwise(base, ticked, recolored); ok {
		t.Fatal("a changed unknown member must not merge item-wise")
	}
	other := json.RawMessage(`[{"title":"a","color":"red"},{"title":"b","note":"n"}]`)
	one, ok1 := merge.ChecklistItemwise(base, ticked, other)
	two, ok2 := merge.ChecklistItemwise(base, other, ticked)
	if !ok1 || !ok2 || string(one) != string(two) ||
		string(one) != `[{"title":"a","done":true,"color":"red"},{"title":"b","note":"n"}]` {
		t.Fatalf("not symmetric: %s / %s", one, two)
	}
}

func TestMigrationRunsOncePerLibraryAndUndoesBothFiles(t *testing.T) {
	live := syncHead + `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","body":"Note\n- [x] one\n- [ ] two"}` + "\n" +
		`{"type":"task","id":"aaaa0003","parent":"aaaa0001","state":"TODO","title":"Long","body":"- [ ] ` + strings.Repeat("x", 1001) + `"}` + "\n"
	archive := `{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0009","state":"DONE","title":"Old","closed":"2026-01-01","archived":"2026-02-01","archived_parent":"aaaa0001","body":"- [x] gone"}` + "\n"
	s, _ := writerFixture(t, live)
	if err := writeArchiveForTest(s, archive); err != nil {
		t.Fatal(err)
	}
	result := s.MigrateChecklists()
	if result.Status != MutationOK || strings.Join(result.TouchedIDs, ",") != "aaaa0002,aaaa0009" ||
		strings.Join(result.Summary.SkippedIDs, ",") != "aaaa0003" {
		t.Fatalf("migrate: %+v", result)
	}
	migrated := readStore(t, s)
	if !strings.Contains(migrated, `{"type":"meta","version":2}`) ||
		!strings.Contains(migrated, `"checklist":[{"title":"one","done":true},{"title":"two"}],"body":"Note"`) ||
		!strings.Contains(migrated, `"title":"Long","body":"- [ ] xxx`) {
		t.Fatalf("live after migration: %s", migrated)
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("migrated library invalid")
	}
	// A second run moves nothing and writes nothing; the long one is still reported.
	if again := s.MigrateChecklists(); again.Status != MutationNoChange || strings.Join(again.Summary.SkippedIDs, ",") != "aaaa0003" {
		t.Fatalf("second run: %+v", again)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || readStore(t, s) != live || readArchiveForTest(t, s) != archive {
		t.Fatal("undo did not restore both files exactly")
	}
}

func writeArchiveForTest(s *Store, text string) error {
	return os.WriteFile(s.archive, []byte(text), 0o600)
}

func readArchiveForTest(t *testing.T, s *Store) string {
	t.Helper()
	raw, err := os.ReadFile(s.archive)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Review: a repeat that rolled on one device keeps its fresh checklist when
// another device ticked an entry of the old occurrence.
func TestSyncRollWinsOverATickOnTheOldOccurrence(t *testing.T) {
	task := func(scheduled, items string) string {
		return `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","scheduled":"` + scheduled +
			`","recur":"++1d","checklist":[` + items + `]}` + "\n"
	}
	base := syncTestPair(syncHead + task("2026-07-15", `{"title":"one","done":true},{"title":"two"}`))
	remote := syncTestPair(syncHead + task("2026-07-15", `{"title":"one","done":true},{"title":"two","done":true}`))
	s, _ := writerFixture(t, syncHead+task("2026-07-16", `{"title":"one"},{"title":"two"}`))
	start := s.SyncLibrary(nil)
	// The merge is the local file as it stands, so nothing needs writing.
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	live := readStore(t, s)
	if (result.Status != MutationOK && result.Status != MutationNoChange) || !strings.Contains(live, `"scheduled":"2026-07-16"`) ||
		!strings.Contains(live, `"checklist":[{"title":"one"},{"title":"two"}]`) {
		t.Fatalf("roll vs tick: %+v %s", result.Status, live)
	}
	// And the other way round: the remote rolled, the local ticked.
	s2, _ := writerFixture(t, syncHead+task("2026-07-15", `{"title":"one","done":true},{"title":"two","done":true}`))
	rolledRemote := syncTestPair(syncHead + task("2026-07-16", `{"title":"one"},{"title":"two"}`))
	start2 := s2.SyncLibrary(nil)
	merged := s2.SyncLibrary(&SyncMerge{ExpectedRevision: start2.Pair.Revision, Base: &base, Remote: rolledRemote})
	if merged.Status != MutationOK || !strings.Contains(readStore(t, s2), `"checklist":[{"title":"one"},{"title":"two"}]`) {
		t.Fatalf("remote roll: %+v %s", merged.Status, readStore(t, s2))
	}
}

// Review: an untouched checklist spelled with done:false is not an edit.
func TestSyncIgnoresChecklistSpelling(t *testing.T) {
	spelled := `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","checklist":[{"title":"one","done":false}]}` + "\n"
	base := syncTestPair(syncHead + spelled)
	remote := syncTestPair(syncHead + strings.Replace(spelled, `"title":"A"`, `"title":"A","priority":"B"`, 1))
	s, _ := writerFixture(t, syncHead+strings.Replace(spelled, `"title":"A"`, `"title":"Renamed"`, 1))
	start := s.SyncLibrary(nil)
	if result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote}); result.Status != MutationOK {
		t.Fatalf("spelling looked like an edit: %+v", result.Status)
	}
}

// daymark GH #36: one device ticking an entry while another cancels it is not
// an item-wise merge; cancelling one entry while another is ticked is.
func TestChecklistItemwiseWithCancelled(t *testing.T) {
	base := json.RawMessage(`[{"title":"a"},{"title":"b"}]`)
	if _, ok := merge.ChecklistItemwise(base, json.RawMessage(`[{"title":"a","done":true},{"title":"b"}]`),
		json.RawMessage(`[{"title":"a","cancelled":true},{"title":"b"}]`)); ok {
		t.Fatal("tick and cancel on one entry merged")
	}
	merged, ok := merge.ChecklistItemwise(base, json.RawMessage(`[{"title":"a","done":true},{"title":"b"}]`),
		json.RawMessage(`[{"title":"a"},{"title":"b","cancelled":true}]`))
	if !ok || string(merged) != `[{"title":"a","done":true},{"title":"b","cancelled":true}]` {
		t.Fatalf("merged %s", merged)
	}
}

// Review qc_882ba8c8: from done, a reopen on one side and a cancel on the
// other changed one status two ways, which is a conflict.
func TestChecklistStatusChangedTwoWaysConflicts(t *testing.T) {
	base := json.RawMessage(`[{"title":"a","done":true}]`)
	if _, ok := merge.ChecklistItemwise(base, json.RawMessage(`[{"title":"a"}]`), json.RawMessage(`[{"title":"a","cancelled":true}]`)); ok {
		t.Fatal("reopen and cancel merged")
	}
	if got, ok := merge.ChecklistItemwise(base, json.RawMessage(`[{"title":"a"}]`), base); !ok || string(got) != `[{"title":"a"}]` {
		t.Fatalf("one-sided reopen: %s", got)
	}
}

// Review qc_882ba8c8: an all-open checklist rolls with unchanged bytes while
// the other device cancels an entry of the old occurrence; the roll wins.
func TestSyncRollWinsWhenItsChecklistWasAlreadyOpen(t *testing.T) {
	task := func(scheduled, items string) string {
		return `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","scheduled":"` + scheduled +
			`","recur":"++1d","checklist":[` + items + `]}` + "\n"
	}
	base := syncTestPair(syncHead + task("2026-07-15", `{"title":"one"}`))
	remote := syncTestPair(syncHead + task("2026-07-15", `{"title":"one","cancelled":true}`))
	s, _ := writerFixture(t, syncHead+task("2026-07-16", `{"title":"one"}`))
	start := s.SyncLibrary(nil)
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	if (result.Status != MutationOK && result.Status != MutationNoChange) || !strings.Contains(readStore(t, s), `"checklist":[{"title":"one"}]`) {
		t.Fatalf("roll vs old cancel: %+v %s", result.Status, readStore(t, s))
	}
}

// daymark GH #36: items an earlier Things import stored as done with a
// " (canceled)" suffix become cancelled items, live and archived, in one undo step.
func TestCancelledSuffixMigrationConvertsOnlyMarkedDoneItems(t *testing.T) {
	live := syncHead + `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","checklist":[{"heading":"Kit (canceled)"},{"title":"Tent (canceled)","done":true},{"title":"Map (Cancelled)","done":true},{"title":"Stove (canceled)"},{"title":"Rope","done":true}]}` + "\n" +
		`{"type":"task","id":"aaaa0003","parent":"aaaa0001","state":"TODO","title":"B","checklist":[{"title":"Plain","done":true}]}` + "\n"
	archive := `{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0009","state":"DONE","title":"Old","closed":"2026-01-01","archived":"2026-02-01","archived_parent":"aaaa0001","checklist":[{"title":"Gone (canceled)","done":true}]}` + "\n"
	s, _ := writerFixture(t, live)
	if err := writeArchiveForTest(s, archive); err != nil {
		t.Fatal(err)
	}
	result := s.MigrateCancelledChecklistItems()
	if result.Status != MutationOK || strings.Join(result.TouchedIDs, ",") != "aaaa0002,aaaa0009" {
		t.Fatalf("convert: %+v", result)
	}
	converted := readStore(t, s)
	want := `"checklist":[{"heading":"Kit (canceled)"},{"title":"Tent","cancelled":true},{"title":"Map","cancelled":true},{"title":"Stove (canceled)"},{"title":"Rope","done":true}]`
	if !strings.Contains(converted, want) {
		t.Fatalf("live after conversion: %s", converted)
	}
	if !strings.Contains(readArchiveForTest(t, s), `"checklist":[{"title":"Gone","cancelled":true}]`) {
		t.Fatalf("archive after conversion: %s", readArchiveForTest(t, s))
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("converted library invalid")
	}
	if again := s.MigrateCancelledChecklistItems(); again.Status != MutationNoChange {
		t.Fatalf("second run: %+v", again)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || readStore(t, s) != live || readArchiveForTest(t, s) != archive {
		t.Fatal("undo did not restore both files exactly")
	}
}
