package store

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/ranks"
	"github.com/marcus/tasks/internal/record"
)

// rankIn reads one task's rank in a view from the file as stored.
func rankIn(t *testing.T, s *Store, id, view string) string {
	t.Helper()
	for _, parsed := range record.Parse([]byte(readStore(t, s))).Records {
		if parsed.String("id") == id {
			values, problems := ranks.Parse(fieldRaw(parsed, ranks.Field))
			if len(problems) > 0 {
				t.Fatalf("%s has invalid ranks: %v", id, problems)
			}
			return values[view]
		}
	}
	t.Fatalf("no record %s", id)
	return ""
}

func sortedByRank(t *testing.T, s *Store, view string, ids ...string) string {
	t.Helper()
	ordered := append([]string{}, ids...)
	for i := range ordered {
		for j := i + 1; j < len(ordered); j++ {
			if rankIn(t, s, ordered[j], view) < rankIn(t, s, ordered[i], view) {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	return strings.Join(ordered, ",")
}

func TestOrderViewKeepsRanksAlreadyInOrder(t *testing.T) {
	s, _ := writerFixture(t, syncHead+syncA+syncB+syncC)
	result := s.OrderViewAt("today", []string{"aaaa0004", "aaaa0002", "aaaa0003"}, "")
	if result.Status != MutationOK || strings.Join(result.TouchedIDs, ",") != "aaaa0002,aaaa0003,aaaa0004" {
		t.Fatalf("first order: %+v", result)
	}
	if got := sortedByRank(t, s, "today", "aaaa0002", "aaaa0003", "aaaa0004"); got != "aaaa0004,aaaa0002,aaaa0003" {
		t.Fatalf("order = %s", got)
	}
	kept := rankIn(t, s, "aaaa0003", "today")
	// One move rewrites a single task: here either 2 or 4 moving gives the
	// new order, and 3 keeps its rank either way.
	result = s.OrderViewAt("today", []string{"aaaa0002", "aaaa0004", "aaaa0003"}, "")
	if result.Status != MutationOK || len(result.TouchedIDs) != 1 {
		t.Fatalf("one move touched %v", result.TouchedIDs)
	}
	if got := sortedByRank(t, s, "today", "aaaa0002", "aaaa0003", "aaaa0004"); got != "aaaa0002,aaaa0004,aaaa0003" {
		t.Fatalf("order after one move = %s", got)
	}
	if rankIn(t, s, "aaaa0003", "today") != kept {
		t.Fatal("a task that did not move was re-ranked")
	}
	kept = rankIn(t, s, "aaaa0002", "today")
	// The other view's ranks survive a write in this one.
	if s.OrderViewAt("anytime", []string{"aaaa0003", "aaaa0002"}, "").Status != MutationOK {
		t.Fatal("second view")
	}
	if rankIn(t, s, "aaaa0002", "today") != kept || rankIn(t, s, "aaaa0002", "anytime") == "" {
		t.Fatal("views are not independent")
	}
	// Already in order writes nothing, so redo survives it.
	if status, _ := s.HistoryStep(-1); status != HistoryOK {
		t.Fatal("undo")
	}
	before := readStore(t, s)
	if result := s.OrderViewAt("today", []string{"aaaa0002", "aaaa0003"}, ""); result.Status != MutationNoChange {
		t.Fatalf("no-op: %+v", result)
	}
	if readStore(t, s) != before || s.PeekHistory().Redo == nil {
		t.Fatal("a no-op order wrote or cleared redo")
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("ordered library invalid")
	}
}

func TestOrderViewUndoAndClear(t *testing.T) {
	s, _ := writerFixture(t, syncHead+syncA+syncB+syncC)
	if s.OrderViewAt("today", []string{"aaaa0003", "aaaa0002"}, "").Status != MutationOK {
		t.Fatal("order")
	}
	stamped := readStore(t, s)
	if strings.Count(stamped, `"updated":"`) != 2 {
		t.Fatalf("only the re-ranked tasks get an update stamp: %s", stamped)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || strings.Contains(readStore(t, s), `"ranks"`) {
		t.Fatal("undo did not remove the ranks")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || readStore(t, s) != stamped {
		t.Fatal("redo did not restore the ranks")
	}
	if s.OrderViewAt("anytime", []string{"aaaa0002"}, "").Status != MutationOK {
		t.Fatal("second view")
	}
	cleared := s.ClearViewOrderAt("today", "")
	if cleared.Status != MutationOK || strings.Join(cleared.TouchedIDs, ",") != "aaaa0002,aaaa0003" {
		t.Fatalf("clear: %+v", cleared)
	}
	if rankIn(t, s, "aaaa0003", "today") != "" || rankIn(t, s, "aaaa0002", "anytime") == "" ||
		strings.Contains(readStore(t, s), `"title":"B","ranks"`) {
		t.Fatalf("clear removed the wrong ranks: %s", readStore(t, s))
	}
	if s.ClearViewOrderAt("today", "").Status != MutationNoChange {
		t.Fatal("clearing nothing wrote")
	}
}

func TestOrderViewRefusals(t *testing.T) {
	archive := `{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0009","state":"DONE","title":"Old","closed":"2026-01-01","archived":"2026-02-01","archived_parent":"aaaa0001"}` + "\n"
	s, _ := writerFixture(t, syncHead+syncA+syncB)
	if err := writeArchiveForTest(s, archive); err != nil {
		t.Fatal(err)
	}
	before := readStore(t, s)
	for name, attempt := range map[string]func() MutationResult{
		"bad view":  func() MutationResult { return s.OrderViewAt("To Day", []string{"aaaa0002"}, "") },
		"empty":     func() MutationResult { return s.OrderViewAt("today", nil, "") },
		"duplicate": func() MutationResult { return s.OrderViewAt("today", []string{"aaaa0002", "aaaa0002"}, "") },
		"bad id":    func() MutationResult { return s.OrderViewAt("today", []string{"A"}, "") },
		"unknown":   func() MutationResult { return s.OrderViewAt("today", []string{"aaaa00ff"}, "") },
		"section":   func() MutationResult { return s.OrderViewAt("today", []string{"aaaa0001"}, "") },
		"archived":  func() MutationResult { return s.OrderViewAt("today", []string{"aaaa0009"}, "") },
		"clear":     func() MutationResult { return s.ClearViewOrderAt("smart_x", "") },
	} {
		if result := attempt(); result.Status != MutationInvalid || len(result.FieldErrors) != 1 {
			t.Errorf("%s: %+v", name, result)
		}
	}
	for name, attempt := range map[string]func() MutationResult{
		"order": func() MutationResult { return s.OrderViewAt("today", []string{"aaaa0002"}, "s1.stale") },
		"clear": func() MutationResult { return s.ClearViewOrderAt("today", "s1.stale") },
	} {
		if result := attempt(); result.Status != MutationStale {
			t.Errorf("stale %s: %+v", name, result)
		}
	}
	if readStore(t, s) != before {
		t.Fatal("a refused order wrote")
	}
	revision, err := s.StoreRevision()
	if err != nil {
		t.Fatal(err)
	}
	if s.OrderViewAt("today", []string{"aaaa0003", "aaaa0002"}, revision).Status != MutationOK {
		t.Fatal("a current pin was refused")
	}
}

// ADR 0019: a rank write is a change of place. It moves the location part of
// the task's revision and leaves its own fields and lifecycle parts alone, and
// a task without ranks keeps the revision it always had.
func TestRanksAreLocationInTheRevision(t *testing.T) {
	s, _ := writerFixture(t, syncHead+syncA+syncB)
	before, _ := s.TaskRevision("aaaa0002")
	untouched, _ := s.TaskRevision("aaaa0003")
	if s.OrderViewAt("today", []string{"aaaa0002"}, "").Status != MutationOK {
		t.Fatal("order")
	}
	after, _ := s.TaskRevision("aaaa0002")
	was, _ := revisionParts(before)
	now, _ := revisionParts(after)
	if was[0] != now[0] || was[2] != now[2] || was[1] == now[1] {
		t.Fatalf("revision %s -> %s", before, after)
	}
	if again, _ := s.TaskRevision("aaaa0003"); again != untouched {
		t.Fatal("an unranked task's revision changed")
	}
	if s.ClearViewOrderAt("today", "").Status != MutationOK {
		t.Fatal("clear")
	}
	if cleared, _ := s.TaskRevision("aaaa0002"); cleared != before {
		t.Fatal("clearing the ranks did not restore the revision")
	}
}

// Daymark's sync merges two devices' orders view by view. One view moved on
// both devices, even for the same task, settles by the newer side instead of
// refusing: an order is display data a person can redo, and two devices
// dragged to the same visible order from different ranks still write
// different ones, so making the edits agree can't settle it.
func TestSyncMergesRanksViewByView(t *testing.T) {
	task := func(ranks, stamp string) string {
		line := `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","ranks":` + ranks
		if stamp != "" {
			line += `,"updated":"` + stamp + `"`
		}
		return line + "}\n"
	}
	const older, newer = "2026-07-16T10:00:00Z#home", "2026-07-16T11:00:00Z#work"
	base := syncTestPair(syncHead + task(`{"today":"V"}`, "") + syncB)
	sync := func(local, remote string) SyncResult {
		t.Helper()
		s, _ := writerFixture(t, syncHead+local+syncB)
		start := s.SyncLibrary(nil)
		result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: syncTestPair(syncHead + remote + syncB)})
		if result.Status == MutationOK && (result.Pair.Live != readStore(t, s) || !check.CheckStore(s.org, s.archive).OK()) {
			t.Fatalf("merged library not written or invalid: %s", readStore(t, s))
		}
		return result
	}

	// Different views on each device both survive.
	result := sync(task(`{"anytime":"F","today":"V"}`, older), task(`{"today":"k"}`, newer))
	if result.Status != MutationOK || !strings.Contains(result.Pair.Live, `"ranks":{"anytime":"F","today":"k"}`) {
		t.Fatalf("view-by-view merge: %+v", result)
	}
	// The same view moved for the same task on both devices: the newer rank,
	// whichever device holds it, and the other device's other view survives.
	// When the local side is the newer, the merge is the local file, which
	// sync reports as no change for the other device to take.
	for name, run := range map[string]struct {
		local, remote, want string
		status              MutationStatus
	}{
		"remote newer": {task(`{"anytime":"F","today":"3"}`, older), task(`{"today":"k"}`, newer), `"ranks":{"anytime":"F","today":"k"}`, MutationOK},
		"local newer":  {task(`{"anytime":"F","today":"3"}`, newer), task(`{"today":"k"}`, older), `"ranks":{"anytime":"F","today":"3"}`, MutationNoChange},
	} {
		if result := sync(run.local, run.remote); result.Status != run.status || !strings.Contains(result.Pair.Live, run.want) {
			t.Fatalf("%s: %+v", name, result)
		}
	}
	// The same, with only the one view on each side.
	if result := sync(task(`{"today":"3"}`, older), task(`{"today":"k"}`, newer)); result.Status != MutationOK || !strings.Contains(result.Pair.Live, `"ranks":{"today":"k"}`) {
		t.Fatalf("one view on both sides: %+v", result)
	}
}

// ADR 0019: a delete or an archive on one device wins over a reorder of the
// same task on the other, in either direction, because an order is display
// data. A reorder that came with a real edit still refuses, as any edit
// against a delete does.
func TestSyncLetsADeleteOrArchiveWinOverAReorder(t *testing.T) {
	const stamp = "2026-07-16T11:00:00Z#work"
	baseLive := syncHead + `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","ranks":{"today":"V"}}` + "\n" + syncB
	reranked := syncHead + `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","ranks":{"anytime":"F","today":"k"},"updated":"` + stamp + `"}` + "\n" + syncB
	edited := strings.Replace(reranked, `"title":"A"`, `"title":"A, renamed"`, 1)
	removed := syncHead + syncB
	archive := `{"type":"meta","version":2}` + "\n" +
		`{"type":"task","id":"aaaa0002","state":"DONE","title":"A","closed":"2026-07-01","archived":"2026-07-02","archived_parent":"aaaa0001","ranks":{"today":"V"}}` + "\n"
	base := syncTestPair(baseLive)
	sync := func(local string, localArchive *string, remote SyncPair) (SyncResult, *Store) {
		t.Helper()
		s, _ := writerFixture(t, local)
		if localArchive != nil {
			if err := writeArchiveForTest(s, *localArchive); err != nil {
				t.Fatal(err)
			}
		}
		start := s.SyncLibrary(nil)
		return s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote}), s
	}
	for name, run := range map[string]struct {
		local        string
		localArchive *string
		remote       SyncPair
		archived     bool
	}{
		"local reorders, remote deletes":  {reranked, nil, syncTestPair(removed), false},
		"local deletes, remote reorders":  {removed, nil, syncTestPair(reranked), false},
		"local reorders, remote archives": {reranked, nil, syncTestPair(removed, archive), true},
		"local archives, remote reorders": {removed, &archive, syncTestPair(reranked), true},
	} {
		result, s := sync(run.local, run.localArchive, run.remote)
		if result.Status != MutationOK && result.Status != MutationNoChange {
			t.Fatalf("%s: refused: %+v", name, result)
		}
		if strings.Contains(result.Pair.Live, `"id":"aaaa0002"`) || !strings.Contains(result.Pair.Live, `"id":"aaaa0003"`) {
			t.Fatalf("%s: live = %s", name, result.Pair.Live)
		}
		inArchive := result.Pair.Archive != nil && strings.Contains(*result.Pair.Archive, `"id":"aaaa0002"`)
		if inArchive != run.archived {
			t.Fatalf("%s: archive = %v", name, result.Pair.Archive)
		}
		if !check.CheckStore(s.org, s.archive).OK() {
			t.Fatalf("%s: merged library invalid", name)
		}
	}
	for name, run := range map[string]struct{ local, remote string }{
		"local edits, remote deletes": {edited, removed},
		"local deletes, remote edits": {removed, edited},
	} {
		if result, _ := sync(run.local, nil, syncTestPair(run.remote)); result.Status == MutationOK || result.Status == MutationNoChange {
			t.Fatalf("%s: an edit with a reorder lost to a delete: %+v", name, result)
		}
	}
}
