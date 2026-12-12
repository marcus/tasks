package store

import (
	"os"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/atomic"
	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
)

const syncHead = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
`
const syncA = `{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A"}
`
const syncB = `{"type":"task","id":"aaaa0003","parent":"aaaa0001","state":"TODO","title":"B"}
`
const syncC = `{"type":"task","id":"aaaa0004","parent":"aaaa0001","state":"TODO","title":"C"}
`

func syncTestPair(live string, archive ...string) SyncPair {
	snap := journal.Snapshot{Org: &live}
	if len(archive) > 0 {
		snap.Archive = &archive[0]
	}
	return syncPairFrom(snap)
}

func TestSyncIndependentEditsAndAdditions(t *testing.T) {
	base := syncTestPair(syncHead + syncA)
	local := strings.Replace(syncHead+syncA+syncB, `"title":"A"`, `"title":"Renamed"`, 1)
	remote := syncTestPair(strings.Replace(syncHead+syncA+syncC, `"title":"A"`, `"title":"A","body":"Notes"`, 1))
	s, _ := writerFixture(t, local)
	start := s.SyncLibrary(nil)
	if start.Status != MutationNoChange || start.Pair.Live != local || start.Pair.Archive != nil {
		t.Fatal("bad export")
	}
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	if result.Status != MutationOK || result.Pair.Live != readStore(t, s) {
		t.Fatalf("merge failed: %+v", result)
	}
	for _, want := range []string{`"title":"Renamed"`, `"body":"Notes"`, `"title":"B"`, `"title":"C"`} {
		if strings.Count(result.Pair.Live, want) != 1 {
			t.Fatalf("missing or repeated %s in %s", want, result.Pair.Live)
		}
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("merged library invalid")
	}
	stale := s.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	if stale.Status != MutationStale || readStore(t, s) != result.Pair.Live {
		t.Fatal("stale local revision changed state")
	}
	again := s.SyncLibrary(&SyncMerge{ExpectedRevision: result.Pair.Revision, Base: &remote, Remote: result.Pair})
	if again.Status != MutationNoChange {
		t.Fatal("retry did not converge")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || readStore(t, s) != local {
		t.Fatal("undo failed")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || readStore(t, s) != result.Pair.Live {
		t.Fatal("redo failed")
	}
}

func TestSyncFirstLinkAndConcurrentProjectHeadings(t *testing.T) {
	otherHead := strings.ReplaceAll(syncHead, "aaaa0001", "dddd0001")
	localProjects := `{"type":"section","id":"bbbb0001","title":"Projects"}
{"type":"section","id":"bbbb0002","parent":"bbbb0001","title":"Work"}
`
	remoteProjects := `{"type":"section","id":"cccc0001","title":"Projects"}
{"type":"section","id":"cccc0002","parent":"cccc0001","title":"Personal"}
`
	s, _ := writerFixture(t, syncHead+syncA+localProjects)
	remote := syncTestPair(otherHead + strings.ReplaceAll(syncB, "aaaa0001", "dddd0001") + remoteProjects)
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: s.SyncLibrary(nil).Pair.Revision, Remote: remote})
	if result.Status != MutationOK || strings.Count(result.Pair.Live, `"title":"Inbox"`) != 1 || strings.Count(result.Pair.Live, `"title":"Projects"`) != 1 ||
		strings.Count(result.Pair.Live, `"parent":"dddd0001"`) != 2 || strings.Count(result.Pair.Live, `"parent":"cccc0001"`) != 2 {
		t.Fatalf("starter heading normalization: %+v", result)
	}
}

func TestSyncRefusesAmbiguityWithoutChangingEitherFile(t *testing.T) {
	baseText := syncHead + syncA + syncB + syncC
	base := syncTestPair(baseText)
	rename := func(text string) string { return strings.Replace(baseText, `"title":"A"`, `"title":"`+text+`"`, 1) }
	withTag := func(tag string) string {
		return strings.Replace(baseText, `"title":"A"`, `"title":"A","tags":["`+tag+`"]`, 1)
	}
	moved := syncTestPair(syncHead+syncB+syncC, `{"type":"meta","version":2}
{"type":"task","id":"aaaa0002","state":"DONE","title":"A","archived":"2026-06-02","archived_parent":"aaaa0001","closed":"2026-06-01"}
`)
	for _, tc := range []struct {
		name, local string
		remote      SyncPair
		status      MutationStatus
	}{
		{"two renames", rename("Local"), syncTestPair(rename("Remote")), MutationConflict},
		{"two tag replacements", withTag("work"), syncTestPair(withTag("home")), MutationConflict},
		{"delete against edit", syncHead + syncB + syncC, syncTestPair(rename("Remote")), MutationConflict},
		{"archive against delete", syncHead + syncB + syncC, moved, MutationConflict},
		{"archive against edit", rename("Local"), moved, MutationConflict},
		{"different moves", syncHead + syncB + syncC + syncA, syncTestPair(syncHead + syncA + syncC + syncB), MutationConflict},
		{"bad tree", baseText, syncTestPair(strings.Replace(syncHead+syncA, `"parent":"aaaa0001"`, `"parent":"badbadba"`, 1)), MutationInvalid},
		{"duplicate across files", baseText, syncTestPair(baseText, baseText), MutationInvalid},
		{"duplicate id", baseText, syncTestPair(baseText + syncA), MutationInvalid},
		{"wrong digest", baseText, SyncPair{Live: baseText, Revision: "stale"}, MutationInvalid},
		{"wrong archive digest", baseText, SyncPair{Live: baseText, Revision: moved.Revision}, MutationInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := writerFixture(t, tc.local)
			before := s.FileSnapshot()
			got := s.SyncLibrary(&SyncMerge{ExpectedRevision: revisionOfSnapshot(before), Base: &base, Remote: tc.remote})
			if got.Status != tc.status || !sameSnapshot(before, s.FileSnapshot()) || s.PeekHistory().Undo != nil {
				t.Fatalf("expected %s and no edit, got %+v", tc.status, got)
			}
		})
	}
}

func TestSyncDeletionReorderAndPairedArchive(t *testing.T) {
	base := syncTestPair(syncHead + syncA + syncB + syncC)
	local := strings.Replace(base.Live, `"title":"A"`, `"title":"Edited A"`, 1)
	s, _ := writerFixture(t, local)
	remote := syncTestPair(syncHead + syncC + syncA)
	got := s.SyncLibrary(&SyncMerge{ExpectedRevision: s.SyncLibrary(nil).Pair.Revision, Base: &base, Remote: remote})
	if got.Status != MutationOK || strings.Contains(got.Pair.Live, "aaaa0003") || strings.Index(got.Pair.Live, "aaaa0004") > strings.Index(got.Pair.Live, "aaaa0002") || !strings.Contains(got.Pair.Live, "Edited A") {
		t.Fatalf("lost a delete, reorder or edit: %+v", got)
	}

	s, _ = writerFixture(t, base.Live)
	archived := syncTestPair(syncHead+syncB+syncC, `{"type":"meta","version":2}
{"type":"task","id":"aaaa0002","state":"DONE","title":"A","archived":"2026-06-02","archived_parent":"aaaa0001","closed":"2026-06-01"}
`)
	reset := atomic.SetWriteHook(func(path, text string) error {
		if path == s.org {
			return os.ErrPermission
		}
		return atomic.WriteDirect(path, text)
	})
	failed := s.SyncLibrary(&SyncMerge{ExpectedRevision: base.Revision, Base: &base, Remote: archived})
	reset()
	if failed.Status != MutationUnavailable || s.SyncLibrary(nil).Pair.Revision != base.Revision {
		t.Fatal("partial transfer failed to restore the pair")
	}
	applied := s.SyncLibrary(&SyncMerge{ExpectedRevision: base.Revision, Base: &base, Remote: archived})
	if applied.Status != MutationOK || applied.Pair.Revision != archived.Revision {
		t.Fatalf("archive move failed: %+v", applied)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || s.SyncLibrary(nil).Pair.Revision != base.Revision {
		t.Fatal("undo failed to restore absence of archive")
	}
}

func TestSyncIndependentInsertionsBeforeSameAnchor(t *testing.T) {
	base := syncTestPair(syncHead + syncA)
	s, _ := writerFixture(t, syncHead+syncB+syncA)
	remote := syncTestPair(syncHead + syncC + syncA)
	applied := s.SyncLibrary(&SyncMerge{ExpectedRevision: s.SyncLibrary(nil).Pair.Revision, Base: &base, Remote: remote})
	if applied.Status != MutationOK || applied.Pair.Live != syncHead+syncC+syncB+syncA {
		t.Fatalf("lost an anchor: %+v", applied)
	}
}

func TestSyncRefusesDeleteAgainstOrderOnlyMove(t *testing.T) {
	base := syncTestPair(syncHead + syncA + syncB + syncC)
	s, _ := writerFixture(t, syncHead+syncB+syncC)
	local := s.SyncLibrary(nil).Pair
	remote := syncTestPair(syncHead + syncB + syncA + syncC)
	result := s.SyncLibrary(&SyncMerge{ExpectedRevision: local.Revision, Base: &base, Remote: remote})
	if result.Status != MutationConflict || readStore(t, s) != local.Live {
		t.Fatalf("delete masked order edit: %+v", result)
	}
}

func TestSyncRollsBackWhenJournalCannotRecord(t *testing.T) {
	s, _ := writerFixture(t, syncHead+syncA)
	local := s.SyncLibrary(nil).Pair
	remote := syncTestPair(syncHead + syncA + syncB)
	reset := atomic.SetWriteHook(func(path, text string) error {
		if strings.HasSuffix(path, "/journal/index.json") {
			return os.ErrPermission
		}
		return atomic.WriteDirect(path, text)
	})
	defer reset()
	res := s.SyncLibrary(&SyncMerge{ExpectedRevision: local.Revision, Base: &local, Remote: remote})
	if res.Status != MutationUnavailable || readStore(t, s) != local.Live {
		t.Fatal("installed remote data without recoverable history")
	}
}

func TestSyncPreservesStarterHeadingNotes(t *testing.T) {
	s, _ := writerFixture(t, syncHead+syncA)
	local := s.SyncLibrary(nil).Pair
	rich := strings.Replace(syncHead+syncB, `"title":"Inbox"`, `"title":"Inbox","body":"Notes"`, 1)
	merged := s.SyncLibrary(&SyncMerge{ExpectedRevision: local.Revision, Remote: syncTestPair(rich)})
	if merged.Status != MutationOK || !strings.Contains(merged.Pair.Live, `"body":"Notes"`) || strings.Count(merged.Pair.Live, `"type":"task"`) != 2 {
		t.Fatalf("starter notes lost: %+v", merged)
	}
}
