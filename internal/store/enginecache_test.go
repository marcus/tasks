package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/record"
)

// validFixtureStores is every valid fixture's live file.
func validFixtureStores(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob("../../testdata/fixtures/valid/*/store/tasks.jsonl")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	return paths
}

// copyFixture copies one fixture store into a temporary directory, so no test
// takes a lock or writes beside testdata.
func copyFixture(t *testing.T, live string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"tasks.jsonl", "archive.jsonl"} {
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(live), name))
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "tasks.jsonl"), filepath.Join(dir, "archive.jsonl")
}

// One task's revision computed from its own parent's sibling list equals the
// one computed from the whole sibling index, for every task in every fixture.
func TestSiblingIDsForMatchesWholeIndex(t *testing.T) {
	for _, live := range validFixtureStores(t) {
		raw, _ := os.ReadFile(live)
		records := record.Parse(raw).Records
		whole := siblingIDsByParent(records)
		for index, parsed := range records {
			if parsed.String("type") != "task" {
				continue
			}
			want, wantErr := taskRevision(records, index, whole)
			got, gotErr := taskRevision(records, index, siblingIDsFor(records, index))
			if want != got || (wantErr == nil) != (gotErr == nil) {
				t.Fatalf("%s line %d: %s (%v) vs %s (%v)", live, parsed.Line, want, wantErr, got, gotErr)
			}
		}
	}
}

// Parsing with a memo of an earlier parse gives exactly what a plain parse
// gives, for valid, malformed and adversarial stores alike, including the
// BOM, CRLF and blank-line cases.
func TestParseReusingMatchesParse(t *testing.T) {
	paths, _ := filepath.Glob("../../testdata/fixtures/*/*/store/tasks.jsonl")
	inputs := [][]byte{
		[]byte("\xef\xbb\xbf{\"type\":\"meta\",\"version\":2}\r\n{\"type\":\"section\",\"id\":\"aaaa0001\",\"title\":\"A\"}\r\n"),
		[]byte("{\"type\":\"meta\",\"version\":2}\n\n{\"type\":\"section\",\"id\":\"aaaa0001\",\"title\":\"A\"}"),
		[]byte("{\"type\":\"meta\",\"version\":2}\n\xef\xbb\xbf{\"type\":\"meta\",\"version\":2}\n"),
	}
	for _, path := range paths {
		raw, _ := os.ReadFile(path)
		inputs = append(inputs, raw)
	}
	for _, earlier := range inputs {
		parsed := record.Parse(earlier)
		if len(parsed.Errors) > 0 {
			continue
		}
		prior := &parseCacheEntry{raw: earlier, records: parsed.Records}
		prior.lines = newLineTable(prior.raw, prior.records)
		for _, input := range inputs {
			got, _ := parseAfter(input, prior)
			if want := record.Parse(input); !reflect.DeepEqual(want, got) {
				t.Fatalf("parse with memo differs for %q", input)
			}
		}
	}
}

// A write through the cache, a move and a reorder included, leaves every
// token exactly what a cold read computes; verify mode also checks every
// reused item, revision and dump along the way.
func TestIncrementalEntriesMatchColdReads(t *testing.T) {
	for _, name := range []string{"small-gtd", "deep-nesting", "full-field-matrix", "project-rollup-edges"} {
		live, archive := copyFixture(t, "../../testdata/fixtures/valid/"+name+"/store/tasks.jsonl")
		resetParseCache()
		s := NewWriter(live, archive, Options{JournalDir: filepath.Join(t.TempDir(), "journal"), Now: time.Now})
		first := checkedRead(t, s)
		if !first.OK() {
			t.Fatalf("%s: %v", name, first.Errors)
		}
		items := first.Snapshot.Items()
		written := 0
		for step := 0; step < 6 && len(items) > 1; step++ {
			target := items[(step*7)%len(items)]
			changes := []Change{{Field: FieldTitle, Value: TextValue("Edited " + target.ID)}}
			if step%3 == 2 {
				other := items[(step*5+1)%len(items)]
				changes = []Change{{Field: FieldLocation, Value: PlacementValue(other.Parent, other.ID)}}
			}
			if s.ApplyChangeset(Changeset{ID: target.ID, Changes: changes, Today: "2026-12-15"}).Status == MutationOK {
				written++
			}
			checkedRead(t, s)
		}
		if written < 3 {
			t.Fatalf("%s: only %d writes landed", name, written)
		}
		warm := checkedRead(t, s)
		resetParseCache()
		cold := checkedRead(t, s)
		if warm.StoreRevision != cold.StoreRevision || !reflect.DeepEqual(warm.Snapshot.Resources(), cold.Snapshot.Resources()) {
			t.Fatalf("%s: warm tokens differ from cold", name)
		}
		if !reflect.DeepEqual(warm.Snapshot.Items(), cold.Snapshot.Items()) {
			t.Fatalf("%s: warm items differ from cold", name)
		}
	}
}

// A dump reuses a line only when the line is exactly what DumpRecord writes;
// a valid but non-canonical line is dumped afresh.
func TestDumpReusingNeverReusesANonCanonicalLine(t *testing.T) {
	text := "{\"type\":\"meta\",\"version\":2}\n" +
		"{\"title\":\"Inbox\",\"type\":\"section\",\"id\":\"aaaa0001\"}\n" +
		"{\"type\":\"task\",\"id\":\"aaaa0002\",\"parent\":\"aaaa0001\",\"state\":\"TODO\",\"title\":\"x\",\"tags\":[]}\n" +
		"{\"type\":\"task\",\"id\":\"aaaa0003\",\"parent\":\"aaaa0001\",\"state\":\"TODO\",\"title\":\"y\"}\n"
	raw := []byte(text)
	parsed := record.Parse(raw)
	entry := &parseCacheEntry{raw: raw, records: parsed.Records}
	entry.lines = newLineTable(entry.raw, entry.records)
	entry.canonical = make([]atomic.Int32, len(entry.records))
	want, err := record.Dump(parsed.Records)
	if err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		got, err := dumpReusing(record.CloneAll(parsed.Records), entry)
		if err != nil || got != want {
			t.Fatalf("pass %d: reusing dump differs:\n%s\nwant\n%s", pass, got, want)
		}
	}
	if entry.canonicalLine(1) || entry.canonicalLine(2) || !entry.canonicalLine(3) {
		t.Fatal("canonical verdicts are wrong")
	}
}

// Copies a Snapshot hands out never share mutable bytes with the cache.
func TestSnapshotItemsAreDetached(t *testing.T) {
	s, _ := cacheStore(t, cacheLive)
	read := checkedRead(t, s)
	item := itemByID(t, read.Snapshot, "aaaa0002")
	if len(item.Checklist) == 0 {
		t.Fatal("fixture has no checklist")
	}
	for index := range item.Checklist {
		item.Checklist[index] = 'X'
	}
	again := itemByID(t, checkedRead(t, s).Snapshot, "aaaa0002")
	if bytes.Contains(again.Checklist, []byte("XXX")) {
		t.Fatal("a caller's write reached the cached checklist")
	}
}

// The store token memo keeps absent and empty apart and sees any change.
func TestStoreRevisionMemoIsKeyedByContent(t *testing.T) {
	live := []byte("{\"type\":\"meta\",\"version\":2}\n")
	tokens := map[string]bool{}
	for _, archive := range [][]byte{nil, {}, []byte("x"), nil, {}} {
		token := StoreRevisionForContents(live, archive)
		if token != storeRevisionDigest(live, archive) {
			t.Fatal("memoized token differs from the digest")
		}
		tokens[token] = true
	}
	if len(tokens) != 3 {
		t.Fatalf("absent, empty and present archives gave %d tokens", len(tokens))
	}
	changed := append([]byte{}, live...)
	changed[2] = 'T'
	if StoreRevisionForContents(changed, nil) == StoreRevisionForContents(live, nil) {
		t.Fatal("a changed byte kept the token")
	}
}

// A file that grows, shrinks or changes after the cache holds it is read in
// full; readMatching returns the file's own bytes in every case.
func TestReadMatchingReturnsTheFile(t *testing.T) {
	expected := bytes.Repeat([]byte("abcdefghij"), 100000)
	for _, content := range [][]byte{
		expected, expected[:len(expected)-1], append(append([]byte{}, expected...), 'z'), {},
		append(append([]byte{}, expected[:500000]...), bytes.Repeat([]byte("Q"), 500000)...),
	} {
		got, err := readMatching(bytes.NewReader(content), expected)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("len %d: got %d bytes (%v)", len(content), len(got), err)
		}
	}
}

// A checked read of a store whose live file another writer replaced between
// two reads answers the new bytes, through the incremental path too.
func TestExternalWriterIsSeenByIncrementalRead(t *testing.T) {
	s, path := cacheStore(t, cacheLive)
	checkedRead(t, s)
	edited := strings.Replace(cacheLive, `"title":"Old"`, `"title":"New"`, 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	read := checkedRead(t, s)
	if item := itemByID(t, read.Snapshot, "aaaa0003"); item.Title != "New" {
		t.Fatalf("title = %q", item.Title)
	}
	resetParseCache()
	cold := checkedRead(t, s)
	if !reflect.DeepEqual(cold.Snapshot.Resources(), read.Snapshot.Resources()) {
		t.Fatal("incremental tokens differ from cold")
	}
}

// failingReader returns its bytes and an error in one call, as io.Reader
// allows.
type failingReader struct {
	data []byte
	done bool
}

func (r *failingReader) Read(buffer []byte) (int, error) {
	if r.done {
		return 0, errReadFailed
	}
	r.done = true
	return copy(buffer, r.data), errReadFailed
}

var errReadFailed = os.ErrDeadlineExceeded

// A read error that arrives with differing bytes is reported, as io.ReadAll
// would report it.
func TestReadMatchingKeepsAReadError(t *testing.T) {
	if _, err := readMatching(&failingReader{data: []byte("other")}, []byte("expected")); err == nil {
		t.Fatal("the read error was dropped")
	}
	if _, err := readMatching(&failingReader{data: []byte("exp")}, []byte("expected")); err == nil {
		t.Fatal("the read error was dropped")
	}
}

// A revision memo key has a fixed size however deep the subtree under it.
func TestRevisionMemoKeysAreBounded(t *testing.T) {
	var text strings.Builder
	text.WriteString("{\"type\":\"meta\",\"version\":2}\n{\"type\":\"section\",\"id\":\"aaaa0000\",\"title\":\"S\"}\n")
	parent := "aaaa0000"
	for depth := 1; depth <= 40; depth++ {
		id := fmt.Sprintf("bbbb%04d", depth)
		fmt.Fprintf(&text, "{\"type\":\"task\",\"id\":%q,\"parent\":%q,\"state\":\"TODO\",\"title\":\"t\",\"body\":%q}\n",
			id, parent, strings.Repeat("x", 1000))
		parent = id
	}
	raw := []byte(text.String())
	records := record.Parse(raw).Records
	table := newLineTable(raw, records)
	_, memo, err := taskRevisionsKeyed(records, table.span, nil)
	if err != nil || len(memo) != 40 {
		t.Fatalf("memo %d (%v)", len(memo), err)
	}
	for key := range memo {
		if len(key) > 200 {
			t.Fatalf("a memo key holds %d bytes", len(key))
		}
	}
}
