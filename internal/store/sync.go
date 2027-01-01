package store

import (
	"os"
	"strings"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
)

// SyncPair contains only the two task files. The digest covers the original
// bytes, including the distinction between a missing and a present archive.
// No paths, configuration, undo history or other app data cross this boundary.
type SyncPair struct {
	Live     string  `json:"live"`
	Archive  *string `json:"archive"`
	Revision string  `json:"revision"`
}

const SyncArchiveMissing MutationStatus = "archive_missing"
const SyncDetached MutationStatus = "sync_detached"

type SyncMerge struct {
	ExportOnly       bool
	ExpectedRevision string
	Base             *SyncPair // nil only for first link
	Remote           SyncPair
}

type SyncResult struct {
	Status MutationStatus
	Pair   SyncPair
}

func (p SyncPair) snapshot() journal.Snapshot {
	return journal.Snapshot{Org: &p.Live, Archive: p.Archive}
}

func syncPairFrom(snap journal.Snapshot) SyncPair {
	return SyncPair{Live: *snap.Org, Archive: snap.Archive, Revision: revisionOfSnapshot(snap)}
}

type syncLibrary struct {
	live, archive []record.Record
}

func (l syncLibrary) validFiles() bool {
	live := recordsByID(l.live)
	for _, row := range l.archive {
		if _, dup := live[row.String("id")]; dup {
			return false
		}
	}
	return true
}

func (s *Store) syncInput(p SyncPair) (syncLibrary, bool) {
	if p.Revision != revisionOfSnapshot(p.snapshot()) {
		return syncLibrary{}, false
	}
	parse := func(text string) ([]record.Record, bool) {
		parsed := record.Parse([]byte(text))
		return parsed.Records, check.CheckParsedWith(parsed, s.checkOptions()).OK()
	}
	live, ok := parse(p.Live)
	if !ok {
		return syncLibrary{}, false
	}
	var archive []record.Record
	if p.Archive != nil {
		archive, ok = parse(*p.Archive)
		if !ok {
			return syncLibrary{}, false
		}
	}
	lib := syncLibrary{live, archive}
	return lib, lib.validFiles()
}

// A missing archive is ambiguous unless all prior records demonstrably
// moved back to the live file, as when undoing an initial archive sweep.
func missingSyncArchive(base, side syncLibrary) bool {
	if base.archive == nil {
		return false
	}
	archive := recordsByID(side.archive)
	live := recordsByID(side.live)
	proved := false
	for _, prior := range base.archive {
		if prior.String("type") == "meta" {
			continue
		}
		if preserved, ok := archive[prior.String("id")]; ok && preserved.String("type") == prior.String("type") {
			continue
		}
		row, ok := live[prior.String("id")]
		if !ok || row.String("type") != prior.String("type") || row.Has("archived") || row.Has("archived_parent") {
			return true
		}
		proved = true
	}
	return side.archive == nil && !proved
}

// SyncLibrary exports when request is nil or ExportOnly is true. For a
// merge the read, pin comparison, reconciliation and transfer share one lock.
func (s *Store) SyncLibrary(request *SyncMerge) SyncResult {
	var answer SyncResult
	lock := s.withSharedLock
	if request != nil && !request.ExportOnly {
		lock = s.withLock
	}
	err := lock(func() error {
		live, err := captureReadSource(s.org, false, true, s.checkOptions())
		if err != nil {
			return err
		}
		archive, err := captureReadSource(s.archive, true, true, s.checkOptions())
		if err != nil {
			return err
		}
		local := syncLibrary{live.records, archive.records}
		if !live.check.OK() || !archive.check.OK() || !local.validFiles() {
			answer.Status = MutationStoreInvalid
			return nil
		}
		text := string(live.raw)
		before := journal.Snapshot{Org: &text}
		if archive.raw != nil {
			value := string(archive.raw)
			before.Archive = &value
		}
		current := syncPairFrom(before)
		if s.journal().Load().SyncBlocked() {
			answer.Status = SyncDetached
			return nil
		}
		if request == nil {
			answer = SyncResult{MutationNoChange, current}
			return nil
		}
		if !request.ExportOnly && request.ExpectedRevision != current.Revision {
			answer.Status = MutationStale
			return nil
		}
		var ok bool
		base := syncLibrary{live: []record.Record{metaRecord()}}
		if request.Base != nil {
			base, ok = s.syncInput(*request.Base)
			if !ok {
				answer.Status = MutationInvalid
				return nil
			}
		}
		if missingSyncArchive(base, local) {
			answer.Status = SyncArchiveMissing
			return nil
		}
		if request.ExportOnly {
			answer = SyncResult{MutationNoChange, current}
			return nil
		}
		remote, ok := s.syncInput(request.Remote)
		if !ok {
			answer.Status = MutationInvalid
			return nil
		}
		if missingSyncArchive(base, remote) {
			answer.Status = SyncArchiveMissing
			return nil
		}
		if request.Remote.Revision == current.Revision || (request.Base != nil && request.Base.Revision == request.Remote.Revision) {
			answer = SyncResult{MutationNoChange, current}
			return nil
		}
		after, ok := reconcileLibrary(base, local, remote)
		if !ok {
			answer.Status = MutationConflict
			return nil
		}
		// A fast-forward must preserve the exact remote bytes and revision.
		// Reconciliation above still checks placement and transfer direction.
		if request.Base != nil && request.Base.Revision == current.Revision {
			after = request.Remote.snapshot()
		}
		pair := syncPairFrom(after)
		if _, valid := s.syncInput(pair); !valid {
			answer.Status = MutationConflict
			return nil
		}
		// A fast-forward adopts the remote bytes as they are; neither it nor a
		// merge may bring in a misplaced project or a colliding title pair
		// this device and the base did not already have.
		if after.Org != nil {
			if len(outline.NewProblems(record.Parse([]byte(*after.Org)).Records, base.live, local.live, remote.live)) > 0 {
				answer.Status = MutationConflict
				return nil
			}
		}
		if pair.Revision == current.Revision {
			answer = SyncResult{MutationNoChange, current}
			return nil
		}
		if !s.installSync(before, after) {
			answer.Status = MutationUnavailable
			return nil
		}
		answer = SyncResult{MutationOK, pair}
		return nil
	})
	if err != nil {
		return SyncResult{Status: MutationUnavailable}
	}
	return answer
}

// For cross-file transfers write and verify the destination first, as in
// archive and restore. Both directions at once would require a staging file
// to guarantee this property on interruption, so reconciliation refuses it.
func (s *Store) installSync(before, after journal.Snapshot) bool {
	type step struct {
		path     string
		from, to *string
	}
	live := step{s.org, before.Org, after.Org}
	archive := step{s.archive, before.Archive, after.Archive}
	order := []step{live, archive}
	if restoreArchiveFirst(before, after) {
		order = []step{archive, live}
	}
	for _, write := range order {
		if equalOptionalText(write.from, write.to) {
			continue
		}
		if err := restoreFile(write.path, write.to); err != nil || !verifiedSyncFile(write.path, write.to) {
			_ = s.restore(before)
			return false
		}
	}
	// Before replacing the local library with remote changes, the host
	// requires a recoverable undo. Restore both files if it cannot be kept.
	//
	// Progress lines alone are no change undo has to protect, so they amend the
	// current state as a local line does, and the last edit stays undoable.
	failed := s.postWriteFailure() != ""
	if !failed && !(progressOnly(before, after) && s.journal().Amend(before, after, revisionOfSnapshot(before))) {
		failed = !s.journal().Record(journal.SyncCheckpoint, before, after, "", false)
	}
	if failed {
		_ = s.restore(before)
		return false
	}
	return true
}

// progressOnly reports two libraries that differ in nothing but progress lines:
// the same records in the same order, and the same archive bytes.
func progressOnly(before, after journal.Snapshot) bool {
	if before.Org == nil || after.Org == nil || !equalOptionalText(before.Archive, after.Archive) {
		return false
	}
	left, right := strings.Split(*before.Org, "\n"), strings.Split(*after.Org, "\n")
	if len(left) != len(right) {
		return false
	}
	plain := func(line string) string {
		rows := record.Parse([]byte(line)).Records
		if len(rows) != 1 {
			return line
		}
		if raw, present := rows[0].Get(DelegationField); present {
			rows[0].Set(DelegationField, record.WithoutProgress(raw))
		}
		text, err := record.DumpRecord(rows[0])
		if err != nil {
			return line
		}
		return text
	}
	for index := range left {
		if left[index] != right[index] && plain(left[index]) != plain(right[index]) {
			return false
		}
	}
	return true
}

func verifiedSyncFile(path string, want *string) bool {
	raw, err := os.ReadFile(path)
	if want == nil {
		return os.IsNotExist(err)
	}
	return err == nil && string(raw) == *want
}
