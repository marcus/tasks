package store

import (
	"os"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/atomic"
	"github.com/marcus/tasks/internal/check"
)

func TestRestoreTreePreservesChildrenAndUndo(t *testing.T) {
	s, _ := writerFixture(t, archiveTreeFixture)
	initial := s.ArchiveSweep(sweepDay, nil)
	before := s.FileSnapshot()
	req := RestoreRequest{ID: "accc0002", Preview: true}
	preview := s.RestoreArchived(req)
	if !preview.OK() || preview.StoreRevision != initial.StoreRevision || preview.Plan.Fallback || *preview.Plan.DestinationID != "accc0001" || preview.Plan.DescendantCount != 2 || *preview.Plan.State != "TODO" || preview.Plan.Restored {
		t.Fatalf("preview: %+v", preview)
	}
	if !sameSnapshot(s.FileSnapshot(), before) {
		t.Fatal("preview wrote")
	}
	req.Preview = false
	req.ExpectedRevision = preview.StoreRevision
	done := s.RestoreArchived(req)
	if !done.OK() || !done.Plan.Restored || len(done.Plan.TaskIDs) != 3 {
		t.Fatalf("restore: %+v", done)
	}
	after := s.FileSnapshot()
	parent, _ := recordFor(t, s.org, "Closed project")
	child, _ := recordFor(t, s.org, "Closed child")
	grand, _ := recordFor(t, s.org, "Closed grandchild")
	if parent.Has("closed") || parent.Has("archived") || parent.Has("archived_parent") || parent.String("parent") != "accc0001" ||
		child.String("parent") != "accc0002" || child.String("state") != "CANCELLED" || child.String("closed") != "2026-07-02" ||
		grand.String("parent") != "accc0003" || grand.String("state") != "DONE" {
		t.Fatal("damaged subtree or reopened descendants")
	}
	if !check.CheckStore(s.org, s.archive).OK() {
		t.Fatal("restored pair failed check")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryOK || !sameSnapshot(before, s.FileSnapshot()) {
		t.Fatal("restore is not a single undo")
	}
	if status, _ := s.HistoryStep(1); status != HistoryOK || !sameSnapshot(after, s.FileSnapshot()) {
		t.Fatal("redo changed the restored bytes")
	}
}

func TestRestorePartialArchiveNeedsInboxAndDoesNotResurrectParent(t *testing.T) {
	s, _ := writerFixture(t, archiveTreeFixture)
	sweep := s.ArchiveSweep(sweepDay, nil)
	preview := s.RestoreArchived(RestoreRequest{ID: "accc0003", Preview: true})
	if !preview.OK() || preview.Plan.DestinationID != nil || !preview.Plan.Fallback || preview.Plan.DestinationTitle != "Inbox" || *preview.Plan.OriginalParentID != "accc0002" {
		t.Fatalf("preview: %+v", preview)
	}
	done := s.RestoreArchived(RestoreRequest{ID: "accc0003", ExpectedRevision: sweep.StoreRevision})
	if !done.OK() {
		t.Fatalf("restore: %+v", done)
	}
	child, _ := recordFor(t, s.org, "Closed child")
	inbox, _ := recordFor(t, s.org, "Inbox")
	if child.String("parent") != inbox.String("id") || child.String("state") != "INBOX" || inbox.String("id") == "" {
		t.Fatal("wrong or absent fallback")
	}
	if _, live := recordFor(t, s.org, "Closed project"); live {
		t.Fatal("restored the parent by accident")
	}
	if _, ok := recordFor(t, s.archive, "Closed project"); !ok {
		t.Fatal("parent vanished")
	}
	if _, ok := recordFor(t, s.archive, "Closed grandchild"); ok {
		t.Fatal("grandchild duplicated")
	}
}

func TestRestoreFailureNeverDropsOnlyCopy(t *testing.T) {
	for _, failure := range []string{"live", "archive", "wrong live bytes"} {
		t.Run(failure, func(t *testing.T) {
			s, _ := writerFixture(t, archiveTreeFixture)
			sweep := s.ArchiveSweep(sweepDay, nil)
			before := s.FileSnapshot()
			injected := false
			reset := atomic.SetWriteHook(func(path, text string) error {
				if !injected && failure == "wrong live bytes" && path == s.org {
					injected = true
					return nil
				}
				if !injected && ((path == s.org && failure == "live") || (path == s.archive && failure == "archive")) {
					if path == s.archive && !strings.Contains(readStore(t, s), "accc0003") {
						t.Fatal("source removed before live copy verified")
					}
					injected = true
					return os.ErrPermission
				}
				return atomic.WriteDirect(path, text)
			})
			defer reset()
			result := s.RestoreArchived(RestoreRequest{ID: "accc0002", ExpectedRevision: sweep.StoreRevision})
			if !injected || result.OK() || !result.RolledBack || !sameSnapshot(before, s.FileSnapshot()) {
				t.Fatalf("rollback: %+v", result)
			}
		})
	}
}

func TestRestoreClosedParentFallbackAndRejectedProposal(t *testing.T) {
	const fixture = `{"type":"meta","version":2}
{"type":"section","id":"00000001","title":"Projects"}
{"type":"section","id":"00000002","parent":"00000001","title":"Former project"}
{"type":"task","id":"00000003","parent":"00000002","state":"CANCELLED","title":"Declined","rejected":"2026-01-10","closed":"2026-01-10"}
`
	s, _ := writerFixture(t, fixture)
	sweep := s.ArchiveSweep(sweepDay, nil)
	if !sweep.OK() || sweep.Roots != 1 {
		t.Fatalf("sweep: %+v", sweep)
	}
	if _, found := s.CompleteProject("00000002", sweepDay); !found {
		t.Fatal("close project")
	}
	token, err := s.StoreRevision()
	if err != nil {
		t.Fatal(err)
	}
	result := s.RestoreArchived(RestoreRequest{ID: "00000003", ExpectedRevision: token})
	if !result.OK() || !result.Plan.Fallback || result.Plan.DestinationTitle != "Inbox" {
		t.Fatalf("fallback: %+v", result)
	}
	if row, ok := recordFor(t, s.org, "Declined"); !ok || row.String("state") != "PROPOSED" || row.Has("closed") || row.Has("rejected") {
		t.Fatal("accepted a declined proposal or retained a stale marker")
	}
}
