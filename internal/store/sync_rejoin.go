package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/outline"
	"github.com/marcus/tasks/internal/ranks"
	"github.com/marcus/tasks/internal/record"
)

// Reviewed rejoin (td-3ddaf5). Two libraries that share history but no
// remembered base cannot go through the three-way merge: a shared id with
// different content looks like two additions of one id. A rejoin instead
// builds the union of both libraries directly, taking each differing record
// whole from the side the person chose, orders it explicitly, validates it as
// a fresh pair and installs it in at most two one-direction steps after a
// durable recovery record of both original libraries.

// The two sides a person chooses between.
const (
	RejoinLibrary = "library"
	RejoinDevice  = "device"
)

// Rejoin outcomes beyond the shared mutation statuses.
const (
	// RejoinUnsettled: a differing record has no choice.
	RejoinUnsettled MutationStatus = "rejoin_unsettled"
	// RejoinBlocked: the plan cannot commit (blocked ids or problems).
	RejoinBlocked MutationStatus = "rejoin_blocked"
	// RejoinReviewStale: the choices or libraries differ from the review.
	RejoinReviewStale MutationStatus = "review_stale"
	// RejoinBadChoice: a choice names an id that does not differ or an
	// unknown side.
	RejoinBadChoice MutationStatus = "invalid_choice"
	// RejoinMissing: no recovery record, or not the one named.
	RejoinMissing MutationStatus = "rejoin_missing"
)

// RejoinVersion describes one side's copy of a differing record.
type RejoinVersion struct {
	Title   string `json:"title"`
	Project string `json:"project"`
	Source  Source `json:"source"`
	Updated string `json:"updated"`
}

// RejoinDiffer is one id present on both sides with different content.
// Fields names what differs: record keys, plus "source" when the record is
// live on one side and archived on the other. `updated` and `ranks` alone are
// never a difference.
type RejoinDiffer struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Library   RejoinVersion `json:"library"`
	Device    RejoinVersion `json:"device"`
	Fields    []string      `json:"fields"`
	Suggested string        `json:"suggested"`
	Choice    string        `json:"choice,omitempty"`
}

// RejoinIssue names an id the plan cannot place, or cannot join at all.
type RejoinIssue struct {
	ID      string `json:"id"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// RejoinCounts are the review's summary counts.
type RejoinCounts struct {
	Identical   int `json:"identical"`
	Differs     int `json:"differs"`
	DeviceOnly  int `json:"device_only"`
	LibraryOnly int `json:"library_only"`
	Blocked     int `json:"blocked"`
}

// RejoinPlanSummary says whether the resolved choices commit.
type RejoinPlanSummary struct {
	OK             bool          `json:"ok"`
	Problems       []RejoinIssue `json:"problems"`
	Combined       int           `json:"combined"`
	WillUpload     bool          `json:"will_upload"`
	ChangesDevice  bool          `json:"changes_device"`
	TargetRevision string        `json:"target_revision,omitempty"`
}

// RejoinFieldValues are both values of one differing field. A missing field
// is JSON null; "source" carries the source names.
type RejoinFieldValues struct {
	Library json.RawMessage `json:"library"`
	Device  json.RawMessage `json:"device"`
}

// RejoinReview is the read-only answer to a review.
type RejoinReview struct {
	Counts  RejoinCounts                            `json:"counts"`
	Differs []RejoinDiffer                          `json:"differs"`
	Blocked []RejoinIssue                           `json:"blocked"`
	Plan    RejoinPlanSummary                       `json:"plan"`
	Token   string                                  `json:"token"`
	Detail  map[string]map[string]RejoinFieldValues `json:"detail,omitempty"`
}

// RejoinRequest is a review or a join. Choices map a differing id to
// "library" or "device"; Prefer settles every differing id without its own
// choice. A review pre-selects the newer edit for the rest; a join refuses
// them.
type RejoinRequest struct {
	ExpectedRevision string
	Remote           SyncPair
	Choices          map[string]string
	Prefer           string
	Token            string
	Detail           []string
}

// RejoinResult carries a review, a join's resulting pair or a refusal. For a
// refusal Review still holds the differs, blocked ids and problems.
type RejoinResult struct {
	Status MutationStatus
	Review RejoinReview
	Pair   SyncPair
	Record string
	Detail string
}

// RejoinRecordInfo describes the latest recovery record for Undo.
type RejoinRecordInfo struct {
	ID              string `json:"id"`
	Created         string `json:"created"`
	LocalRevision   string `json:"local_revision"`
	LibraryRevision string `json:"library_revision"`
	TargetRevision  string `json:"target_revision"`
	DeviceChosen    int    `json:"device_chosen"`
	LibraryChosen   int    `json:"library_chosen"`
	Restored        string `json:"restored,omitempty"`
	UndoAvailable   bool   `json:"undo_available"`
}

// -- plan ---------------------------------------------------------------------

type rejoinPick struct {
	row     record.Record
	archive bool
	side    string
}

type rejoinIndex struct {
	rows    map[string]record.Record
	sources map[string]Source
	order   []string
}

func indexRejoin(lib syncLibrary) rejoinIndex {
	index := rejoinIndex{rows: recordsByID(lib.live), sources: lib.sources()}
	maps.Copy(index.rows, recordsByID(lib.archive))
	index.order = append(idsOf(lib.live), idsOf(lib.archive)...)
	return index
}

type rejoinPlan struct {
	review   RejoinReview
	resolved map[string]string
	target   journal.Snapshot
	mid      *journal.Snapshot
	ok       bool
	settled  bool
}

// planRejoin is the one pure function behind review and join. suggest fills
// unchosen differing ids with the newer edit (review); without it they stay
// unsettled (join).
func (s *Store) planRejoin(current journal.Snapshot, local, remote syncLibrary, remotePair SyncPair, request RejoinRequest, suggest bool) (rejoinPlan, MutationStatus) {
	var plan rejoinPlan
	review := &plan.review
	review.Differs, review.Blocked = []RejoinDiffer{}, []RejoinIssue{}
	review.Plan.Problems = []RejoinIssue{}
	if request.Prefer != "" && request.Prefer != RejoinLibrary && request.Prefer != RejoinDevice {
		return plan, RejoinBadChoice
	}

	empty := syncLibrary{live: []record.Record{metaRecord()}}
	if !unifyStarterHeadings(empty, local, remote) {
		for _, id := range starterHeadingIDs(local, remote) {
			review.Blocked = append(review.Blocked, RejoinIssue{id, "starter_heading", "The Inbox or Projects heading differs in a way that cannot be combined."})
		}
	}
	l, r := indexRejoin(local), indexRejoin(remote)
	localKinds, remoteKinds := outline.Kinds(local.live), outline.Kinds(remote.live)
	blocked := map[string]bool{}
	for _, issue := range review.Blocked {
		blocked[issue.ID] = true
	}
	differs := map[string]RejoinDiffer{}
	var differOrder []string
	for _, id := range r.order {
		here, ok := l.rows[id]
		if !ok || blocked[id] {
			continue
		}
		there := r.rows[id]
		if here.String("type") != there.String("type") {
			review.Blocked = append(review.Blocked, RejoinIssue{id, "kind", "This id is a " + here.String("type") + " on this device and a " + there.String("type") + " in the library."})
			blocked[id] = true
			continue
		}
		fields, ok := rejoinFields(there, here, r.sources[id], l.sources[id])
		if !ok {
			review.Blocked = append(review.Blocked, RejoinIssue{id, "unreadable", "This record cannot be compared."})
			blocked[id] = true
			continue
		}
		if len(fields) == 0 {
			review.Counts.Identical++
			continue
		}
		suggested := RejoinLibrary
		if here.String("updated") > there.String("updated") {
			suggested = RejoinDevice
		}
		differs[id] = RejoinDiffer{
			ID: id, Kind: there.String("type"), Fields: fields, Suggested: suggested,
			Library: rejoinVersion(remoteKinds, r, id), Device: rejoinVersion(localKinds, l, id),
		}
		differOrder = append(differOrder, id)
	}
	for _, id := range l.order {
		if _, ok := r.rows[id]; !ok && !blocked[id] {
			review.Counts.DeviceOnly++
		}
	}
	for _, id := range r.order {
		if _, ok := l.rows[id]; !ok && !blocked[id] {
			review.Counts.LibraryOnly++
		}
	}
	review.Counts.Differs = len(differs)
	review.Counts.Blocked = len(review.Blocked)

	for id, side := range request.Choices {
		if _, ok := differs[id]; !ok || (side != RejoinLibrary && side != RejoinDevice) {
			return plan, RejoinBadChoice
		}
	}
	for _, id := range request.Detail {
		if _, ok := differs[id]; !ok {
			return plan, RejoinBadChoice
		}
	}
	plan.resolved = map[string]string{}
	plan.settled = true
	for _, id := range differOrder {
		row := differs[id]
		switch {
		case request.Choices[id] != "":
			row.Choice = request.Choices[id]
		case request.Prefer != "":
			row.Choice = request.Prefer
		case suggest:
			row.Choice = row.Suggested
		default:
			plan.settled = false
		}
		if row.Choice != "" {
			plan.resolved[id] = row.Choice
		}
		review.Differs = append(review.Differs, row)
	}
	review.Token = rejoinToken(revisionOfSnapshot(current), remotePair.Revision, plan.resolved)
	if len(request.Detail) > 0 {
		review.Detail = map[string]map[string]RejoinFieldValues{}
		for _, id := range request.Detail {
			review.Detail[id] = rejoinDetail(r.rows[id], l.rows[id], r.sources[id], l.sources[id], differs[id].Fields)
		}
	}
	if !plan.settled || len(review.Blocked) > 0 {
		return plan, MutationOK
	}

	picks := map[string]rejoinPick{}
	for id, row := range l.rows {
		picks[id] = rejoinPick{row, l.sources[id] == SourceArchive, RejoinDevice}
	}
	for id, row := range r.rows {
		if _, here := l.rows[id]; here {
			if _, differ := differs[id]; differ && plan.resolved[id] == RejoinDevice {
				continue
			}
		}
		picks[id] = rejoinPick{row, r.sources[id] == SourceArchive, RejoinLibrary}
	}
	target, unplaced := arrangeRejoin(picks, remote, local)
	for _, id := range unplaced {
		review.Plan.Problems = append(review.Plan.Problems, unplacedIssue(id, picks))
	}
	if len(unplaced) == 0 {
		review.Plan.Problems = append(review.Plan.Problems, s.rejoinCheck(target, local, remote)...)
	}
	sortIssues(review.Plan.Problems)
	if len(review.Plan.Problems) > 0 {
		return plan, MutationOK
	}

	plan.target = rejoinSnapshot(target, remotePair, current)
	review.Plan.Combined = len(idsOf(target.live)) + len(idsOf(target.archive))
	targetRevision := revisionOfSnapshot(plan.target)
	review.Plan.TargetRevision = targetRevision
	review.Plan.WillUpload = targetRevision != remotePair.Revision
	review.Plan.ChangesDevice = targetRevision != revisionOfSnapshot(current)
	before, ok := s.syncInput(syncPairFrom(current))
	if !ok {
		return plan, MutationStoreInvalid
	}
	mid, staged, ok := s.stageRejoin(before, target)
	if !ok {
		review.Plan.Problems = append(review.Plan.Problems, RejoinIssue{"", "install", "These choices move tasks into and out of the archive in a way that cannot be installed safely."})
		return plan, MutationOK
	}
	if staged {
		snapshot := snapshotOf(mid)
		plan.mid = &snapshot
	}
	review.Plan.OK = true
	plan.ok = true
	return plan, MutationOK
}

// rejoinFields lists what differs between the library's and this device's
// copy of one record. Spelling-only checklist and ranks differences, ranks
// themselves and `updated` are not differences.
func rejoinFields(library, device record.Record, libSource, devSource Source) ([]string, bool) {
	left, ok := comparableFields(library)
	if !ok {
		return nil, false
	}
	right, ok := comparableFields(device)
	if !ok {
		return nil, false
	}
	for _, fields := range []map[string]string{left, right} {
		canonicalChecklistField(fields)
		delete(fields, ranks.Field)
		delete(fields, "updated")
		delete(fields, record.LineKey)
	}
	all := maps.Clone(left)
	maps.Copy(all, right)
	keys := slices.Sorted(maps.Keys(all))
	var out []string
	moved := libSource != devSource
	for _, key := range keys {
		if left[key] == right[key] {
			continue
		}
		// A move between files implies the archive stamps and, for an archived
		// root, the parent recorded as archived_parent.
		if moved && (key == "archived" || key == "archived_parent") {
			continue
		}
		if moved && key == "parent" && archivedParentMatches(library, device) {
			continue
		}
		out = append(out, key)
	}
	if moved {
		out = append([]string{"source"}, out...)
	}
	return out, true
}

func archivedParentMatches(a, b record.Record) bool {
	if a.Has("archived_parent") {
		a, b = b, a
	}
	want := b.String("archived_parent")
	if want == "root" {
		want = ""
	}
	return b.Has("archived_parent") && a.String("parent") == want
}

func rejoinDetail(library, device record.Record, libSource, devSource Source, fields []string) map[string]RejoinFieldValues {
	out := map[string]RejoinFieldValues{}
	value := func(row record.Record, key string) json.RawMessage {
		if raw, ok := row.Get(key); ok {
			return raw
		}
		return json.RawMessage("null")
	}
	for _, key := range fields {
		if key == "source" {
			out[key] = RejoinFieldValues{record.RawString(string(libSource)), record.RawString(string(devSource))}
			continue
		}
		out[key] = RejoinFieldValues{value(library, key), value(device, key)}
	}
	return out
}

// rejoinVersion names the nearest project around a record on one side, or
// the nearest section when it is in no project.
func rejoinVersion(kinds map[string]string, index rejoinIndex, id string) RejoinVersion {
	row := index.rows[id]
	project, section := "", ""
	seen := map[string]bool{id: true}
	for current := row; ; {
		parent := current.String("parent")
		if parent == "" {
			parent = current.String("archived_parent")
		}
		next, ok := index.rows[parent]
		if parent == "" || !ok || seen[parent] {
			break
		}
		seen[parent] = true
		if next.String("type") == "section" {
			if section == "" {
				section = next.String("title")
			}
			if kinds[parent] == outline.Project || outline.Marked(next) {
				project = next.String("title")
				break
			}
		}
		current = next
	}
	if project == "" {
		project = section
	}
	return RejoinVersion{Title: row.String("title"), Project: project, Source: index.sources[id], Updated: row.String("updated")}
}

func starterHeadingIDs(sides ...syncLibrary) []string {
	seen := map[string]bool{}
	var out []string
	for _, side := range sides {
		for _, row := range side.live {
			title := row.String("title")
			if row.String("type") == "section" && !row.Truthy("parent") && (outline.InboxTitle(title) || outline.ProjectsTitle(title)) && !seen[row.String("id")] {
				seen[row.String("id")] = true
				out = append(out, row.String("id"))
			}
		}
	}
	return out
}

func rejoinToken(localRevision, remoteRevision string, resolved map[string]string) string {
	var text strings.Builder
	text.WriteString("rejoin/1\n" + localRevision + "\n" + remoteRevision + "\n")
	for _, id := range slices.Sorted(maps.Keys(resolved)) {
		text.WriteString(id + "=" + resolved[id] + "\n")
	}
	digest := sha256.Sum256([]byte(text.String()))
	return hex.EncodeToString(digest[:])
}

func sortIssues(issues []RejoinIssue) {
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].ID != issues[j].ID {
			return issues[i].ID < issues[j].ID
		}
		return issues[i].Reason < issues[j].Reason
	})
}

// -- order --------------------------------------------------------------------

// arrangeRejoin lays out picked records as two files in DFS pre-order. Per
// parent, the backbone's order of its ids comes first; ids only the other
// side places there follow their nearest preceding sibling in that side's
// order, or lead the parent when none precedes them. Picks no root reaches
// (a cycle, a live child of an archived parent) are returned unplaced.
func arrangeRejoin(picks map[string]rejoinPick, backbone, other syncLibrary) (syncLibrary, []string) {
	var unplaced []string
	live, missed := arrangeFile(picks, false, backbone.live, other.live)
	unplaced = append(unplaced, missed...)
	out := syncLibrary{live: live}
	wantArchive := backbone.archive != nil || other.archive != nil
	for _, pick := range picks {
		wantArchive = wantArchive || pick.archive
	}
	if wantArchive {
		archive, missed := arrangeFile(picks, true, backbone.archive, other.archive)
		unplaced = append(unplaced, missed...)
		out.archive = archive
	}
	sort.Strings(unplaced)
	return out, unplaced
}

func arrangeFile(picks map[string]rejoinPick, archive bool, backbone, other []record.Record) ([]record.Record, []string) {
	group := func(rows []record.Record) map[string][]string {
		out := map[string][]string{}
		for _, row := range rows {
			id := row.String("id")
			pick, ok := picks[id]
			if id == "" || !ok || pick.archive != archive || pick.row.String("parent") != row.String("parent") {
				continue
			}
			out[row.String("parent")] = append(out[row.String("parent")], id)
		}
		return out
	}
	back, mine := group(backbone), group(other)
	meta := metaRecord()
	for _, rows := range [][]record.Record{other, backbone} {
		if len(rows) > 0 && rows[0].String("type") == "meta" {
			meta = rows[0]
		}
	}
	children := func(parent string) []string {
		order := slices.Clone(back[parent])
		onBack := map[string]bool{}
		for _, id := range order {
			onBack[id] = true
		}
		at := -1
		for _, id := range mine[parent] {
			if onBack[id] {
				at = slices.Index(order, id)
				continue
			}
			order = slices.Insert(order, at+1, id)
			at++
		}
		return order
	}
	out := []record.Record{meta}
	placed := map[string]bool{}
	var visit func(string)
	visit = func(parent string) {
		for _, id := range children(parent) {
			if placed[id] {
				continue
			}
			placed[id] = true
			out = append(out, picks[id].row)
			visit(id)
		}
	}
	visit("")
	var missed []string
	for id, pick := range picks {
		if pick.archive == archive && !placed[id] {
			missed = append(missed, id)
		}
	}
	return out, missed
}

func unplacedIssue(id string, picks map[string]rejoinPick) RejoinIssue {
	pick := picks[id]
	parent := pick.row.String("parent")
	up, ok := picks[parent]
	switch {
	case !ok:
		return RejoinIssue{id, "parent_missing", "Its parent is not in either library."}
	case up.archive && !pick.archive:
		return RejoinIssue{id, "parent_archived", "It would be active under an archived parent."}
	case !up.archive && pick.archive:
		return RejoinIssue{id, "parent_live", "It would be archived under an active parent."}
	}
	seen := map[string]bool{id: true}
	for current := parent; current != ""; {
		if seen[current] {
			return RejoinIssue{id, "cycle", "These choices would place it under itself."}
		}
		seen[current] = true
		next, ok := picks[current]
		if !ok {
			break
		}
		current = next.row.String("parent")
	}
	return RejoinIssue{id, "parent_unplaced", "Its parent cannot be placed with these choices."}
}

// rejoinCheck validates the arranged union as a fresh pair: the record check
// on both files, and the section model against the two real libraries with no
// ancestry exemption.
func (s *Store) rejoinCheck(target, local, remote syncLibrary) []RejoinIssue {
	var issues []RejoinIssue
	for _, rows := range [][]record.Record{target.live, target.archive} {
		if rows == nil {
			continue
		}
		text, err := record.Dump(rows)
		if err != nil {
			return []RejoinIssue{{"", "invalid", "The combined library cannot be written."}}
		}
		parsed := record.Parse([]byte(text))
		lines := map[int]string{}
		for _, row := range parsed.Records {
			lines[row.Line] = row.String("id")
		}
		for _, entry := range check.CheckParsedWith(parsed, s.checkOptions()).Errors {
			issues = append(issues, RejoinIssue{lines[entry.Line], "invalid", entry.Message})
		}
	}
	left, right := outline.Problems(local.live), outline.Problems(remote.live)
	byTitle := map[string][]string{}
	for _, row := range target.live {
		if row.String("type") == "section" {
			key := strings.ToLower(strings.TrimSpace(row.String("title")))
			byTitle[key] = append(byTitle[key], row.String("id"))
		}
	}
	for key, message := range outline.Problems(target.live) {
		_, inLeft := left[key]
		_, inRight := right[key]
		if inLeft && inRight {
			continue
		}
		if id, ok := strings.CutPrefix(key, "placement:"); ok {
			issues = append(issues, RejoinIssue{id, "placement", message})
			continue
		}
		for _, id := range byTitle[strings.TrimPrefix(key, "title:")] {
			issues = append(issues, RejoinIssue{id, "title", message})
		}
	}
	return issues
}

// rejoinSnapshot serializes the arranged union. When it is record for record
// one of the two inputs, that input's exact bytes are kept, so an unchanged
// device or a wholesale library adoption keeps the revision it already has.
func rejoinSnapshot(target syncLibrary, remote SyncPair, current journal.Snapshot) journal.Snapshot {
	out := snapshotOf(target)
	for _, input := range []journal.Snapshot{remote.snapshot(), current} {
		lib := syncLibrary{live: record.Parse([]byte(*input.Org)).Records}
		if input.Archive != nil {
			lib.archive = record.Parse([]byte(*input.Archive)).Records
		}
		if snapshotOf(lib).Equal(out) {
			return input
		}
	}
	return out
}

func snapshotOf(lib syncLibrary) journal.Snapshot {
	live, _ := record.Dump(lib.live)
	out := journal.Snapshot{Org: &live}
	if lib.archive != nil {
		archive, _ := record.Dump(lib.archive)
		out.Archive = &archive
	}
	return out
}

// -- install ------------------------------------------------------------------

// stageRejoin finds the intermediate library for a pair that moves records
// both ways between the live file and the archive. The first step applies the
// archive-to-live moves and withholds the live-to-archive ones (those records
// stay live as they are now); the second installs the goal. Each step is a
// valid library and moves records in one direction only.
func (s *Store) stageRejoin(current, goal syncLibrary) (syncLibrary, bool, bool) {
	now, want := indexRejoin(current), indexRejoin(goal)
	toArchive, toLive := false, false
	for id, source := range want.sources {
		toArchive = toArchive || (now.sources[id] == SourceLive && source == SourceArchive)
		toLive = toLive || (now.sources[id] == SourceArchive && source == SourceLive)
	}
	if !toArchive || !toLive {
		return goal, false, true
	}
	picks := map[string]rejoinPick{}
	for id, row := range now.rows {
		picks[id] = rejoinPick{row, now.sources[id] == SourceArchive, RejoinDevice}
	}
	for id, row := range want.rows {
		if now.sources[id] == SourceLive && want.sources[id] == SourceArchive {
			continue
		}
		picks[id] = rejoinPick{row, want.sources[id] == SourceArchive, RejoinLibrary}
	}
	for range len(picks) + 1 {
		mid, unplaced := arrangeRejoin(picks, goal, current)
		if len(unplaced) == 0 {
			for id, pick := range picks {
				if (pick.archive && now.sources[id] == SourceLive) || (pick.archive && want.sources[id] == SourceLive) {
					return syncLibrary{}, false, false
				}
			}
			if _, ok := s.syncInput(syncPairFrom(snapshotOf(mid))); !ok {
				return syncLibrary{}, false, false
			}
			// The intermediate is a durable library too: it may not bring a
			// section-model problem that neither end has (a marked project
			// kept live under a parent the goal renamed to a saved list).
			// Keep the current copy of what is involved, or refuse.
			affected := stageProblemIDs(mid, current, goal)
			if len(affected) == 0 {
				return mid, true, true
			}
			switched := false
			for _, id := range affected {
				if pick, ok := picks[id]; ok && pick.side == RejoinLibrary && now.rows[id].String("id") != "" {
					picks[id] = rejoinPick{now.rows[id], now.sources[id] == SourceArchive, RejoinDevice}
					switched = true
				}
			}
			if !switched {
				return syncLibrary{}, false, false
			}
			continue
		}
		// Fall back to the current copy of anything the goal cannot place
		// yet; a record only the goal has arrives in the second step.
		for _, id := range unplaced {
			switch {
			case picks[id].side == RejoinDevice:
				return syncLibrary{}, false, false
			case now.rows[id].String("id") != "":
				picks[id] = rejoinPick{now.rows[id], now.sources[id] == SourceArchive, RejoinDevice}
			default:
				delete(picks, id)
			}
		}
	}
	return syncLibrary{}, false, false
}

// stageProblemIDs names the records behind section-model problems the
// intermediate has and neither the current nor the goal library has: a
// misplaced project and its parent, or every section sharing a title.
func stageProblemIDs(mid, current, goal syncLibrary) []string {
	now, want := outline.Problems(current.live), outline.Problems(goal.live)
	rows := recordsByID(mid.live)
	var ids []string
	for key := range outline.Problems(mid.live) {
		_, inNow := now[key]
		_, inGoal := want[key]
		if inNow || inGoal {
			continue
		}
		if id, ok := strings.CutPrefix(key, "placement:"); ok {
			ids = append(ids, id, rows[id].String("parent"))
			continue
		}
		title := strings.TrimPrefix(key, "title:")
		for _, row := range mid.live {
			if row.String("type") == "section" && strings.ToLower(strings.TrimSpace(row.String("title"))) == title {
				ids = append(ids, row.String("id"))
			}
		}
	}
	sort.Strings(ids)
	return ids
}

// rejoinStepHook runs between the two install steps. A test seam only.
var rejoinStepHook func() bool

func (s *Store) installStaged(before journal.Snapshot, mid *journal.Snapshot, after journal.Snapshot) bool {
	if mid != nil {
		if !s.installSync(before, *mid) {
			return false
		}
		if rejoinStepHook != nil && !rejoinStepHook() {
			return false
		}
		before = *mid
	}
	return s.installSync(before, after)
}

// -- operations ---------------------------------------------------------------

// readRejoinLocal reads both local files under the caller's lock.
func (s *Store) readRejoinLocal() (journal.Snapshot, syncLibrary, MutationStatus) {
	live, err := captureReadSource(s.org, false, true, s.checkOptions())
	if err != nil {
		return journal.Snapshot{}, syncLibrary{}, MutationUnavailable
	}
	archive, err := captureReadSource(s.archive, true, true, s.checkOptions())
	if err != nil {
		return journal.Snapshot{}, syncLibrary{}, MutationUnavailable
	}
	local := syncLibrary{live.records, archive.records}
	if !live.check.OK() || !archive.check.OK() || !local.validFiles() {
		return journal.Snapshot{}, syncLibrary{}, MutationStoreInvalid
	}
	text := string(live.raw)
	snapshot := journal.Snapshot{Org: &text}
	if archive.raw != nil {
		value := string(archive.raw)
		snapshot.Archive = &value
	}
	return snapshot, local, MutationOK
}

// RejoinReview classifies every id in both libraries and plans the join for
// the given choices. It writes nothing.
func (s *Store) RejoinReview(request RejoinRequest) RejoinResult {
	var answer RejoinResult
	err := s.withSharedLock(func() error {
		current, local, status := s.readRejoinLocal()
		if status != MutationOK {
			answer.Status = status
			return nil
		}
		if s.journal().Load().SyncBlocked() {
			answer.Status = SyncDetached
			return nil
		}
		remote, ok := s.syncInput(request.Remote)
		if !ok {
			answer.Status = MutationInvalid
			return nil
		}
		plan, status := s.planRejoin(current, local, remote, request.Remote, request, true)
		answer = RejoinResult{Status: status, Review: plan.review}
		return nil
	})
	if err != nil {
		return RejoinResult{Status: MutationUnavailable}
	}
	return answer
}

// RejoinJoin recomputes the reviewed plan, writes the recovery record and
// installs the union. The token must match the review of the same libraries
// and choices.
func (s *Store) RejoinJoin(request RejoinRequest) RejoinResult {
	var answer RejoinResult
	err := s.withLock(func() error {
		current, local, status := s.readRejoinLocal()
		if status != MutationOK {
			answer.Status = status
			return nil
		}
		if s.journal().Load().SyncBlocked() {
			answer.Status = SyncDetached
			return nil
		}
		if request.ExpectedRevision != revisionOfSnapshot(current) {
			answer.Status = MutationStale
			return nil
		}
		remote, ok := s.syncInput(request.Remote)
		if !ok {
			answer.Status = MutationInvalid
			return nil
		}
		request.Detail = nil
		plan, status := s.planRejoin(current, local, remote, request.Remote, request, false)
		answer.Review = plan.review
		switch {
		case status != MutationOK:
			answer.Status = status
			return nil
		case !plan.settled:
			answer.Status = RejoinUnsettled
			return nil
		case plan.review.Token != request.Token:
			answer.Status = RejoinReviewStale
			return nil
		case !plan.ok:
			answer.Status = RejoinBlocked
			return nil
		}
		created := s.now().UTC().Format(time.RFC3339)
		targetRevision := revisionOfSnapshot(plan.target)
		digest := sha256.Sum256([]byte(plan.review.Token + "\n" + created + "\n" + targetRevision))
		entry := journal.Rejoin{
			ID: hex.EncodeToString(digest[:8]), Created: created,
			Local:   journal.RejoinPair{Revision: revisionOfSnapshot(current)},
			Library: journal.RejoinPair{Revision: request.Remote.Revision},
			Target:  journal.RejoinPair{Revision: targetRevision},
		}
		for id, side := range plan.resolved {
			if side == RejoinDevice {
				entry.Device = append(entry.Device, id)
			} else {
				entry.FromLib = append(entry.FromLib, id)
			}
		}
		// The recovery record is durable before any task file changes.
		if _, ok := s.journal().RecordRejoin(entry, current, request.Remote.snapshot(), plan.target); !ok {
			answer.Status = MutationUnavailable
			return nil
		}
		answer.Record = entry.ID
		answer.Pair = syncPairFrom(plan.target)
		if plan.target.Equal(current) {
			// Nothing to install, but the join is still a sync boundary:
			// ordinary undo and redo must not cross it once the device's
			// own tasks are uploaded.
			if !s.journal().Record(journal.SyncCheckpoint, current, current, "", false) {
				answer.Status = MutationUnavailable
				return nil
			}
			answer.Status = MutationNoChange
			return nil
		}
		if !s.installStaged(current, plan.mid, plan.target) {
			answer.Status = MutationUnavailable
			return nil
		}
		answer.Status = MutationOK
		return nil
	})
	if err != nil {
		return RejoinResult{Status: MutationUnavailable}
	}
	return answer
}

// RejoinRecord describes the latest recovery record, if any.
func (s *Store) RejoinRecord() (RejoinRecordInfo, MutationStatus) {
	var info RejoinRecordInfo
	status := RejoinMissing
	err := s.withSharedLock(func() error {
		entry, ok := s.journal().LoadRejoin()
		if !ok {
			return nil
		}
		current := revisionOfSnapshot(s.fileSnapshot())
		info = RejoinRecordInfo{
			ID: entry.ID, Created: entry.Created,
			LocalRevision: entry.Local.Revision, LibraryRevision: entry.Library.Revision, TargetRevision: entry.Target.Revision,
			DeviceChosen: len(entry.Device), LibraryChosen: len(entry.FromLib), Restored: entry.Restored,
			UndoAvailable: entry.Restored == "" && current == entry.Target.Revision,
		}
		status = MutationOK
		return nil
	})
	if err != nil {
		return info, MutationUnavailable
	}
	return info, status
}

// RejoinRestore is Undo: it puts this device's library back to how it was
// before the named rejoin, provided nothing changed since. Each install step
// is a protected sync checkpoint, so ordinary undo and redo cannot replay or
// reverse it.
func (s *Store) RejoinRestore(id, expectedRevision string) RejoinResult {
	var answer RejoinResult
	err := s.withLock(func() error {
		current, local, status := s.readRejoinLocal()
		if status != MutationOK {
			answer.Status = status
			return nil
		}
		j := s.journal()
		entry, ok := j.LoadRejoin()
		if !ok || entry.ID != id {
			answer.Status = RejoinMissing
			return nil
		}
		revision := revisionOfSnapshot(current)
		if expectedRevision != revision || revision != entry.Target.Revision || entry.Restored != "" {
			answer.Status = MutationStale
			return nil
		}
		goal, ok := j.RejoinContent(entry.Local)
		if !ok || revisionOfSnapshot(goal) != entry.Local.Revision {
			answer.Status = MutationUnavailable
			return nil
		}
		answer.Record = entry.ID
		answer.Pair = syncPairFrom(goal)
		if goal.Equal(current) {
			answer.Status = MutationNoChange
			_ = j.MarkRejoinRestored(entry, s.now().UTC().Format(time.RFC3339))
			return nil
		}
		goalLib, ok := s.syncInput(answer.Pair)
		if !ok {
			answer.Status = MutationUnavailable
			return nil
		}
		mid, staged, ok := s.stageRejoin(local, goalLib)
		if !ok {
			answer.Status = MutationUnavailable
			return nil
		}
		var step *journal.Snapshot
		if staged {
			snapshot := snapshotOf(mid)
			step = &snapshot
		}
		if !s.installStaged(current, step, goal) {
			answer.Status = MutationUnavailable
			return nil
		}
		_ = j.MarkRejoinRestored(entry, s.now().UTC().Format(time.RFC3339))
		answer.Status = MutationOK
		return nil
	})
	if err != nil {
		return RejoinResult{Status: MutationUnavailable}
	}
	return answer
}
