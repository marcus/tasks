package store

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/atomic"
	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/record"
)

const rejoinMeta = `{"type":"meta","version":2}
`

func task(id, parent, title string, extra ...string) string {
	fields := ""
	for _, field := range extra {
		fields += "," + field
	}
	return fmt.Sprintf(`{"type":"task","id":"%s","parent":"%s","state":"TODO","title":"%s"%s}`+"\n", id, parent, title, fields)
}

func archivedTask(id, formerParent, title string, extra ...string) string {
	fields := ""
	for _, field := range extra {
		fields += "," + field
	}
	return fmt.Sprintf(`{"type":"task","id":"%s","state":"DONE","title":"%s","closed":"2026-06-01","archived":"2026-06-02","archived_parent":"%s"%s}`+"\n", id, title, formerParent, fields)
}

const inbox = `{"type":"section","id":"aaaa0001","title":"Inbox"}
`

// rejoinStore is a device library with an optional archive file.
func rejoinStore(t *testing.T, live string, archive ...string) *Store {
	t.Helper()
	s, _ := writerFixture(t, live)
	if len(archive) > 0 {
		if err := os.WriteFile(s.archive, []byte(archive[0]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func localRevision(t *testing.T, s *Store) string {
	t.Helper()
	return revisionOfSnapshot(s.FileSnapshot())
}

func review(t *testing.T, s *Store, remote SyncPair, choices map[string]string, prefer string) RejoinReview {
	t.Helper()
	got := s.RejoinReview(RejoinRequest{Remote: remote, Choices: choices, Prefer: prefer})
	if got.Status != MutationOK {
		t.Fatalf("review: %s", got.Status)
	}
	return got.Review
}

func join(t *testing.T, s *Store, remote SyncPair, choices map[string]string, prefer string) RejoinResult {
	t.Helper()
	token := review(t, s, remote, choices, prefer).Token
	return s.RejoinJoin(RejoinRequest{ExpectedRevision: localRevision(t, s), Remote: remote, Choices: choices, Prefer: prefer, Token: token})
}

func rejoinLine(text, id string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, `"id":"`+id+`"`) {
			return line
		}
	}
	return ""
}

func rejoinIDs(text string) []string {
	var out []string
	for _, row := range record.Parse([]byte(text)).Records {
		if id := row.String("id"); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func assertValid(t *testing.T, s *Store) {
	t.Helper()
	if result := check.CheckStore(s.org, s.archive); !result.OK() {
		t.Fatalf("invalid library: %+v", result.Errors)
	}
}

func TestRejoinClassifiesAndJoinsTheChosenUnion(t *testing.T) {
	local := rejoinMeta + inbox +
		task("aaaa0002", "aaaa0001", "A here", `"updated":"2026-06-05T00:00:00Z#mac"`) +
		task("aaaa0003", "aaaa0001", "B", `"updated":"2026-06-04T00:00:00Z#mac"`) +
		task("aaaa0004", "aaaa0001", "C only here")
	remote := syncTestPair(rejoinMeta + inbox +
		task("aaaa0002", "aaaa0001", "A there", `"updated":"2026-06-01T00:00:00Z#web"`) +
		task("aaaa0003", "aaaa0001", "B", `"updated":"2026-06-01T00:00:00Z#web"`) +
		task("aaaa0005", "aaaa0001", "D only there"))
	s := rejoinStore(t, local)
	got := review(t, s, remote, nil, "")
	want := RejoinCounts{Identical: 2, Differs: 1, DeviceOnly: 1, LibraryOnly: 1}
	if got.Counts != want || len(got.Differs) != 1 || len(got.Blocked) != 0 {
		t.Fatalf("counts %+v differs %+v", got.Counts, got.Differs)
	}
	row := got.Differs[0]
	if row.ID != "aaaa0002" || row.Suggested != RejoinDevice || row.Choice != RejoinDevice || !slices.Equal(row.Fields, []string{"title"}) ||
		row.Library.Title != "A there" || row.Device.Title != "A here" || row.Library.Project != "Inbox" || row.Device.Updated != "2026-06-05T00:00:00Z#mac" {
		t.Fatalf("differ row %+v", row)
	}
	if !got.Plan.OK || got.Plan.Combined != 5 || !got.Plan.WillUpload || !got.Plan.ChangesDevice {
		t.Fatalf("plan %+v", got.Plan)
	}
	// The pre-selected review and explicit choices with the same outcome agree.
	explicit := review(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, "")
	if explicit.Token != got.Token {
		t.Fatal("token depends on how a choice was made")
	}
	result := join(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, "")
	if result.Status != MutationOK || result.Pair.Revision != got.Plan.TargetRevision || result.Record == "" {
		t.Fatalf("join %+v", result)
	}
	text := readStore(t, s)
	if !slices.Equal(rejoinIDs(text), []string{"aaaa0001", "aaaa0002", "aaaa0003", "aaaa0004", "aaaa0005"}) {
		t.Fatalf("order %v", rejoinIDs(text))
	}
	if rejoinLine(text, "aaaa0002") != strings.TrimSpace(rejoinLine(local, "aaaa0002")) || rejoinLine(text, "aaaa0003") != strings.TrimSpace(rejoinLine(remote.Live, "aaaa0003")) {
		t.Fatalf("records not whole from the chosen side:\n%s", text)
	}
	assertValid(t, s)
}

func TestRejoinTakesEachFieldKindWholeFromTheChosenSide(t *testing.T) {
	base := task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`)
	for _, tc := range []struct {
		name, device string
		field        string
	}{
		{"tag removed", task("aaaa0002", "aaaa0001", "A", `"tags":["home"]`), "tags"},
		{"delegation", task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`, `"delegation":{"kind":"agent","mode":"implement","status":"claimed","assignee":"harness/model/session-0001","at":"2026-06-02T09:00:00Z"}`), "delegation"},
		{"checklist", task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`, `"checklist":[{"title":"one","done":true}]`), "checklist"},
		{"body", task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`, `"body":"notes"`), "body"},
		{"deadline", task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`, `"deadline":"2026-07-01"`), "deadline"},
		{"state", strings.Replace(task("aaaa0002", "aaaa0001", "A", `"tags":["home","work"]`, `"closed":"2026-06-01"`), `"TODO"`, `"DONE"`, 1), "closed,state"},
	} {
		for _, side := range []string{RejoinLibrary, RejoinDevice} {
			t.Run(tc.name+"/"+side, func(t *testing.T) {
				// The library holds the other version, so a whole-record pick
				// must drop the field the merger would have kept by union.
				s := rejoinStore(t, rejoinMeta+inbox+tc.device)
				remote := syncTestPair(rejoinMeta + inbox + base)
				got := review(t, s, remote, map[string]string{"aaaa0002": side}, "")
				if len(got.Differs) != 1 || strings.Join(got.Differs[0].Fields, ",") != tc.field {
					t.Fatalf("fields %+v", got.Differs)
				}
				if result := join(t, s, remote, map[string]string{"aaaa0002": side}, ""); result.Status != MutationOK && result.Status != MutationNoChange {
					t.Fatalf("join %s", result.Status)
				}
				want := base
				if side == RejoinDevice {
					want = tc.device
				}
				if rejoinLine(readStore(t, s), "aaaa0002") != strings.TrimSpace(want) {
					t.Fatalf("got %s want %s", rejoinLine(readStore(t, s), "aaaa0002"), want)
				}
			})
		}
	}
}

func TestRejoinProjectMarkerIsAWholeRecordChoice(t *testing.T) {
	projects := `{"type":"section","id":"aaaa0010","title":"Work"}
`
	marked := `{"type":"section","id":"aaaa0011","parent":"aaaa0010","role":"project","title":"Launch"}
`
	plain := `{"type":"section","id":"aaaa0011","parent":"aaaa0010","title":"Launch"}
`
	s := rejoinStore(t, rejoinMeta+inbox+projects+plain)
	remote := syncTestPair(rejoinMeta + inbox + projects + marked)
	if result := join(t, s, remote, map[string]string{"aaaa0011": RejoinDevice}, ""); result.Status != MutationNoChange {
		t.Fatalf("join %s", result.Status)
	}
	if strings.Contains(readStore(t, s), `"role"`) {
		t.Fatal("removed project marker came back")
	}
}

func TestRejoinRanksAndUpdatedAreNotDifferences(t *testing.T) {
	local := rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A", `"ranks":{"today":"3"}`, `"updated":"2026-06-09T00:00:00Z#mac"`)
	remote := syncTestPair(rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A", `"ranks":{"today":"V"}`, `"updated":"2026-06-01T00:00:00Z#web"`))
	s := rejoinStore(t, local)
	got := review(t, s, remote, nil, "")
	if got.Counts.Identical != 2 || len(got.Differs) != 0 {
		t.Fatalf("%+v", got.Counts)
	}
	if result := join(t, s, remote, nil, ""); result.Status != MutationOK || result.Pair.Revision != remote.Revision {
		t.Fatalf("an otherwise equal record takes the library's ranks: %+v", result.Status)
	}
	// A differing record keeps its chosen side's ranks.
	local = rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A here", `"ranks":{"today":"3"}`)
	s = rejoinStore(t, local)
	join(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, "")
	if !strings.Contains(readStore(t, s), `"ranks":{"today":"3"}`) {
		t.Fatal("chosen side's ranks lost")
	}
}

func TestRejoinOrderFollowsTheLibraryAndKeepsDeviceRuns(t *testing.T) {
	a, b := task("aaaa0002", "aaaa0001", "A"), task("aaaa0003", "aaaa0001", "B")
	x, y, z := task("aaaa0004", "aaaa0001", "X"), task("aaaa0005", "aaaa0001", "Y"), task("aaaa0006", "aaaa0001", "Z")
	remote := syncTestPair(rejoinMeta + inbox + a + b)
	s := rejoinStore(t, rejoinMeta+inbox+b+a)
	if got := review(t, s, remote, nil, ""); len(got.Differs) != 0 || got.Counts.Identical != 3 {
		t.Fatalf("a position is not a difference: %+v", got)
	}
	join(t, s, remote, nil, "")
	if !slices.Equal(rejoinIDs(readStore(t, s)), []string{"aaaa0001", "aaaa0002", "aaaa0003"}) {
		t.Fatalf("library order lost: %v", rejoinIDs(readStore(t, s)))
	}
	s = rejoinStore(t, rejoinMeta+inbox+x+a+y+z+b)
	join(t, s, remote, nil, "")
	if got := rejoinIDs(readStore(t, s)); !slices.Equal(got, []string{"aaaa0001", "aaaa0004", "aaaa0002", "aaaa0005", "aaaa0006", "aaaa0003"}) {
		t.Fatalf("device runs misplaced: %v", got)
	}
}

func TestRejoinReportsInvalidCombinations(t *testing.T) {
	type tc struct {
		name    string
		local   []string
		remote  []string
		choices map[string]string
		problem string
		ids     []string
	}
	work := `{"type":"section","id":"aaaa0010","title":"Work"}
`
	home := `{"type":"section","id":"aaaa0012","title":"Home"}
`
	for _, c := range []tc{
		{
			name:    "cycle through mixed parent choices",
			local:   []string{rejoinMeta + inbox + task("aaaa0003", "aaaa0001", "B") + task("aaaa0002", "aaaa0003", "A")},
			remote:  []string{rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A") + task("aaaa0003", "aaaa0002", "B")},
			choices: map[string]string{"aaaa0002": RejoinDevice, "aaaa0003": RejoinLibrary},
			problem: "cycle", ids: []string{"aaaa0002", "aaaa0003"},
		},
		{
			name:    "live child under archived parent",
			local:   []string{rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A") + task("aaaa0007", "aaaa0002", "child here")},
			remote:  []string{rejoinMeta + inbox, rejoinMeta + archivedTask("aaaa0002", "aaaa0001", "A")},
			choices: map[string]string{"aaaa0002": RejoinLibrary},
			problem: "parent_archived", ids: []string{"aaaa0007"},
		},
		{
			// Codex finding 1: valid on both sides, invalid in the union.
			name: "project placement invalid only in the union",
			local: []string{rejoinMeta + inbox + strings.Replace(work, `"Work"`, `"Next Actions"`, 1) + home +
				`{"type":"section","id":"aaaa0011","parent":"aaaa0012","role":"project","title":"Launch"}` + "\n"},
			remote: []string{rejoinMeta + inbox + work +
				`{"type":"section","id":"aaaa0011","parent":"aaaa0010","role":"project","title":"Launch"}` + "\n" + home},
			choices: map[string]string{"aaaa0010": RejoinDevice, "aaaa0011": RejoinLibrary},
			problem: "placement", ids: []string{"aaaa0011"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := rejoinStore(t, c.local[0], c.local[1:]...)
			remote := syncTestPair(c.remote[0], c.remote[1:]...)
			got := review(t, s, remote, c.choices, "")
			var ids []string
			for _, problem := range got.Plan.Problems {
				if problem.Reason == c.problem {
					ids = append(ids, problem.ID)
				}
			}
			if got.Plan.OK || !slices.Equal(ids, c.ids) {
				t.Fatalf("problems %+v", got.Plan.Problems)
			}
			before := s.FileSnapshot()
			result := s.RejoinJoin(RejoinRequest{ExpectedRevision: localRevision(t, s), Remote: remote, Choices: c.choices, Token: got.Token})
			if result.Status != RejoinBlocked || !sameSnapshot(before, s.FileSnapshot()) {
				t.Fatalf("join %s", result.Status)
			}
			if _, ok := s.journal().LoadRejoin(); ok {
				t.Fatal("a refused join wrote a recovery record")
			}
		})
	}
}

func TestRejoinBlocksKindMismatchAndStarterHeadings(t *testing.T) {
	s := rejoinStore(t, rejoinMeta+inbox+task("aaaa0002", "aaaa0001", "A"))
	remote := syncTestPair(rejoinMeta + inbox + `{"type":"section","id":"aaaa0002","title":"A"}` + "\n")
	got := review(t, s, remote, nil, "")
	if got.Counts.Blocked != 1 || got.Blocked[0].ID != "aaaa0002" || got.Blocked[0].Reason != "kind" || got.Plan.OK {
		t.Fatalf("%+v", got)
	}
	if result := s.RejoinJoin(RejoinRequest{ExpectedRevision: localRevision(t, s), Remote: remote, Token: got.Token}); result.Status != RejoinBlocked {
		t.Fatalf("join %s", result.Status)
	}

	// Two plain Inbox headings with different ids unify, as on first link.
	other := strings.ReplaceAll(inbox, "aaaa0001", "bbbb0001")
	s = rejoinStore(t, rejoinMeta+other+task("aaaa0002", "bbbb0001", "A"))
	remote = syncTestPair(rejoinMeta + inbox + task("aaaa0003", "aaaa0001", "B"))
	if result := join(t, s, remote, nil, ""); result.Status != MutationOK || strings.Contains(readStore(t, s), "bbbb0001") {
		t.Fatalf("starter headings: %s\n%s", result.Status, readStore(t, s))
	}
	// Two edited Inbox headings with different ids cannot be combined.
	s = rejoinStore(t, rejoinMeta+strings.Replace(other, `"title"`, `"body":"x","title"`, 1))
	remote = syncTestPair(rejoinMeta + strings.Replace(inbox, `"title"`, `"body":"y","title"`, 1))
	if got := review(t, s, remote, nil, ""); got.Plan.OK || len(got.Blocked) != 2 || got.Blocked[0].Reason != "starter_heading" {
		t.Fatalf("%+v", got.Blocked)
	}
}

func TestRejoinChoicesTokensAndPreconditions(t *testing.T) {
	local := rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A here") + task("aaaa0003", "aaaa0001", "B here")
	remote := syncTestPair(rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A there") + task("aaaa0003", "aaaa0001", "B there"))
	s := rejoinStore(t, local)
	rev := localRevision(t, s)
	for _, bad := range []map[string]string{{"aaaa0001": RejoinLibrary}, {"aaaa0002": "both"}, {"ffff0000": RejoinDevice}} {
		if got := s.RejoinReview(RejoinRequest{Remote: remote, Choices: bad}); got.Status != RejoinBadChoice {
			t.Fatalf("bad choice %v: %s", bad, got.Status)
		}
	}
	if got := s.RejoinReview(RejoinRequest{Remote: remote, Prefer: "newest"}); got.Status != RejoinBadChoice {
		t.Fatal("bad prefer accepted")
	}
	reviewed := review(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, "")
	// A join must settle every differing id explicitly or by prefer.
	unsettled := s.RejoinJoin(RejoinRequest{ExpectedRevision: rev, Remote: remote, Choices: map[string]string{"aaaa0002": RejoinDevice}, Token: reviewed.Token})
	if unsettled.Status != RejoinUnsettled || len(unsettled.Review.Differs) != 2 {
		t.Fatalf("unsettled %s", unsettled.Status)
	}
	full := map[string]string{"aaaa0002": RejoinDevice, "aaaa0003": RejoinLibrary}
	changed := map[string]string{"aaaa0002": RejoinDevice, "aaaa0003": RejoinDevice}
	if got := s.RejoinJoin(RejoinRequest{ExpectedRevision: rev, Remote: remote, Choices: changed, Token: reviewed.Token}); got.Status != RejoinReviewStale {
		t.Fatalf("changed choices with old token: %s", got.Status)
	}
	if got := s.RejoinJoin(RejoinRequest{ExpectedRevision: "stale", Remote: remote, Choices: full, Token: reviewed.Token}); got.Status != MutationStale {
		t.Fatalf("stale local: %s", got.Status)
	}
	// Prefer settles the rest; the review token agrees with the join.
	preferred := review(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, RejoinLibrary)
	if !slices.Equal([]string{preferred.Differs[0].Choice, preferred.Differs[1].Choice}, []string{RejoinDevice, RejoinLibrary}) {
		t.Fatalf("%+v", preferred.Differs)
	}
	if got := s.RejoinJoin(RejoinRequest{ExpectedRevision: rev, Remote: remote, Choices: full, Token: preferred.Token}); got.Status != MutationOK {
		t.Fatalf("join %s", got.Status)
	}
	// A different library since the review is stale too.
	s = rejoinStore(t, local)
	other := syncTestPair(remote.Live + task("aaaa0004", "aaaa0001", "new"))
	token := review(t, s, remote, full, "").Token
	if got := s.RejoinJoin(RejoinRequest{ExpectedRevision: rev, Remote: other, Choices: full, Token: token}); got.Status != RejoinReviewStale {
		t.Fatalf("moved library: %s", got.Status)
	}
	// Detail ships both values only for the listed ids.
	detailed := s.RejoinReview(RejoinRequest{Remote: remote, Detail: []string{"aaaa0002"}})
	if values := detailed.Review.Detail["aaaa0002"]["title"]; string(values.Library) != `"A there"` || string(values.Device) != `"A here"` || len(detailed.Review.Detail) != 1 {
		t.Fatalf("%+v", detailed.Review.Detail)
	}
}

func TestRejoinArchiveMovesInBothDirectionsInstallInTwoSteps(t *testing.T) {
	// A is archived in the library and live here; B the other way round.
	local := rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A")
	localArchive := rejoinMeta + archivedTask("aaaa0003", "aaaa0001", "B")
	remote := syncTestPair(rejoinMeta+inbox+task("aaaa0003", "aaaa0001", "B"), rejoinMeta+archivedTask("aaaa0002", "aaaa0001", "A"))
	choices := map[string]string{"aaaa0002": RejoinLibrary, "aaaa0003": RejoinLibrary}

	s := rejoinStore(t, local, localArchive)
	got := review(t, s, remote, choices, "")
	if !got.Plan.OK || got.Differs[0].Fields[0] != "source" {
		t.Fatalf("%+v", got)
	}
	before := s.FileSnapshot()
	steps := 0
	rejoinStepHook = func() bool {
		steps++
		// The first step applied the archive-to-live move and withheld the
		// other: both tasks are live and the library is valid.
		assertValid(t, s)
		if !strings.Contains(readStore(t, s), `"id":"aaaa0002"`) || !strings.Contains(readStore(t, s), `"id":"aaaa0003"`) {
			t.Fatalf("intermediate:\n%s", readStore(t, s))
		}
		return true
	}
	defer func() { rejoinStepHook = nil }()
	result := s.RejoinJoin(RejoinRequest{ExpectedRevision: revisionOfSnapshot(before), Remote: remote, Choices: choices, Token: got.Token})
	if result.Status != MutationOK || steps != 1 || result.Pair.Revision != remote.Revision {
		t.Fatalf("join %s steps %d", result.Status, steps)
	}
	assertValid(t, s)
	index := s.journal().Load()
	if len(index.States) != 3 || index.SyncBlocked() {
		t.Fatalf("each step is a sync checkpoint: %+v", index)
	}
	for _, state := range index.States[1:] {
		if *state.Label != journal.SyncCheckpoint {
			t.Fatal("step not a checkpoint")
		}
	}

	// An interruption between the steps leaves a valid library and the
	// recovery record of both originals.
	s = rejoinStore(t, local, localArchive)
	rejoinStepHook = func() bool { return false }
	if result := join(t, s, remote, choices, ""); result.Status != MutationUnavailable {
		t.Fatalf("interrupted join %s", result.Status)
	}
	assertValid(t, s)
	entry, ok := s.journal().LoadRejoin()
	if !ok {
		t.Fatal("no recovery record after interruption")
	}
	if pre, ok := s.journal().RejoinContent(entry.Local); !ok || !pre.Equal(before) {
		t.Fatal("recovery record lost the device library")
	}
	rejoinStepHook = nil
	// The device reviews again from the intermediate library and finishes.
	if result := join(t, s, remote, map[string]string{"aaaa0002": RejoinLibrary}, ""); result.Status != MutationOK || result.Pair.Revision != remote.Revision {
		t.Fatalf("rejoin after interruption %s", result.Status)
	}
}

func TestRejoinRecoveryRecordPrecedesTheFirstWrite(t *testing.T) {
	s := rejoinStore(t, rejoinMeta+inbox+task("aaaa0002", "aaaa0001", "A here"))
	remote := syncTestPair(rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A there"))
	token := review(t, s, remote, map[string]string{"aaaa0002": RejoinLibrary}, "").Token
	sawRecord := false
	restore := atomic.SetWriteHook(func(path, content string) error {
		if path == s.org || path == atomic.Resolve(s.org) {
			_, sawRecord = s.journal().LoadRejoin()
		}
		return atomic.WriteDirect(path, content)
	})
	defer restore()
	result := s.RejoinJoin(RejoinRequest{ExpectedRevision: localRevision(t, s), Remote: remote, Choices: map[string]string{"aaaa0002": RejoinLibrary}, Token: token})
	if result.Status != MutationOK || !sawRecord {
		t.Fatalf("join %s, record before write %v", result.Status, sawRecord)
	}
}

func TestRejoinUnchangedDeviceStillRecordsTheLibrary(t *testing.T) {
	local := rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A here")
	remote := syncTestPair(rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A there"))
	s := rejoinStore(t, local)
	result := join(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, "")
	if result.Status != MutationNoChange || readStore(t, s) != local {
		t.Fatalf("join %s", result.Status)
	}
	entry, ok := s.journal().LoadRejoin()
	library, readable := s.journal().RejoinContent(entry.Library)
	if !ok || !readable || *library.Org != remote.Live || entry.Device[0] != "aaaa0002" {
		t.Fatal("losing library version not recorded")
	}
	// The recovery blobs outlive ordinary history pruning.
	if !s.journal().Barrier(s.FileSnapshot()) {
		t.Fatal("barrier")
	}
	if _, readable := s.journal().RejoinContent(entry.Library); !readable {
		t.Fatal("journal pruning dropped the recovery record's blobs")
	}
}

func TestRejoinUndoRestoresThisDeviceOnly(t *testing.T) {
	local := rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A")
	localArchive := rejoinMeta + archivedTask("aaaa0003", "aaaa0001", "B")
	remote := syncTestPair(rejoinMeta+inbox+task("aaaa0003", "aaaa0001", "B")+task("aaaa0004", "aaaa0001", "C"), rejoinMeta+archivedTask("aaaa0002", "aaaa0001", "A"))
	s := rejoinStore(t, local, localArchive)
	before := s.FileSnapshot()
	result := join(t, s, remote, nil, RejoinLibrary)
	if result.Status != MutationOK {
		t.Fatalf("join %s", result.Status)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryEmpty {
		t.Fatal("ordinary undo crossed the join")
	}
	info, status := s.RejoinRecord()
	if status != MutationOK || !info.UndoAvailable || info.ID != result.Record || info.LibraryChosen != 2 {
		t.Fatalf("%+v %s", info, status)
	}
	if got := s.RejoinRestore("ffffffffffffffff", result.Pair.Revision); got.Status != RejoinMissing {
		t.Fatalf("wrong id %s", got.Status)
	}
	if got := s.RejoinRestore(result.Record, "stale"); got.Status != MutationStale {
		t.Fatalf("stale if_match %s", got.Status)
	}
	restored := s.RejoinRestore(result.Record, result.Pair.Revision)
	if restored.Status != MutationOK || !s.FileSnapshot().Equal(before) || restored.Pair.Revision != revisionOfSnapshot(before) {
		t.Fatalf("restore %s", restored.Status)
	}
	assertValid(t, s)
	index := s.journal().Load()
	if index.SyncBlocked() || *index.States[index.Cursor].Label != journal.SyncCheckpoint {
		t.Fatal("restore is not a protected checkpoint")
	}
	if status, _ := s.HistoryStep(-1); status != HistoryEmpty {
		t.Fatal("ordinary undo reversed the restore")
	}
	if status, _ := s.HistoryStep(1); status == HistoryOK {
		t.Fatal("redo replayed the join")
	}
	if info, _ := s.RejoinRecord(); info.UndoAvailable || info.Restored == "" {
		t.Fatal("undo still offered after restore")
	}
	// Rejoining after Undo starts from a clean state.
	if again := join(t, s, remote, nil, RejoinLibrary); again.Status != MutationOK {
		t.Fatalf("rejoin after restore %s", again.Status)
	}

	// An edit since the join withdraws Undo.
	s = rejoinStore(t, local, localArchive)
	result = join(t, s, remote, nil, RejoinLibrary)
	if created := s.CreateTask(CreateCommand{Title: "later"}, "2026-06-10"); created.Status != MutationOK {
		t.Fatalf("edit %s", created.Status)
	}
	if info, _ := s.RejoinRecord(); info.UndoAvailable {
		t.Fatal("undo offered after an edit")
	}
	if got := s.RejoinRestore(result.Record, localRevision(t, s)); got.Status != MutationStale {
		t.Fatalf("restore after edit %s", got.Status)
	}
}

// Generated libraries cover every class: identical, device only, library
// only, differing (content and source) and blocked. Whatever the choices, a
// join either installs a valid union taking every differing record whole from
// the chosen side, or refuses without touching the files; Undo restores the
// device exactly.
func TestRejoinGeneratedLibraries(t *testing.T) {
	rng := rand.New(rand.NewSource(0x3ddaf5))
	classes := map[string]int{}
	rejoinStepHook = func() bool { classes["two_step"]++; return true }
	defer func() { rejoinStepHook = nil }()
	for trial := range 120 {
		const shared = 6
		var common []string
		for i := range shared {
			common = append(common, fmt.Sprintf("aaaa%04x", 0x10+i))
		}
		type row struct {
			title, parent string
			archived      bool
			section       bool
			absent        bool
		}
		build := func(rows map[string]row, order []string) (string, *string) {
			live, archive := rejoinMeta+inbox, rejoinMeta
			hasArchive := false
			var visit func(parent string)
			visit = func(parent string) {
				for _, id := range order {
					r := rows[id]
					if r.absent || r.archived || r.parent != parent {
						continue
					}
					if r.section {
						live += `{"type":"section","id":"` + id + `","parent":"aaaa0001","title":"` + r.title + `"}` + "\n"
					} else {
						live += task(id, r.parent, r.title)
					}
					visit(id)
				}
			}
			visit("aaaa0001")
			for _, id := range order {
				if r := rows[id]; !r.absent && r.archived {
					archive += archivedTask(id, "aaaa0001", r.title)
					hasArchive = true
				}
			}
			if !hasArchive {
				return live, nil
			}
			return live, &archive
		}
		side := func(prefix string) (map[string]row, []string) {
			rows := map[string]row{}
			order := slices.Clone(common)
			rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
			for _, id := range common {
				r := row{title: "T" + id, parent: "aaaa0001"}
				switch rng.Intn(8) {
				case 0:
					r.title += prefix
				case 1:
					r.archived = true
				case 2:
					r.absent = true
				case 3:
					r.section = rng.Intn(3) == 0
				case 4, 5:
					// A subtask of another shared task (cycles possible).
					r.parent = common[rng.Intn(shared)]
				}
				rows[id] = r
			}
			for i := range rng.Intn(3) {
				id := fmt.Sprintf("%s%04x", prefix, i)
				parent := "aaaa0001"
				if rng.Intn(2) == 0 {
					parent = common[rng.Intn(shared)]
				}
				rows[id] = row{title: "N" + id, parent: parent}
				order = append(order, id)
			}
			// Each side must be valid on its own: a subtask only under a live
			// task, with no cycle.
			for _, id := range order {
				r := rows[id]
				seen := map[string]bool{id: true}
				for at := r.parent; at != "aaaa0001"; {
					p, ok := rows[at]
					if !ok || seen[at] || p.absent || p.section || p.archived || r.section || r.archived {
						r.parent = "aaaa0001"
						rows[id] = r
						break
					}
					seen[at] = true
					at = p.parent
				}
			}
			return rows, order
		}
		localRows, localOrder := side("dddd")
		remoteRows, remoteOrder := side("eeee")
		localLive, localArchive := build(localRows, localOrder)
		remoteLive, remoteArchive := build(remoteRows, remoteOrder)
		var s *Store
		if localArchive != nil {
			s = rejoinStore(t, localLive, *localArchive)
		} else {
			s = rejoinStore(t, localLive)
		}
		var remote SyncPair
		if remoteArchive != nil {
			remote = syncTestPair(remoteLive, *remoteArchive)
		} else {
			remote = syncTestPair(remoteLive)
		}
		if _, ok := s.syncInput(remote); !ok {
			t.Fatalf("trial %d: generated an invalid library", trial)
		}
		if _, ok := s.syncInput(syncPairFrom(s.FileSnapshot())); !ok {
			t.Fatalf("trial %d: generated an invalid device", trial)
		}
		before := s.FileSnapshot()
		first := review(t, s, remote, nil, "")
		choices := map[string]string{}
		for _, d := range first.Differs {
			choices[d.ID] = []string{RejoinLibrary, RejoinDevice}[rng.Intn(2)]
		}
		got := review(t, s, remote, choices, "")
		classes["identical"] += min(got.Counts.Identical, 1)
		classes["device_only"] += min(got.Counts.DeviceOnly, 1)
		classes["library_only"] += min(got.Counts.LibraryOnly, 1)
		classes["differs"] += min(got.Counts.Differs, 1)
		classes["blocked"] += min(got.Counts.Blocked, 1)
		result := s.RejoinJoin(RejoinRequest{ExpectedRevision: revisionOfSnapshot(before), Remote: remote, Choices: choices, Token: got.Token})
		if !got.Plan.OK {
			classes["refused"]++
			if result.Status != RejoinBlocked || !sameSnapshot(before, s.FileSnapshot()) {
				t.Fatalf("trial %d: refused plan joined: %s", trial, result.Status)
			}
			continue
		}
		classes["joined"]++
		if result.Status != MutationOK && result.Status != MutationNoChange {
			t.Fatalf("trial %d: ok plan failed: %s %+v", trial, result.Status, got.Plan)
		}
		assertValid(t, s)
		after := s.FileSnapshot()
		text := *after.Org
		if after.Archive != nil {
			text += *after.Archive
		}
		for _, d := range got.Differs {
			from := remote.Live
			if remote.Archive != nil {
				from += *remote.Archive
			}
			if choices[d.ID] == RejoinDevice {
				from = localLive
				if localArchive != nil {
					from += *localArchive
				}
			}
			if rejoinLine(text, d.ID) != rejoinLine(from, d.ID) {
				t.Fatalf("trial %d: %s not whole from %s", trial, d.ID, choices[d.ID])
			}
		}
		every := map[string]bool{}
		for _, id := range append(append(rejoinIDs(localLive), rejoinIDs(remoteLive)...), rejoinIDsOptional(localArchive, remoteArchive)...) {
			every[id] = true
		}
		got2 := rejoinIDs(text)
		if len(got2) != len(every) {
			t.Fatalf("trial %d: union has %d ids, want %d", trial, len(got2), len(every))
		}
		if result.Status == MutationOK {
			if restored := s.RejoinRestore(result.Record, result.Pair.Revision); restored.Status != MutationOK || !s.FileSnapshot().Equal(before) {
				t.Fatalf("trial %d: undo %s", trial, restored.Status)
			}
			assertValid(t, s)
		}
	}
	t.Logf("classes %v", classes)
	for _, class := range []string{"identical", "device_only", "library_only", "differs", "blocked", "refused", "joined", "two_step"} {
		if classes[class] == 0 {
			t.Fatalf("generator never produced %s: %v", class, classes)
		}
	}
}

func rejoinIDsOptional(texts ...*string) []string {
	var out []string
	for _, text := range texts {
		if text != nil {
			out = append(out, rejoinIDs(*text)...)
		}
	}
	return out
}

// Codex review P2: a join that leaves this device unchanged is still a sync
// boundary. Without the checkpoint, undoing the edit before the join would
// delete a task the join just uploaded, with SyncBlocked still false.
func TestRejoinUnchangedDeviceIsStillACheckpoint(t *testing.T) {
	s := rejoinStore(t, rejoinMeta+inbox+task("aaaa0002", "aaaa0001", "A here"))
	created := s.CreateTask(CreateCommand{Title: "mine"}, "2026-06-10")
	if created.Status != MutationOK {
		t.Fatalf("create %s", created.Status)
	}
	remote := syncTestPair(rejoinMeta + inbox + task("aaaa0002", "aaaa0001", "A there"))
	before := readStore(t, s)
	if result := join(t, s, remote, map[string]string{"aaaa0002": RejoinDevice}, ""); result.Status != MutationNoChange || result.Pair.Revision == remote.Revision {
		t.Fatalf("join %s", result.Status)
	}
	if status, _ := s.HistoryStep(-1); status != HistoryEmpty || readStore(t, s) != before {
		t.Fatalf("ordinary undo crossed an unchanged join: %s", status)
	}
	if s.journal().Load().SyncBlocked() {
		t.Fatal("the checkpoint tripped the legacy-undo guard")
	}
}

// Codex review P2: the intermediate library of a two-step install keeps a
// live project the goal archives; applying the goal's rename of its parent
// to a saved list there would checkpoint a misplaced project.
func TestRejoinIntermediateKeepsTheSectionModelValid(t *testing.T) {
	work := `{"type":"section","id":"aaaa0010","title":"Work"}` + "\n"
	project := `{"type":"section","id":"aaaa0011","parent":"aaaa0010","role":"project","title":"Launch"}` + "\n"
	archivedProject := `{"type":"section","id":"aaaa0011","role":"project","title":"Launch","archived":"2026-06-02","archived_parent":"aaaa0010"}` + "\n"
	renamed := strings.Replace(work, `"Work"`, `"Next Actions"`, 1)
	s := rejoinStore(t, rejoinMeta+inbox+work+project, rejoinMeta+archivedTask("aaaa0003", "aaaa0001", "B"))
	remote := syncTestPair(rejoinMeta+inbox+task("aaaa0003", "aaaa0001", "B")+renamed, rejoinMeta+archivedProject)
	got := review(t, s, remote, nil, RejoinLibrary)
	if !got.Plan.OK {
		t.Fatalf("plan %+v", got.Plan)
	}
	steps := 0
	rejoinStepHook = func() bool {
		steps++
		live := readStore(t, s)
		if problems := outline.Problems(record.Parse([]byte(live)).Records); len(problems) > 0 {
			t.Fatalf("intermediate breaks the section model: %v\n%s", problems, live)
		}
		assertValid(t, s)
		return true
	}
	defer func() { rejoinStepHook = nil }()
	result := s.RejoinJoin(RejoinRequest{ExpectedRevision: localRevision(t, s), Remote: remote, Prefer: RejoinLibrary, Token: got.Token})
	if result.Status != MutationOK || steps != 1 || result.Pair.Revision != remote.Revision {
		t.Fatalf("join %s steps %d", result.Status, steps)
	}
}
