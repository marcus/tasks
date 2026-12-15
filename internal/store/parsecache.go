package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// The parse cache keeps the last clean, checked parse of each store file so a
// long-lived engine (Daymark's embedded library, the stdio helper) does not
// reparse, recheck and rehash a large library on every request (daymark
// GH #43).
//
// Content is the key: every read still reads the whole file under the store
// lock and compares the exact bytes, so another writer can never be served a
// stale parse. Nothing trusts mtime, size or inode. Callers always receive a
// deep copy of the records, values included, so a caller that edits records
// in place (sync, restore, import) cannot change what a later read sees. Only
// a read that validated the bytes and found no errors seeds an entry; an
// unchecked read may use one but never creates one.
//
// Validation of zoned times consults the process's timezone rules, which do
// not change under a running process in practice; an entry still expires
// after parseCacheLifetime so a long-lived helper picks up new rules.
const (
	parseCacheEntries  = 4
	parseCacheLifetime = 10 * time.Minute
)

type parseCacheEntry struct {
	path    string
	modes   string
	raw     []byte
	records []record.Record
	check   check.Result
	created time.Time

	revisionsOnce sync.Once
	revisions     map[string]string
	revisionsErr  error
}

// taskRevisions is computed at most once per entry and shared read-only.
func (e *parseCacheEntry) taskRevisions() (map[string]string, error) {
	e.revisionsOnce.Do(func() {
		e.revisions, e.revisionsErr = taskRevisions(e.records)
	})
	return e.revisions, e.revisionsErr
}

// verifyParseCache makes every hit prove that the entry still equals a fresh
// parse of its bytes. The store's tests turn it on, so every write path the
// suite exercises also shows that no caller edited cached records.
var verifyParseCache bool

var parseCache struct {
	sync.Mutex
	entries []*parseCacheEntry // most recently used first
	now     func() time.Time
}

func parseCacheNow() time.Time {
	if parseCache.now != nil {
		return parseCache.now()
	}
	return time.Now()
}

// modesKey identifies a check vocabulary by what it accepts and how it quotes
// itself; nil is the built-in set.
func modesKey(options check.Options) string {
	if options.Modes == nil {
		return "builtin"
	}
	return fmt.Sprintf("%T\x1f%s\x1f%s", options.Modes, strings.Join(options.Modes.Modes(), "\x1e"), options.Modes.Quoted())
}

// lookupParse returns the entry for exactly these bytes, or nil. A checked
// read needs the entry's vocabulary to match its own, because the check
// result depends on it; the records alone do not.
func lookupParse(path string, raw []byte, options check.Options, checked bool) *parseCacheEntry {
	modes := modesKey(options)
	parseCache.Lock()
	defer parseCache.Unlock()
	now := parseCacheNow()
	for index, entry := range parseCache.entries {
		if entry.path != path {
			continue
		}
		if (checked && entry.modes != modes) || now.Sub(entry.created) > parseCacheLifetime || !bytes.Equal(entry.raw, raw) {
			return nil
		}
		if verifyParseCache && !reflect.DeepEqual(entry.records, record.Parse(entry.raw).Records) {
			panic("parse cache: cached records differ from a fresh parse of " + path)
		}
		copy(parseCache.entries[1:index+1], parseCache.entries[:index])
		parseCache.entries[0] = entry
		return entry
	}
	return nil
}

// storeParse records a clean checked parse of raw. The entry owns private
// copies of the bytes and records, never the caller's.
func storeParse(path string, raw []byte, records []record.Record, result check.Result, options check.Options) *parseCacheEntry {
	if !result.OK() {
		return nil
	}
	entry := &parseCacheEntry{
		path: path, modes: modesKey(options),
		raw:     append([]byte{}, raw...),
		records: deepCloneRecords(records),
		check:   copyCheckResult(result),
		created: parseCacheNow(),
	}
	parseCache.Lock()
	defer parseCache.Unlock()
	kept := []*parseCacheEntry{entry}
	for _, other := range parseCache.entries {
		if other.path != path && len(kept) < parseCacheEntries {
			kept = append(kept, other)
		}
	}
	parseCache.entries = kept
	return entry
}

// parsedRecords is record.Parse(raw).Records for bytes read from path,
// answered from the cache when it holds exactly these bytes.
func parsedRecords(path string, raw []byte) []record.Record {
	if entry := lookupParse(path, raw, check.Options{}, false); entry != nil {
		return deepCloneRecords(entry.records)
	}
	return record.Parse(raw).Records
}

// resetParseCache empties the cache; tests use it to compare cold and warm
// reads.
func resetParseCache() {
	parseCache.Lock()
	parseCache.entries = nil
	parseCache.Unlock()
}

// deepCloneRecords copies records, their field slices and every value's bytes
// (into one shared backing array), so neither side can see the other's edits.
func deepCloneRecords(records []record.Record) []record.Record {
	if records == nil {
		return nil
	}
	size := 0
	for _, parsed := range records {
		for _, field := range parsed.Fields {
			size += len(field.Value)
		}
	}
	arena := make([]byte, 0, size)
	out := make([]record.Record, len(records))
	for index, parsed := range records {
		fields := make([]record.Field, len(parsed.Fields))
		for at, field := range parsed.Fields {
			fields[at].Key = field.Key
			if field.Value != nil {
				start := len(arena)
				arena = append(arena, field.Value...)
				fields[at].Value = json.RawMessage(arena[start:len(arena):len(arena)])
			}
		}
		out[index] = record.Record{Fields: fields, Line: parsed.Line}
	}
	return out
}

func copyCheckResult(result check.Result) check.Result {
	out := check.Result{}
	if result.Errors != nil {
		out.Errors = append([]check.Entry{}, result.Errors...)
	}
	if result.Warnings != nil {
		out.Warnings = append([]check.Entry{}, result.Warnings...)
	}
	return out
}
