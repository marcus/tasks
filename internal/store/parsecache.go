package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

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

	// lines locates every record's line in raw; nil when the bytes do not
	// map one line to one record (then nothing below is reused).
	lines *lineTable

	revisionsOnce sync.Once
	revisions     map[string]string
	revisionsErr  error
	// revisionMemo maps a task's revision key (see taskRevisionsKeyed) to its
	// token once revisions are computed; the next entry for this path reuses
	// it. priorRevisions is the previous entry's memo, dropped once used.
	revisionMemo   atomic.Pointer[map[string]string]
	priorRevisions map[string]string

	// canonical[i] caches whether record i's line is exactly what
	// record.DumpRecord writes for it: 0 unknown, 1 yes, 2 no. It is a pure
	// function of the line's bytes.
	canonical []atomic.Int32

	itemsMu sync.Mutex
	items   map[Source]entryItems
	// priorItems is what the previous entry for the path had built, with
	// inherited mapping this entry's records to its records; both are
	// dropped once this entry has built its own.
	priorItems map[Source]entryItems
	inherited  []int
}

// entryItems is an entry's tasks read as one source, and for every record the
// index of its item (-1 for a record that is not a task).
type entryItems struct {
	items    []Item
	byRecord []int32
}

// taskRevisions is computed at most once per entry and shared read-only.
func (e *parseCacheEntry) taskRevisions() (map[string]string, error) {
	e.revisionsOnce.Do(func() {
		var subtree func(start, end int) []byte
		if e.lines != nil {
			subtree = e.lines.span
		}
		var memo map[string]string
		e.revisions, memo, e.revisionsErr = taskRevisionsKeyed(e.records, subtree, e.priorRevisions)
		e.priorRevisions = nil
		if e.revisionsErr == nil && memo != nil {
			e.revisionMemo.Store(&memo)
		}
		if verifyParseCache && e.revisionsErr == nil {
			fresh, err := taskRevisions(e.records)
			if err != nil || !reflect.DeepEqual(fresh, e.revisions) {
				panic("parse cache: reused revisions differ from a fresh computation for " + e.path)
			}
		}
	})
	return e.revisions, e.revisionsErr
}

// itemsFor is the entry's items read as source, built once and shared
// read-only: a Snapshot hands out copies only.
func (e *parseCacheEntry) itemsFor(source Source) []Item {
	e.itemsMu.Lock()
	defer e.itemsMu.Unlock()
	if built, ok := e.items[source]; ok {
		return built.items
	}
	if e.items == nil {
		e.items = map[Source]entryItems{}
	}
	built := buildEntryItems(e.records, source, e.inherited, e.priorItems[source])
	if verifyParseCache && !reflect.DeepEqual(built.items, buildItems(e.records, source)) {
		panic("parse cache: inherited items differ from a fresh build for " + e.path)
	}
	e.items[source] = built
	delete(e.priorItems, source)
	return built.items
}

// buildEntryItems is buildItems, taking the item of every record that came
// unchanged from the previous entry (an Item is a pure function of the
// record's fields, its line and the source). The raw members are re-sliced
// from this entry's own record so no item keeps an older entry's bytes alive.
func buildEntryItems(records []record.Record, source Source, inherited []int, prior entryItems) entryItems {
	built := entryItems{items: make([]Item, 0, len(prior.items)+16), byRecord: make([]int32, len(records))}
	reuse := prior.byRecord != nil && len(inherited) == len(records)
	for index, parsed := range records {
		built.byRecord[index] = -1
		if reuse && inherited[index] >= 0 {
			// The same line was or was not a task before.
			at := prior.byRecord[inherited[index]]
			if at < 0 {
				continue
			}
			built.byRecord[index] = int32(len(built.items))
			item := prior.items[at]
			item.Line = parsed.Line
			item.ScheduledTime = fieldRaw(parsed, "scheduled_time")
			item.DeadlineTime = fieldRaw(parsed, "deadline_time")
			item.Delegation = fieldRaw(parsed, record.DelegationField)
			item.Flow = fieldRaw(parsed, "flow")
			item.FlowOrigin = fieldRaw(parsed, "flow_origin")
			item.WeatherHold = fieldRaw(parsed, "weather_hold")
			built.items = append(built.items, item)
			continue
		}
		if stringField(parsed, "type") != "task" {
			continue
		}
		built.byRecord[index] = int32(len(built.items))
		built.items = append(built.items, buildItem(parsed, source))
	}
	return built
}

// canonicalLine reports whether record index's line is byte for byte what
// record.DumpRecord writes for that record.
func (e *parseCacheEntry) canonicalLine(index int) bool {
	switch e.canonical[index].Load() {
	case 1:
		return true
	case 2:
		return false
	}
	text, err := record.DumpRecord(e.records[index])
	verdict := int32(2)
	if err == nil && text == string(e.lines.line(index)) {
		verdict = 1
	}
	e.canonical[index].Store(verdict)
	return verdict == 1
}

// lineTable locates each record's line in the entry's bytes. It exists only
// for bytes where record i is line i+1 (true of every clean parse, which has
// no blank or rejected lines).
type lineTable struct {
	raw []byte
	// start[i] is the offset of line i; start[len(records)] is len(raw).
	start []int
	// end[i] is the end of line i's content: before its newline and before
	// the one trailing CR Parse removes.
	end []int
	// byText maps a line's content to a record index. Keys alias raw, which
	// the entry never changes.
	byText map[string]int
}

func newLineTable(raw []byte, records []record.Record) *lineTable {
	body := 0
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		body = 3
	}
	table := &lineTable{raw: raw, start: make([]int, 0, len(records)+1), end: make([]int, 0, len(records)),
		byText: make(map[string]int, len(records))}
	for at := body; at < len(raw); {
		next := bytes.IndexByte(raw[at:], '\n')
		stop := len(raw)
		if next >= 0 {
			stop = at + next
		}
		content := stop
		if content > at && raw[content-1] == '\r' {
			content--
		}
		table.start = append(table.start, at)
		table.end = append(table.end, content)
		at = stop + 1
	}
	if len(table.start) != len(records) {
		return nil
	}
	for index, parsed := range records {
		if parsed.Line != index+1 {
			return nil
		}
		table.byText[unsafe.String(unsafe.SliceData(raw[table.start[index]:]), table.end[index]-table.start[index])] = index
	}
	table.start = append(table.start, len(raw))
	return table
}

func (t *lineTable) line(index int) []byte { return t.raw[t.start[index]:t.end[index]] }

// span is the exact bytes of lines [start, end).
func (t *lineTable) span(start, end int) []byte { return t.raw[t.start[start]:t.start[end]] }

// latestParse is the cached entry for path whatever its bytes, vocabulary or
// age, or nil. Only work that is a pure function of bytes (parsed fields,
// revisions, canonical lines) may be taken from it.
func latestParse(path string) *parseCacheEntry {
	parseCache.Lock()
	defer parseCache.Unlock()
	for _, entry := range parseCache.entries {
		if entry.path == path {
			return entry
		}
	}
	return nil
}

// parseAfter parses raw, reusing the fields of every line prior already
// parsed. inherited[i] is the prior record index line i+1 came from, or -1.
// The caller owns every record.
func parseAfter(raw []byte, prior *parseCacheEntry) (record.Result, []int) {
	return parseAfterSharing(raw, prior, false)
}

// parseAfterSharing is parseAfter; with shared, reused records keep prior's
// own fields, for a caller that never writes them.
func parseAfterSharing(raw []byte, prior *parseCacheEntry, shared bool) (record.Result, []int) {
	if prior == nil || prior.lines == nil {
		return record.Parse(raw), nil
	}
	inherited := []int{}
	result := record.ParseReusing(raw, func(line []byte, lineNo int) ([]record.Field, bool) {
		for len(inherited) < lineNo {
			inherited = append(inherited, -1)
		}
		index, ok := prior.lines.byText[string(line)]
		if !ok {
			return nil, false
		}
		inherited[lineNo-1] = index
		if shared {
			fields := prior.records[index].Fields
			return fields[:len(fields):len(fields)], true
		}
		return cloneFields(prior.records[index].Fields), true
	})
	return result, inherited
}

func cloneFields(fields []record.Field) []record.Field {
	size := 0
	for _, field := range fields {
		size += len(field.Value)
	}
	arena := make([]byte, 0, size)
	out := make([]record.Field, len(fields))
	for at, field := range fields {
		out[at].Key = field.Key
		if field.Value != nil {
			start := len(arena)
			arena = append(arena, field.Value...)
			out[at].Value = json.RawMessage(arena[start:len(arena):len(arena)])
		}
	}
	return out
}

// dumpReusing is record.Dump(records), except that a record whose fields are
// byte-identical to the entry's record on the same line, where that line is
// verified canonical, is written as the line itself. Both spellings are the
// same bytes by construction; verify mode proves it on every call.
func dumpReusing(records []record.Record, entry *parseCacheEntry) (string, error) {
	if entry == nil || entry.lines == nil || len(records) == 0 {
		return record.Dump(records)
	}
	var out strings.Builder
	out.Grow(len(entry.raw) + 1024)
	for _, parsed := range records {
		if index := parsed.Line - 1; index >= 0 && index < len(entry.records) &&
			sameFields(parsed, entry.records[index]) && entry.canonicalLine(index) {
			out.Write(entry.lines.line(index))
			out.WriteByte('\n')
			continue
		}
		line, err := record.DumpRecord(parsed)
		if err != nil {
			return "", err
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	text := out.String()
	if verifyParseCache {
		if plain, err := record.Dump(records); err != nil || plain != text {
			panic("parse cache: a reusing dump differs from record.Dump")
		}
	}
	return text, nil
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
//
// prior and inherited (from parseAfter) let the new entry start from what the
// previous entry for the path already knew about identical lines.
func storeParse(path string, raw []byte, records []record.Record, result check.Result, options check.Options,
	prior *parseCacheEntry, inherited []int) *parseCacheEntry {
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
	entry.lines = newLineTable(entry.raw, entry.records)
	if entry.lines != nil {
		entry.canonical = make([]atomic.Int32, len(entry.records))
		if prior != nil && prior.lines != nil && len(inherited) == len(entry.records) {
			for index, from := range inherited {
				if from >= 0 {
					entry.canonical[index].Store(prior.canonical[from].Load())
				}
			}
			if memo := prior.revisionMemo.Load(); memo != nil {
				entry.priorRevisions = *memo
			}
			entry.inherited = inherited
			prior.itemsMu.Lock()
			for source, built := range prior.items {
				if entry.priorItems == nil {
					entry.priorItems = map[Source]entryItems{}
				}
				entry.priorItems[source] = built
			}
			prior.itemsMu.Unlock()
		}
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
	parsed, _ := parseAfter(raw, latestParse(path))
	return parsed.Records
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
