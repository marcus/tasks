package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

func init() { verifyParseCache = true }

const cacheLive = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"Buy nuts","checklist":[{"title":"Brazil","done":false}]}
{"type":"task","id":"aaaa0003","parent":"aaaa0001","state":"DONE","title":"Old","closed":"2026-01-02","zz_future":1}
`

func cacheStore(t *testing.T, live string) (*Store, string) {
	t.Helper()
	resetParseCache()
	t.Cleanup(resetParseCache)
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.jsonl")
	if err := os.WriteFile(path, []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	return New(path, filepath.Join(dir, "archive.jsonl")), path
}

func itemByID(t *testing.T, snapshot *Snapshot, id string) Item {
	t.Helper()
	for _, item := range snapshot.Items() {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("no item %s", id)
	return Item{}
}

func checkedRead(t *testing.T, s *Store) CheckedRead {
	t.Helper()
	read, err := s.CheckedReadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// A warm read answers exactly what a cold read of the same bytes answers.
func TestParseCacheWarmReadMatchesCold(t *testing.T) {
	s, _ := cacheStore(t, cacheLive)
	cold := checkedRead(t, s)
	warm := checkedRead(t, s)
	if len(parseCache.entries) != 1 {
		t.Fatalf("entries = %d", len(parseCache.entries))
	}
	if !reflect.DeepEqual(cold.Snapshot.Resources(), warm.Snapshot.Resources()) || cold.StoreRevision != warm.StoreRevision {
		t.Fatalf("warm read differs:\n%v\n%v", cold.Snapshot.Resources(), warm.Snapshot.Resources())
	}
	if !reflect.DeepEqual(cold.Snapshot.Items(), warm.Snapshot.Items()) {
		t.Fatal("warm items differ")
	}
}

// Another writer's bytes are always seen, including a same-size rewrite that
// an mtime and size key would miss.
func TestParseCacheSeesSameSizeRewrite(t *testing.T) {
	s, path := cacheStore(t, cacheLive)
	before := checkedRead(t, s)
	edited := strings.Replace(cacheLive, `"done":false`, `"done":true `, 1)
	if len(edited) != len(cacheLive) {
		t.Fatal("fixture edit changed the size")
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	after := checkedRead(t, s)
	if before.StoreRevision == after.StoreRevision {
		t.Fatal("store revision did not change")
	}
	item := itemByID(t, after.Snapshot, "aaaa0002")
	if !strings.Contains(string(item.Checklist), `"done":true`) {
		t.Fatalf("checklist not reread: %s", item.Checklist)
	}
}

// A caller that edits the records it was given, values included, cannot
// change what the next read sees.
func TestParseCacheHandsOutDetachedRecords(t *testing.T) {
	s, path := cacheStore(t, cacheLive)
	checkedRead(t, s)
	options := s.checkOptions()
	first, err := captureReadSource(path, false, true, options)
	if err != nil || first.cached == nil {
		t.Fatalf("expected a hit: %v", err)
	}
	for index := range first.records {
		for at := range first.records[index].Fields {
			value := first.records[index].Fields[at].Value
			for b := range value {
				value[b] = 'x'
			}
			first.records[index].Fields[at].Key = "mangled"
		}
		first.records[index].Fields = append(first.records[index].Fields, record.Field{Key: "extra"})
	}
	if len(first.check.Warnings) == 0 {
		t.Fatal("the fixture should carry a warning")
	}
	first.check.Warnings[0].Message = "mangled"
	second, err := captureReadSource(path, false, true, options)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second.records, record.Parse([]byte(cacheLive)).Records) {
		t.Fatal("an edit to handed-out records reached the cache")
	}
	if second.check.Warnings[0].Message == "mangled" {
		t.Fatal("an edit to a handed-out check result reached the cache")
	}
}

// Only a clean checked parse is kept: invalid bytes are parsed and reported
// afresh every time, with the same diagnostics.
func TestParseCacheKeepsOnlyCleanCheckedReads(t *testing.T) {
	s, path := cacheStore(t, cacheLive+"{not json\n")
	first := checkedRead(t, s)
	second := checkedRead(t, s)
	if first.Status != StatusStoreInvalid || !reflect.DeepEqual(first.Errors, second.Errors) {
		t.Fatalf("diagnostics changed: %v / %v", first.Errors, second.Errors)
	}
	if len(parseCache.entries) != 0 {
		t.Fatal("an invalid file was cached")
	}
	resetParseCache()
	if err := os.WriteFile(path, []byte(cacheLive), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadSnapshot(false); err != nil {
		t.Fatal(err)
	}
	if len(parseCache.entries) != 0 {
		t.Fatal("an unchecked read seeded the cache")
	}
}

// A checked read under another delegation vocabulary does not reuse a check
// result taken under this one.
func TestParseCacheKeysTheCheckVocabulary(t *testing.T) {
	_, path := cacheStore(t, cacheLive)
	raw := []byte(cacheLive)
	builtin := check.Options{}
	custom := check.Options{Modes: record.ModeSet{"draft"}}
	if _, err := captureReadSource(path, false, true, builtin); err != nil {
		t.Fatal(err)
	}
	if lookupParse(path, raw, custom, true) != nil {
		t.Fatal("a checked read reused another vocabulary's check")
	}
	if lookupParse(path, raw, custom, false) == nil {
		t.Fatal("an unchecked read should reuse the records")
	}
	if lookupParse(path, raw, builtin, true) == nil {
		t.Fatal("the same vocabulary should hit")
	}
}

func TestParseCacheEntriesExpireAndStayBounded(t *testing.T) {
	_, path := cacheStore(t, cacheLive)
	now := time.Now()
	parseCache.now = func() time.Time { return now }
	t.Cleanup(func() { parseCache.now = nil })
	if _, err := captureReadSource(path, false, true, check.Options{}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(parseCacheLifetime + time.Second)
	if lookupParse(path, []byte(cacheLive), check.Options{}, true) != nil {
		t.Fatal("an expired entry was used")
	}
	dir := t.TempDir()
	for index := 0; index < parseCacheEntries+3; index++ {
		other := filepath.Join(dir, strings.Repeat("f", index+1)+".jsonl")
		if err := os.WriteFile(other, []byte(cacheLive), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := captureReadSource(other, false, true, check.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(parseCache.entries) != parseCacheEntries {
		t.Fatalf("entries = %d", len(parseCache.entries))
	}
}

// A write seeds the cache with the bytes it wrote, and the next read of them
// is a hit that still reflects the write.
func TestParseCacheAfterWrite(t *testing.T) {
	resetParseCache()
	t.Cleanup(resetParseCache)
	s, root := writerFixture(t, cacheLive)
	path := filepath.Join(root, "tasks.jsonl")
	read := checkedRead(t, s)
	item := itemByID(t, read.Snapshot, "aaaa0002")
	result := s.ApplyChangeset(Changeset{ID: "aaaa0002", ExpectedRevision: read.Snapshot.RevisionFor(item),
		Changes: []Change{{FieldTitle, TextValue("Buy more nuts")}}, Today: "2026-12-15"})
	if result.Status != MutationOK {
		t.Fatalf("write: %+v", result)
	}
	raw, _ := os.ReadFile(path)
	if lookupParse(path, raw, s.checkOptions(), true) == nil {
		t.Fatal("the written bytes were not cached")
	}
	after := checkedRead(t, s)
	if got := itemByID(t, after.Snapshot, "aaaa0002"); got.Title != "Buy more nuts" {
		t.Fatalf("title = %q", got.Title)
	}
}

// Concurrent readers share one entry and its revisions safely.
func TestParseCacheConcurrentReaders(t *testing.T) {
	s, _ := cacheStore(t, cacheLive)
	want := checkedRead(t, s).Snapshot.Resources()
	resetParseCache()
	var group sync.WaitGroup
	for index := 0; index < 8; index++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for round := 0; round < 20; round++ {
				read, err := s.CheckedReadSnapshot()
				if err != nil || !reflect.DeepEqual(read.Snapshot.Resources(), want) {
					t.Error("concurrent read differs")
					return
				}
			}
		}()
	}
	group.Wait()
}
