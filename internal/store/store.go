// Package store owns the READ path over tasks.jsonl and archive.jsonl: the
// coherent snapshot, the API-grade checked read, and the revision tokens
// derived from the exact bytes that read captured.
//
// There is deliberately no write path here — no journal append, no atomic
// replace, no mutation. What there IS, and what a read-only package would not
// obviously need, is the lock: a read takes the same advisory sidecar lock a
// mutation does, so `.tasks.jsonl.lock` is a real observable effect of reading
// and the conformance corpus compares its presence and its mode. Reads take a
// shared lock; mutations take exclusive. Acquire waits briefly and then fails
// with the holder's pid rather than blocking forever.
package store

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/record"
)

// Status is the outcome of a checked read.
type Status string

const (
	// StatusOK means both files parsed and validated; a snapshot is present.
	StatusOK Status = "ok"
	// StatusUnsupportedSchema means a file declares a schema version this
	// binary cannot read. Its records are never interpreted: reading v1 or a
	// future v3 as if it were v2 is how a store gets silently corrupted.
	StatusUnsupportedSchema Status = "unsupported_schema"
	// StatusStoreInvalid means the bytes parsed but failed validation.
	StatusStoreInvalid Status = "store_invalid"
	// StatusUnavailable means the bytes could not be read at all.
	StatusUnavailable Status = "unavailable"
)

// Source names which file an item came from.
type Source string

const (
	// SourceLive is tasks.jsonl.
	SourceLive Source = "live"
	// SourceArchive is archive.jsonl.
	SourceArchive Source = "archive"
)

// Entry is one validation diagnostic. It carries only source, line and a safe
// message — never a configured filesystem path.
type Entry struct {
	Source  Source `json:"source,omitempty"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// CheckedRead is the typed result of the API-grade read path. Unlike Snapshot
// it can represent an invalid or unavailable store without attempting to build
// a tree from untrusted records.
type CheckedRead struct {
	Status        Status
	Snapshot      *Snapshot
	StoreRevision string
	Errors        []Entry
	Warnings      []Entry
}

// OK reports whether the read produced a snapshot.
func (c CheckedRead) OK() bool { return c.Status == StatusOK }

// Store owns one live/archive pair. A store built with New can only read; one
// built with NewWriter carries the Options a mutation needs — the journal
// directory, the clock, the device, and the id mint.
type Store struct {
	org     string
	archive string
	options Options

	// rollbackMu guards the last-rollback pair. A Store is shared by a surface
	// that may serve two requests at once, and the pair is written on a failure
	// path where a torn read would misattribute the stage.
	rollbackMu        sync.Mutex
	lastRollback      string
	lastRollbackStage RollbackStage
	lastLockError     string
	lastRefusal       string
}

// New builds a store over the two resolved paths.
func New(org, archive string) *Store { return &Store{org: org, archive: archive} }

// NewReader is New plus the delegation mode vocabulary. A read-only store still
// LINTS — `tasks check` runs through one — and a lint that quoted the built-in
// set on a configured store would report the user's own modes back at them as
// unknown.
func NewReader(org, archive string, modes record.ModeVocabulary) *Store {
	built := New(org, archive)
	built.options.Modes = modes
	return built
}

// Org is the resolved live path, as the caller spelled it.
func (s *Store) Org() string { return s.org }

// Archive is the resolved archive path, as the caller spelled it.
func (s *Store) Archive() string { return s.archive }

// LockPath is the per-file advisory sidecar beside the resolved live file.
// The path is canonicalized first, so two spellings of the same file (a
// symlink, a relative path) lock in common rather than each taking a lock the
// other cannot see.
func (s *Store) LockPath() string {
	target := journal.Canonical(s.org)
	return filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".lock")
}

// ReadSnapshot captures live records and, when requested, archive records
// together under the store lock. The result never changes in place, so a
// caller can hold it across a render without mixing fields from a later
// reload.
func (s *Store) ReadSnapshot(includeArchive bool) (*Snapshot, error) {
	var snapshot *Snapshot
	err := s.withSharedLock(func() error {
		live, err := captureSharedSource(s.org, false, false, s.checkOptions())
		if err != nil {
			return err
		}
		archive := emptyReadSource(false)
		if includeArchive {
			if archive, err = captureSharedSource(s.archive, true, false, s.checkOptions()); err != nil {
				return err
			}
		}
		snapshot, err = buildReadSnapshot(live, archive, includeArchive)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

// buildError marks a failure that is NOT an I/O failure — today, a value the
// JSON generator refuses while a revision is being computed. The two are kept
// apart on purpose: an unreadable store is the reportable `unavailable`
// status, while a value no digest can be taken over is a genuine error the
// caller must surface rather than dress up as a store that was not there.
type buildError struct{ err error }

func (e *buildError) Error() string { return e.err.Error() }
func (e *buildError) Unwrap() error { return e.err }

// CheckedReadSnapshot captures and validates both files under ONE store lock,
// returning canonical resources and a content-derived global revision from
// those exact bytes. The archive is optional, matching first-run behaviour;
// the live file is required. Invalid records never reach the tree.
//
// An unreadable store is the `unavailable` STATUS, not an error return: that
// is a fact about the store, and a caller has to be able to report it.
func (s *Store) CheckedReadSnapshot() (CheckedRead, error) {
	read, _, err := s.checkedRead(false)
	return read, err
}

// CheckedReadWithHistory takes the journal plans under the same shared lock
// as the checked file pair. A repeat of the same bytes can have a different
// journal cursor, so comparing revisions across two reads is insufficient.
func (s *Store) CheckedReadWithHistory() (CheckedRead, HistoryPeek, error) {
	return s.checkedRead(true)
}

func (s *Store) checkedRead(history bool) (CheckedRead, HistoryPeek, error) {
	var capture checkedCapture
	var peek HistoryPeek
	err := s.withSharedLock(func() error {
		var err error
		capture, err = s.captureChecked()
		if err == nil && capture.read.OK() && history {
			peek = s.historyLabels()
			peek.StoreRevision = capture.read.StoreRevision
		}
		return err
	})
	var failed *buildError
	if errors.As(err, &failed) {
		return CheckedRead{}, HistoryPeek{}, failed.err
	}
	if err != nil {
		return CheckedRead{Status: StatusUnavailable, Errors: []Entry{{Line: 0, Message: UnavailableMessage(err)}}}, HistoryPeek{}, nil
	}
	return capture.read, peek, nil
}

type checkedCapture struct {
	read          CheckedRead
	live, archive readSource
}

// captureChecked requires a shared or exclusive lock. Keep the raw bytes
// private to the transaction so edits can journal exactly what they checked.
func (s *Store) captureChecked() (checkedCapture, error) {
	var result CheckedRead
	live, err := captureSharedSource(s.org, false, true, s.checkOptions())
	if err != nil {
		return checkedCapture{}, err
	}
	archive, err := captureSharedSource(s.archive, true, true, s.checkOptions())
	if err != nil {
		return checkedCapture{}, err
	}
	storeRevision := StoreRevisionForContents(live.raw, archive.raw)
	errorEntries := append(annotate(live.check.Errors, SourceLive), annotate(archive.check.Errors, SourceArchive)...)
	warnings := append(annotate(live.check.Warnings, SourceLive), annotate(archive.check.Warnings, SourceArchive)...)

	// A store written under a different schema version is refused before
	// its records are interpreted. There is no migration path — this
	// binary reads exactly one schema version.
	for _, capture := range []struct {
		source Source
		value  readSource
	}{{SourceLive, live}, {SourceArchive, archive}} {
		declared, unsupported := check.UnsupportedVersion(capture.value.records)
		if !unsupported {
			continue
		}
		result = CheckedRead{
			Status: StatusUnsupportedSchema, StoreRevision: storeRevision,
			Errors:   []Entry{{Source: capture.source, Line: 1, Message: check.UnsupportedVersionMessage(declared)}},
			Warnings: warnings,
		}
		return checkedCapture{read: result, live: live, archive: archive}, nil
	}

	if len(errorEntries) > 0 {
		result = CheckedRead{
			Status: StatusStoreInvalid, StoreRevision: storeRevision,
			Errors: errorEntries, Warnings: warnings,
		}
		return checkedCapture{read: result, live: live, archive: archive}, nil
	}

	snapshot, err := buildReadSnapshot(live, archive, true)
	if err != nil {
		return checkedCapture{}, &buildError{err}
	}
	result = CheckedRead{
		Status: StatusOK, Snapshot: snapshot,
		StoreRevision: storeRevision, Warnings: warnings,
	}
	return checkedCapture{read: result, live: live, archive: archive}, nil
}

func annotate(entries []check.Entry, source Source) []Entry {
	out := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, Entry{Source: source, Line: entry.Line, Message: entry.Message})
	}
	return out
}

// readSource is bytes, parsed records and the validation of that exact parse,
// all from one file descriptor.
type readSource struct {
	raw     []byte
	records []record.Record
	check   check.Result
	// cached is the parse-cache entry these bytes matched or seeded, whose
	// task revisions are computed once and shared; nil computes them here.
	cached *parseCacheEntry
}

// items is this source's tasks read as source: the entry's shared items on
// a cache hit, built here otherwise.
func (source readSource) items(as Source) []Item {
	if source.cached != nil {
		return source.cached.itemsFor(as)
	}
	return buildItems(source.records, as)
}

func (source readSource) itemsIf(include bool) []Item {
	if !include {
		return buildItems(nil, SourceArchive)
	}
	return source.items(SourceArchive)
}

// taskRevisions is every task's revision for this source's records.
func (source readSource) taskRevisions() (map[string]string, error) {
	if source.cached != nil {
		return source.cached.taskRevisions()
	}
	return taskRevisions(source.records)
}

// captureReadSource reads one file under the caller's lock. API-grade reads
// additionally validate the parse they just made; ordinary reads do not pay
// for a structural check they never consume.
//
// A missing archive is an empty optional history. A missing live file is a
// validation error rather than an I/O failure, because "the store is not there
// yet" is a first-run state, not a broken host.
func captureReadSource(path string, optional, validate bool, options check.Options) (readSource, error) {
	return captureSource(path, optional, validate, options, false)
}

// captureSharedSource is captureReadSource for a caller that only builds a
// Snapshot from the records: on a cache hit they are the entry's own,
// shared and never written (a Snapshot hands out copies only).
func captureSharedSource(path string, optional, validate bool, options check.Options) (readSource, error) {
	return captureSource(path, optional, validate, options, true)
}

func captureSource(path string, optional, validate bool, options check.Options, shared bool) (readSource, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if optional {
				return emptyReadSource(validate), nil
			}
			source := emptyReadSource(validate)
			if validate {
				source.check = check.Result{Errors: []check.Entry{{Line: 0, Message: "file not found"}}, Warnings: []check.Entry{}}
			}
			return source, nil
		}
		return readSource{}, err
	}
	defer file.Close()

	var raw []byte
	if candidate := latestParse(path); candidate != nil {
		raw, err = readMatching(file, candidate.raw)
	} else {
		raw, err = io.ReadAll(file)
	}
	if err != nil {
		return readSource{}, err
	}
	if raw == nil {
		raw = []byte{}
	}
	if !utf8.Valid(raw) {
		source := readSource{raw: raw}
		if validate {
			source.check = check.Result{
				Errors:   []check.Entry{{Line: 0, Message: "file is not valid UTF-8"}},
				Warnings: []check.Entry{},
			}
		}
		return source, nil
	}
	if entry := lookupParse(path, raw, options, validate); entry != nil {
		records := entry.records
		if !shared {
			records = deepCloneRecords(records)
		}
		source := readSource{raw: raw, records: records, cached: entry}
		if validate {
			source.check = copyCheckResult(entry.check)
		}
		return source, nil
	}
	prior := latestParse(path)
	parsed, inherited := parseAfterSharing(raw, prior, shared)
	source := readSource{raw: raw, records: parsed.Records}
	if validate {
		source.check = check.CheckParsedWith(parsed, options)
		if len(parsed.Errors) == 0 {
			source.cached = storeParse(path, raw, parsed.Records, source.check, options, prior, inherited)
			// A shared caller may borrow the new entry's own records, so it
			// does not keep the previous entry's bytes alive through fields
			// the parse reused from it.
			if shared && source.cached != nil {
				source.records = source.cached.records
			}
		}
	}
	return source, nil
}

func emptyReadSource(validate bool) readSource {
	source := readSource{}
	if validate {
		source.check = check.Result{Errors: []check.Entry{}, Warnings: []check.Entry{}}
	}
	return source
}

func buildReadSnapshot(live, archive readSource, includeArchive bool) (*Snapshot, error) {
	archiveRecords := []record.Record{}
	if includeArchive {
		archiveRecords = archive.records
	}
	liveRevisions, err := live.taskRevisions()
	if err != nil {
		return nil, err
	}
	archiveRevisions := map[string]string{}
	if includeArchive {
		if archiveRevisions, err = archive.taskRevisions(); err != nil {
			return nil, err
		}
	}
	return &Snapshot{
		liveRecords:    live.records,
		archiveRecords: archiveRecords,
		items:          live.items(SourceLive),
		archiveItems:   archive.itemsIf(includeArchive),
		archiveLoaded:  includeArchive,
		revisions: map[Source]map[string]string{
			SourceLive: liveRevisions, SourceArchive: archiveRevisions,
		},
	}, nil
}

// Resource is one revisioned object in a snapshot: the shape the HTTP surface
// publishes and the conformance probe reports.
type Resource struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Revision string `json:"revision"`
}

// Resources is every identified item with its revision, sorted by (id, kind)
// so two implementations that agree about content agree about order too.
func (s *Snapshot) Resources() []Resource {
	resources := []Resource{}
	for _, group := range []struct {
		items []Item
		kind  string
	}{{s.items, "task"}, {s.archiveItems, "archived_task"}} {
		for _, item := range group.items {
			if item.ID == "" {
				continue
			}
			resources = append(resources, Resource{ID: item.ID, Kind: group.kind, Revision: s.RevisionFor(item)})
		}
	}
	sort.SliceStable(resources, func(left, right int) bool {
		if resources[left].ID != resources[right].ID {
			return resources[left].ID < resources[right].ID
		}
		return resources[left].Kind < resources[right].Kind
	})
	return resources
}

var readBuffers = sync.Pool{New: func() any { buffer := make([]byte, 256<<10); return &buffer }}

// readMatching reads the whole of file, like io.ReadAll, comparing it as it
// goes with expected (the bytes a cache entry holds for this path). When every
// byte matches and the file ends where expected ends, it returns expected
// itself, so an unchanged file costs a read and a compare but no copy. Any
// difference falls back to collecting the file's own bytes. Either way the
// result is exactly the file's content: every byte is read.
func readMatching(file io.Reader, expected []byte) ([]byte, error) {
	pooled := readBuffers.Get().(*[]byte)
	defer readBuffers.Put(pooled)
	buffer := *pooled
	offset := 0
	for {
		count, err := file.Read(buffer)
		if count > 0 {
			chunk := buffer[:count]
			if offset+count <= len(expected) && bytes.Equal(chunk, expected[offset:offset+count]) {
				offset += count
			} else {
				out := make([]byte, 0, max(len(expected), offset+count)+512)
				out = append(append(out, expected[:offset]...), chunk...)
				if err == io.EOF {
					return out, nil
				}
				if err != nil {
					return out, err
				}
				rest, err := io.ReadAll(file)
				return append(out, rest...), err
			}
		}
		if err == io.EOF {
			if offset == len(expected) {
				return expected, nil
			}
			return append([]byte{}, expected[:offset]...), nil
		}
		if err != nil {
			return nil, err
		}
	}
}
