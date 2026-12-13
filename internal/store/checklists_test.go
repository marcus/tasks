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
	if !strings.Contains(migrated, `{"type":"meta","version":2,"checklists":1}`) ||
		!strings.Contains(migrated, `"checklist":[{"title":"one","done":true},{"title":"two"}],"body":"Note"`) ||
		!strings.Contains(migrated, `"title":"Long","body":"- [ ] xxx`) {
		t.Fatalf("live after migration: %s", migrated)
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("migrated library invalid")
	}
	// Once migrated, a literal "- [ ]" in a note stays text.
	if again := s.MigrateChecklists(); again.Status != MutationNoChange {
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
