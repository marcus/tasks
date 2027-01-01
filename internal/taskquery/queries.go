package taskquery

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/marcus/tasks/internal/lead"
	"github.com/marcus/tasks/internal/links"
	"github.com/marcus/tasks/internal/query"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// DeferTag is the semantic tag that means someday/maybe. It rides ALONGSIDE
// the task's real state rather than replacing it, the same way important and
// urgent do, so a deferred NEXT action is still a NEXT action when it comes
// back.
const DeferTag = "defer"

// RejectedRecentDays is what "recent" means for a declined proposal, in both the
// CLI's `list --rejected` and the TUI's show-rejected toggle: the decline
// happened within this many days of the reader's today, counting today as day
// zero. One number, in one place, so the two surfaces can never disagree about
// which rejects are still reachable — and so a store that has been running for
// years does not turn the restore list into an archive browser.
const RejectedRecentDays = 30

// The lifecycle vocabularies, spelled where lib/tasks/check.rb spells them.
var (
	proposedStates = []string{"PROPOSED"}
	openStates     = []string{"INBOX", "TODO", "NEXT", "WAITING"}
	closedStates   = []string{"DONE", "CANCELLED"}
	stateOrder     = append(append(append([]string{}, proposedStates...), openStates...), closedStates...)
)

// StateOrder is the order the grouped human views print states in.
func StateOrder() []string { return append([]string{}, stateOrder...) }

func isOpen(state string) bool     { return contains(openStates, state) }
func isClosed(state string) bool   { return contains(closedStates, state) }
func isProposed(state string) bool { return contains(proposedStates, state) }

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// Queries is the read model over one snapshot for one reader.
type Queries struct {
	snapshot *store.Snapshot
	context  temporal.Context
	tree     Tree
	records  map[store.Source]map[int]record.Record
	// items is this read model's own copy of the live items, the one the tree
	// points into. It never leaves the read model: LiveItems hands out copies.
	items []store.Item
	// projectRanks memoizes ViewQuery.projectRanks, which groups every live
	// item, by the two view settings it depends on.
	projectRanks   map[projectRanksKey]map[string]int
	projectRanksMu sync.Mutex
	// recordsByIDMu guards recordsByID, which is built one source at a time.
	recordsByIDMu sync.Mutex
	// archiveRecords is records[archive], built by recordsOf on first use.
	archiveOnce    sync.Once
	archiveRecords map[int]record.Record
	cache          map[availabilityKey]Availability

	// Link extraction is config-driven: the shorthand templates and custom
	// system hosts a user configured. They ride on the read model rather than on
	// the store so a caller holding a snapshot can answer "what does this task
	// point at" without a second configuration path.
	linkShorthands map[string]string
	linkSystems    map[string]string
	docPatterns    []string

	// urgentDays is the deadline window QuadrantFor classifies against. It rides
	// on the read model for the same reason the link configuration does: a
	// surface that serializes a task resource should not need a second path to
	// the configured `urgent_days`.
	urgentDays int

	// archiveByID indexes the archive items for ArchivedOn's ancestor walk. It
	// is built on first use, because only an archive read ever asks.
	archiveByID map[string]store.Item

	// recordsByID indexes both files' records by stable id for the climb
	// InSection makes. It is built on first use, because only a
	// section-limited listing ever asks.
	recordsByID map[store.Source]map[string]record.Record

	// Project rollup caches. The section list and the Projects root are scanned
	// once per reader: `projects` builds a view per section, and each view walks
	// a subtree, so re-deriving these per view would be quadratic in file size.
	sections           []record.Record
	projectsRootRecord record.Record
	projectsRootFound  bool
	sectionKinds       map[string]string
	projectsRootReady  bool
}

// WithDocLinkPatterns supplies the configured `doc_link_patterns`: URL shapes
// classified as the `doc` system ahead of any host row.
func WithDocLinkPatterns(patterns []string) Option {
	return func(q *Queries) { q.docPatterns = patterns }
}

// Option configures a read model at construction. The variadic form is
// deliberate: a reader that does not care about link configuration should not
// have to name it.
type Option func(*Queries)

// WithLinkConfig supplies the configured shorthand templates (`link.<name>`)
// and self-hosted system hosts (`system.<name>`).
func WithLinkConfig(shorthands, systems map[string]string) Option {
	return func(q *Queries) {
		q.linkShorthands = shorthands
		q.linkSystems = systems
	}
}

// WithUrgentDays supplies the configured `urgent_days` window. A value below
// one keeps DefaultUrgentDays, the same fallback every surface applies.
func WithUrgentDays(days int) Option {
	return func(q *Queries) {
		if days > 0 {
			q.urgentDays = days
		}
	}
}

// ResolveUrgentDays is the window a read model built with these options
// classifies against, for a surface that must publish it without a snapshot
// in hand (the API's /meta). Resolving through the options themselves keeps it
// one source: there is no second `urgent_days` to drift from Task.quadrant.
func ResolveUrgentDays(options ...Option) int {
	probe := &Queries{urgentDays: DefaultUrgentDays}
	for _, option := range options {
		option(probe)
	}
	return probe.urgentDays
}

type availabilityKey struct {
	source store.Source
	line   int
	id     string
	title  string
}

// New builds the read model. The tree indexes the LIVE file only; archive items
// have no structural context by construction, which is why an archived item's
// availability is `closed` without a walk.
func New(snapshot *store.Snapshot, context temporal.Context, options ...Option) *Queries {
	liveRecords := snapshot.LiveRecords()
	items := snapshot.Items()
	queries := &Queries{
		snapshot: snapshot,
		context:  context,
		tree:     BuildTree(liveRecords, items),
		items:    items,
		records:  map[store.Source]map[int]record.Record{},
		cache:    map[availabilityKey]Availability{},

		urgentDays: DefaultUrgentDays,
	}
	// The archive is indexed on first use: most reads never touch it, and
	// copying it is most of what a large library costs to read.
	queries.records[store.SourceLive] = recordsByLine(liveRecords)
	for _, option := range options {
		option(queries)
	}
	return queries
}

// Links is every web link the task points at: stored formal links first, then
// its title and body. URL dedupe keeps the first position while allowing a
// later labelled spelling to upgrade an unlabelled one in place.
func (q *Queries) Links(item store.Item) []links.Link {
	result := make([]links.Link, 0, len(item.FormalLinks))
	byURL := map[string]int{}
	appendLink := func(link links.Link) {
		if links.MatchesDocPattern(link.URL, q.docPatterns) {
			link.System = links.SystemDoc
		}
		if index, present := byURL[link.URL]; present {
			if result[index].Label == nil && link.Label != nil {
				result[index].Label = link.Label
			}
			return
		}
		byURL[link.URL] = len(result)
		result = append(result, link)
	}
	for _, formal := range item.FormalLinks {
		var label *string
		if formal.Label != "" {
			value := formal.Label
			label = &value
		}
		appendLink(links.Link{URL: formal.URL, Label: label,
			System: links.Classify(formal.URL, q.linkSystems), Source: links.SourceFormal})
	}
	for _, extracted := range links.Extract([]string{item.Title}, q.linkShorthands, q.linkSystems) {
		extracted.Source = links.SourceTitle
		appendLink(extracted)
	}
	for _, extracted := range links.Extract(q.Body(item), q.linkShorthands, q.linkSystems) {
		extracted.Source = links.SourceBody
		appendLink(extracted)
	}
	return result
}

// CarriesLink reports whether any of the task's links (formal, title, or body)
// is the same link as `raw` under links.MatchKey. It is the one definition of
// "this task already carries that URL" the CLI and the API filter on.
func (q *Queries) CarriesLink(item store.Item, raw string) bool {
	want := links.MatchKey(raw)
	for _, link := range q.Links(item) {
		if links.MatchKey(link.URL) == want {
			return true
		}
	}
	return false
}

// Context is the reader this model answers for.
func (q *Queries) Context() temporal.Context { return q.context }

// Snapshot is the exact read this model was built over. A caller that already
// holds the queries can ask for the underlying records — the section list, the
// raw live half — without capturing a SECOND snapshot that could disagree with
// the one every other answer came from.
func (q *Queries) Snapshot() *store.Snapshot { return q.snapshot }

// Today is the reader's own calendar day, which every date-sensitive read is
// measured against.
func (q *Queries) Today() temporal.Date { return q.context.LocalDate() }

// Tree is the structural index over the live file.
func (q *Queries) Tree() Tree { return q.tree }

// NodeFor is the tree node an item sits at, or nil for an archive item.
func (q *Queries) NodeFor(item store.Item) *Node {
	if item.Source == store.SourceArchive {
		return nil
	}
	node := q.tree.NodesByLine[item.Line]
	if node != nil && node.Item != nil && node.Item.Line == item.Line {
		return node
	}
	// Lines can shift underneath a held item; an item that carries an id falls
	// back to finding its node by id rather than landing on whatever record now
	// occupies that line.
	if item.HasID {
		for _, candidate := range q.tree.NodesByLine {
			if candidate.Item != nil && candidate.Item.ID == item.ID {
				return candidate
			}
		}
	}
	return node
}

// Record is the raw record an item came from.
func (q *Queries) Record(item store.Item) (record.Record, bool) {
	parsed, found := q.recordsOf(item.Source)[item.Line]
	return parsed, found
}

// Body is the item's own body lines. It never includes a child's body —
// children are separate records.
func (q *Queries) Body(item store.Item) []string {
	parsed, found := q.Record(item)
	if !found {
		return nil
	}
	text := ""
	for _, field := range parsed.Fields {
		if field.Key == "body" {
			_ = unmarshalString(field.Value, &text)
		}
	}
	if text == "" {
		return nil
	}
	return splitLines(text)
}

// ScheduledValue and DeadlineValue are the stored date plus whatever wall time
// and zone qualify it. They are built from the RECORD rather than the item so
// the time object travels with the date it belongs to.
func (q *Queries) ScheduledValue(item store.Item) (temporal.Value, bool) {
	return TemporalValue(item, "scheduled")
}

func (q *Queries) DeadlineValue(item store.Item) (temporal.Value, bool) {
	return TemporalValue(item, "deadline")
}

// TemporalValue is TemporalValue.from_record with validate: false. The fallback
// matters: a value whose TIME half is unusable still has a usable DATE, and a
// reader that dropped the whole stamp would hide a dated task entirely rather
// than render it a little less precisely.
func TemporalValue(item store.Item, field string) (temporal.Value, bool) {
	stored := item.Scheduled
	timeRaw := item.ScheduledTime
	if field == "deadline" {
		stored, timeRaw = item.Deadline, item.DeadlineTime
	}
	date, ok := temporal.ParseDate(stored)
	if !ok {
		return temporal.Value{}, false
	}
	local, zone, fold := decodeTimeObject(timeRaw)
	value, err := temporal.NewValue(date, local, zone, fold, false)
	if err != nil {
		return temporal.Value{Date: date}, true
	}
	return value, true
}

func decodeTimeObject(raw json.RawMessage) (string, string, int) {
	if len(raw) == 0 {
		return "", "", 0
	}
	fields, err := record.Fields(raw)
	if err != nil {
		return "", "", 0
	}
	local, zone, fold := "", "", 0
	for _, field := range fields {
		switch field.Key {
		case "local":
			_ = unmarshalString(field.Value, &local)
		case "timezone":
			_ = unmarshalString(field.Value, &zone)
		case "fold":
			var value int
			if json.Unmarshal(field.Value, &value) == nil {
				fold = value
			}
		}
	}
	return local, zone, fold
}

// Deferred reports the someday/maybe hold.
func (q *Queries) Deferred(item store.Item) bool {
	return contains(item.Tags, DeferTag)
}

// Recurring reports a VALID repeater cookie. A cookie that does not match the
// grammar reads as non-recurring so completion closes the task normally —
// Check still reports the bad cookie.
func Recurring(item store.Item) bool { return item.Recur != "" && recurCookie(item.Recur) }

// Availability is the effective answer for one item: why it is or is not
// workable now, and what would change that.
type Availability struct {
	Reason      string
	BlockerID   string
	Scheduled   temporal.Date
	Value       *temporal.Value
	AvailableAt time.Time
}

// The reasons, in the order lib/tasks/task_queries.rb declares them.
const (
	ReasonAvailable         = "available"
	ReasonScheduled         = "scheduled"
	ReasonOnHold            = "on_hold"
	ReasonAncestorScheduled = "ancestor_scheduled"
	ReasonAncestorOnHold    = "ancestor_on_hold"
	ReasonProposed          = "proposed"
	ReasonClosed            = "closed"
)

// Available reports whether the item can be worked on now.
func (a Availability) Available() bool { return a.Reason == ReasonAvailable }

// AvailabilityFor is the effective availability of an item INCLUDING every task
// ancestor. Closed ancestors stay transparent to lifecycle hoisting, but their
// own timed or indefinite blocker still participates in this walk — a hold on a
// finished parent is still a hold the subtree inherited.
func (q *Queries) AvailabilityFor(item store.Item) Availability {
	key := availabilityKey{source: item.Source, line: item.Line, id: item.ID, title: item.Title}
	if !item.HasID {
		key.id = ""
	}
	if cached, found := q.cache[key]; found {
		return cached
	}
	computed := q.buildAvailability(item, Override{})
	q.cache[key] = computed
	return computed
}

// Override is the own-field substitution a PREVIEW applies before asking for an
// availability answer: "if this write landed, what would this task's
// availability be?"
//
// It is Ruby's `availability_after(item, deferred:, scheduled:, lead:)`, and it
// is deliberately own-field only. Ancestor precedence still comes from the read
// model rather than being duplicated in the CLI, so a dry-run cannot disagree
// with the write it previews about who blocks whom.
//
// Each field is a pointer because "not overridden" and "overridden to the
// clearing value" are different questions. Scheduled is a pointer to a value:
// nil with ScheduledSet true means "the write clears the available-from date".
type Override struct {
	// Deferred replaces the task's own indefinite-hold marker.
	Deferred *bool
	// Scheduled replaces the task's own available-from value when ScheduledSet.
	Scheduled *temporal.Value
	// ScheduledSet distinguishes "clear it" (nil) from "leave it alone".
	ScheduledSet bool
	// Lead replaces the task's own lead span; "" clears it.
	Lead *string
}

func (o Override) any() bool {
	return o.Deferred != nil || o.ScheduledSet || o.Lead != nil
}

// AvailabilityAfter is the availability an item WOULD have if the named own
// fields took the given values. Never cached: it answers about a task that does
// not exist yet.
func (q *Queries) AvailabilityAfter(item store.Item, override Override) Availability {
	if !override.any() {
		return q.AvailabilityFor(item)
	}
	return q.buildAvailability(item, override)
}

type candidate struct {
	item     store.Item
	distance int
}

func (q *Queries) buildAvailability(item store.Item, override Override) Availability {
	if item.Source == store.SourceArchive || isClosed(item.State) {
		return Availability{Reason: ReasonClosed}
	}
	if !isOpen(item.State) {
		return Availability{Reason: ReasonProposed}
	}

	candidates := []candidate{{item: item, distance: 0}}
	node := q.NodeFor(item)
	var current *Node
	if node != nil {
		current = node.Parent
	}
	distance := 1
	for current != nil {
		if current.Task() && current.Item != nil {
			candidates = append(candidates, candidate{item: *current.Item, distance: distance})
			distance++
		}
		current = current.Parent
	}

	// An indefinite hold outranks every timed gate: there is no date at which
	// it releases, so reporting the date one would have released on would be a
	// promise nothing keeps.
	for _, entry := range candidates {
		held := q.Deferred(entry.item)
		if entry.distance == 0 && override.Deferred != nil {
			held = *override.Deferred
		}
		if !held {
			continue
		}
		reason := ReasonOnHold
		if entry.distance != 0 {
			reason = ReasonAncestorOnHold
		}
		return Availability{Reason: reason, BlockerID: entry.item.ID}
	}

	type gate struct {
		item     store.Item
		distance int
		instant  time.Time
		value    temporal.Value
	}
	gates := []gate{}
	for _, entry := range candidates {
		var instant time.Time
		var value temporal.Value
		var ok bool
		if entry.distance == 0 && override.any() {
			// A previewed lead is a lead the write is about to set, and any
			// lead write clears the release stamp — so the preview must ignore
			// a stamp the write would retire, or it would promise "available
			// now" for a window that is about to re-arm.
			instant, value, ok = q.effectiveGateWith(entry.item, override)
		} else {
			instant, value, ok = q.effectiveGate(entry.item)
		}
		if !ok {
			continue
		}
		gates = append(gates, gate{item: entry.item, distance: entry.distance, instant: instant, value: value})
	}
	// The LATEST future gate wins, because every one of them has to pass before
	// the work can start. Ties break toward the nearest blocker, which is the
	// one a reader can act on.
	var latest *gate
	for index := range gates {
		if !gates[index].instant.After(q.context.Now) {
			continue
		}
		if latest == nil || gates[index].instant.After(latest.instant) ||
			(gates[index].instant.Equal(latest.instant) && gates[index].distance < latest.distance) {
			latest = &gates[index]
		}
	}
	if latest != nil {
		reason := ReasonScheduled
		if latest.distance != 0 {
			reason = ReasonAncestorScheduled
		}
		value := latest.value
		return Availability{
			Reason: reason, BlockerID: latest.item.ID, Scheduled: value.Date,
			Value: &value, AvailableAt: latest.instant.UTC(),
		}
	}
	return Availability{Reason: ReasonAvailable}
}

// effectiveGate is the ONE derivation of a candidate's own timed gate, for the
// task itself and for every ancestor alike. It returns an INSTANT rather than a
// date on purpose: an all-day gate releases at local midnight, and a clock lead
// releases at an instant no date can express.
//
// A lead REPLACES the available-from gate rather than joining it: the lead is
// measured from the anchor, and the store refuses the shapes that would leave a
// second, separately-meaningful available-from date behind.
func (q *Queries) effectiveGate(item store.Item) (time.Time, temporal.Value, bool) {
	gateInstant, gateValue, state := q.leadGate(item)
	switch state {
	case gateSkipped:
		// A released occurrence has NO own timed gate — not even its anchor's
		// available-from date, which would otherwise re-hide what `activate`
		// just released.
		return time.Time{}, temporal.Value{}, false
	case gatePresent:
		return gateInstant, gateValue, true
	}
	scheduled, ok := q.ScheduledValue(item)
	if !ok {
		return time.Time{}, temporal.Value{}, false
	}
	instant, err := scheduled.ReleaseInstant(q.context)
	if err != nil {
		return time.Time{}, temporal.Value{}, false
	}
	return instant, scheduled, true
}

type gateState int

const (
	gateAbsent gateState = iota
	gatePresent
	gateSkipped
)

// leadGate is a lead's derived gate, SKIPPED when `activate` already released
// this occurrence, or absent when there is no lead gate to derive — no anchor
// to measure from, or no valid span. Absent means "fall back to the
// available-from date"; skipped means "no own timed gate at all".
func (q *Queries) leadGate(item store.Item) (time.Time, temporal.Value, gateState) {
	return q.leadGateWith(item, item.LeadSkip)
}

// leadGateWith is the same derivation with the release stamp supplied, so a
// caller can ask the second question the surfaces need: not "is this task
// hidden right now" but "where does its window sit for this anchor at all".
// `show` asks the second one — it prints the span beside the date it produces
// even for an occurrence `activate` has already released, because the span is
// what the record says and the reader is looking at the record.
func (q *Queries) leadGateWith(item store.Item, released string) (time.Time, temporal.Value, gateState) {
	return q.leadGateFrom(item, Override{}, released)
}

// effectiveGateWith is effectiveGate under a preview's own-field override. A
// lead write clears the release stamp, so an override that names a lead also
// retires the stamp — otherwise the preview would promise "available now" for a
// window the write is about to re-arm.
func (q *Queries) effectiveGateWith(item store.Item, override Override) (time.Time, temporal.Value, bool) {
	released := item.LeadSkip
	if override.Lead != nil {
		released = ""
	}
	gateInstant, gateValue, state := q.leadGateFrom(item, override, released)
	switch state {
	case gateSkipped:
		return time.Time{}, temporal.Value{}, false
	case gatePresent:
		return gateInstant, gateValue, true
	}
	scheduled, ok := q.ScheduledValue(item)
	if override.ScheduledSet {
		if override.Scheduled == nil {
			return time.Time{}, temporal.Value{}, false
		}
		scheduled, ok = *override.Scheduled, true
	}
	if !ok {
		return time.Time{}, temporal.Value{}, false
	}
	instant, err := scheduled.ReleaseInstant(q.context)
	if err != nil {
		return time.Time{}, temporal.Value{}, false
	}
	return instant, scheduled, true
}

// leadGateFrom is the one derivation, with the own available-from value and the
// own span optionally substituted for a preview.
func (q *Queries) leadGateFrom(item store.Item, override Override, released string) (time.Time, temporal.Value, gateState) {
	scheduled, hasScheduled := q.ScheduledValue(item)
	if override.ScheduledSet {
		if override.Scheduled == nil {
			scheduled, hasScheduled = temporal.Value{}, false
		} else {
			scheduled, hasScheduled = *override.Scheduled, true
		}
	}
	span := item.Lead
	if override.Lead != nil {
		span = *override.Lead
	}
	deadline, hasDeadline := q.DeadlineValue(item)

	anchorValue := temporal.Value{}
	hasAnchorValue := false
	if hasDeadline {
		anchorValue, hasAnchorValue = deadline, true
	} else if hasScheduled {
		anchorValue, hasAnchorValue = scheduled, true
	}

	deadlineDate := temporal.Date{}
	if hasDeadline {
		deadlineDate = deadline.Date
	}
	scheduledDate := temporal.Date{}
	if hasScheduled {
		scheduledDate = scheduled.Date
	}
	anchor, hasAnchor := lead.AnchorDate(deadlineDate, scheduledDate)
	if !hasAnchor {
		return time.Time{}, temporal.Value{}, gateAbsent
	}
	// Both halves matter: a stamp only ever releases a LEAD window, so a stray
	// `lead_skip` on a task with no lead can never erase that task's ordinary
	// available-from gate.
	if !lead.Span(span) {
		return time.Time{}, temporal.Value{}, gateAbsent
	}
	if released == anchor.ISO() {
		return time.Time{}, temporal.Value{}, gateSkipped
	}

	if lead.Clock(span) {
		if !hasAnchorValue {
			anchorValue = temporal.Value{Date: anchor}
		}
		instant, ok := lead.GateInstant(anchorValue, span, q.context)
		if !ok {
			return time.Time{}, temporal.Value{}, gateAbsent
		}
		return instant, q.clockGateDisplay(instant), gatePresent
	}

	date, ok := lead.GateDate(anchor, span)
	if !ok {
		return time.Time{}, temporal.Value{}, gateAbsent
	}
	// The gate is a DATE, released at start of day in the ANCHOR's own
	// effective zone: a zoned anchor fixes when the work is due, and its window
	// opens at midnight where that anchor lives. The display value stays
	// date-only, so the instant is computed here rather than re-derived from it.
	zone := q.context.Timezone
	if hasAnchorValue {
		zone = anchorValue.EffectiveZone(q.context)
	}
	instant, err := earliestOn(date, zone)
	if err != nil {
		return time.Time{}, temporal.Value{}, gateAbsent
	}
	return instant, temporal.Value{Date: date}, gatePresent
}

// clockGateDisplay is a DISPLAY value for a clock gate: the raw instant
// projected into the reader's zone. The gate itself stays the raw instant —
// this value is only ever rendered, never compared, so a DST fall-back that
// makes one local time mean two instants cannot move the window.
func (q *Queries) clockGateDisplay(instant time.Time) temporal.Value {
	local := instant.In(q.context.Timezone)
	return temporal.Value{
		Date:      temporal.DateOf(local),
		LocalTime: formatClock(local.Hour(), local.Minute()),
		Timezone:  q.context.TimezoneID,
	}
}

// List selects the items a filter names, in file order — except for the two
// QUEUE scopes (`--agent-ready` and `--proposed`), which come back in the
// shared triage order below.
func (q *Queries) List(filter query.Filter) []store.Item {
	items := []store.Item{}
	for _, item := range q.sourceItems(filter) {
		if q.matches(item, filter) {
			items = append(items, item)
		}
	}
	// Three scopes are QUEUES rather than browsable lists — work an agent takes
	// from the top, and results and proposals a person decides from the top — so
	// they are handed over in the shared triage order. Every other scope keeps
	// file order.
	if filter.AgentReadyOnly() || filter.AwaitingReview() || filter.Scope() == query.ScopeProposed {
		items = q.RankByPriorityThenDue(items)
	}
	if filter.RejectedOnly() {
		items = rankRejected(items)
	}
	return items
}

// RecentRejects is the shared answer to "which declines can still be restored":
// every CANCELLED task carrying the decline marker, live first then recently
// archived, newest decline first. The CLI's `--rejected` scope and the TUI's
// toggle both read THIS, so "recent" is one rule with one implementation.
func (q *Queries) RecentRejects() []store.Item {
	filter, err := query.NewFilter(query.FilterOptions{Scope: rejectedScope()})
	if err != nil {
		return []store.Item{}
	}
	return q.List(filter)
}

func rejectedScope() *string {
	scope := query.ScopeRejected
	return &scope
}

// rankRejected orders declines newest first. A tie keeps the live row ahead of
// an archived one and otherwise keeps file order, so the list is stable between
// two reads of an unchanged store.
func rankRejected(items []store.Item) []store.Item {
	ordered := append([]store.Item{}, items...)
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].Rejected != ordered[right].Rejected {
			return ordered[left].Rejected > ordered[right].Rejected
		}
		return ordered[left].Source == store.SourceLive &&
			ordered[right].Source != store.SourceLive
	})
	return ordered
}

// rejectedRecently is the recency window RejectedRecentDays names. An
// unparseable stored stamp is not recent: a row nothing can date cannot be
// placed in the window, and silently showing it would make the documented rule
// untrue.
func (q *Queries) rejectedRecently(item store.Item) bool {
	stamp, ok := temporal.ParseDate(item.Rejected)
	if !ok {
		return false
	}
	today := q.context.LocalDate()
	// A decline stamped in the future is a clock skew or a hand edit, not a
	// reason to hide the row — the user still needs to be able to restore it.
	if stamp.After(today) {
		return true
	}
	return today.Sub(stamp) <= RejectedRecentDays
}

func (q *Queries) sourceItems(filter query.Filter) []store.Item {
	switch filter.Scope() {
	case query.ScopeArchived:
		return q.snapshot.ArchiveItems()
	case query.ScopeAll, query.ScopeRejected:
		return append(q.snapshot.Items(), q.snapshot.ArchiveItems()...)
	default:
		return q.snapshot.Items()
	}
}

func (q *Queries) matches(item store.Item, filter query.Filter) bool {
	if !contains(filter.States(), item.State) {
		return false
	}
	if filter.Scope() == query.ScopeDone && item.Source != store.SourceLive {
		return false
	}
	// The section limit narrows whatever the scope selected, so it reads the
	// same under every scope: open work in a project, what the project
	// finished, and what was swept out of it are one predicate.
	if filter.Project() != "" && !q.InSection(item, filter.Project()) {
		return false
	}
	// The decline scope is CANCELLED narrowed twice: it must carry the marker a
	// reject writes, and the decline must be recent. Every other view — including
	// `--done` and `--all` — keeps showing declines as the cancellations they are.
	if filter.RejectedOnly() && (item.Rejected == "" || !q.rejectedRecently(item)) {
		return false
	}
	if !q.deferredMatch(item, filter) {
		return false
	}
	if filter.RecurringOnly() && !Recurring(item) {
		return false
	}
	if filter.Priority() != "" && item.Priority != filter.Priority() {
		return false
	}
	for _, context := range filter.Contexts() {
		if !contains(allTags(item), context) {
			return false
		}
	}
	for _, tag := range filter.Tags() {
		if !contains(allTags(item), tag) {
			return false
		}
	}
	if !q.delegationMatch(item, filter) {
		return false
	}
	return q.textMatch(item, filter)
}

// allTags is the item's tag list as the record stored it: contexts and ordinary
// tags together. The snapshot splits them for rendering; a filter matches
// against the whole list, because `@home` and `important` are the same field.
func allTags(item store.Item) []string {
	return append(append([]string{}, item.Contexts...), item.Tags...)
}

// delegationMatch: `--delegated` is any marker at all — human or agent, ready
// or claimed — so the owner sees every handed-off task in one list.
// `--agent-ready` is the narrower claimable queue AgentReady defines.
func (q *Queries) delegationMatch(item store.Item, filter query.Filter) bool {
	if filter.AwaitingReview() {
		return q.AwaitingReview(item)
	}
	if !filter.DelegatedOnly() && !filter.AgentReadyOnly() {
		return true
	}
	if filter.DelegatedOnly() {
		return record.DelegationObject(decodeDelegation(item.Delegation))
	}
	if !q.AgentReady(item) {
		return false
	}
	return agentReservationMatch(item, filter.Agent())
}

// agentReservationMatch narrows the claimable queue by reservation: every task
// when no agent was asked for, only unreserved ones for the pool, and only the
// ones reserved for a named agent (compared case-insensitively) otherwise.
func agentReservationMatch(item store.Item, agent string) bool {
	if agent == "" {
		return true
	}
	marker, _ := decodeDelegation(item.Delegation).(map[string]any)
	reserved, _ := marker["agent"].(string)
	if agent == query.AgentPool {
		return reserved == ""
	}
	return record.SameAgent(reserved, agent)
}

// AgentReady is the one definition of claimable agent work: an agent marker
// nobody has claimed, on a live task in an accepted open state that is
// actually workable right now. `list --agent-ready`, `scope=agent_ready`, and
// the task resource's `agent_ready` all read this, so a client never has to
// re-derive the rule.
func (q *Queries) AgentReady(item store.Item) bool {
	return record.DelegationReady(decodeDelegation(item.Delegation)) &&
		item.Source == store.SourceLive && isOpen(item.State) &&
		q.AvailabilityFor(item).Available()
}

// AwaitingReview is the one definition of a result waiting for its owner: an
// open live task whose holding agent has handed its work in.
func (q *Queries) AwaitingReview(item store.Item) bool {
	return item.Source == store.SourceLive && isOpen(item.State) &&
		record.HandoverOf(item.Delegation).Result != nil
}

func decodeDelegation(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func (q *Queries) deferredMatch(item store.Item, filter query.Filter) bool {
	if filter.SomedayOnly() {
		if !q.Deferred(item) {
			return false
		}
		if filter.UnavailableOnly() {
			return !q.AvailabilityFor(item).Available()
		}
		return true
	}
	if filter.UnavailableOnly() {
		return !q.AvailabilityFor(item).Available()
	}
	if filter.DeferredOnly() {
		if filter.Scope() == query.ScopeOpen {
			return !q.AvailabilityFor(item).Available()
		}
		return q.Deferred(item)
	}
	// A result waits for its owner whenever the task itself is due.
	if filter.Scope() == query.ScopeOpen && !filter.AwaitingReview() {
		return q.AvailabilityFor(item).Available()
	}
	return true
}

func (q *Queries) textMatch(item store.Item, filter query.Filter) bool {
	needle := filter.TextQuery()
	if needle == "" {
		return true
	}
	if containsFold(item.Title, needle) {
		return true
	}
	if !filter.BodySearch() {
		return false
	}
	return containsFold(joinLines(q.Body(item)), needle)
}

// priorityKey is Ruby's `item.priority || "Z"`: unprioritized sorts after C.
func priorityKey(item store.Item) string {
	if item.Priority == "" {
		return "Z"
	}
	return item.Priority
}

// agendaSortKey is the INSTANT a dated item comes due, which is what "soonest
// first" has to mean once a stamp can carry a wall time and a zone. A deadline
// sorts by the moment it stops being on time; an available-from date sorts by
// the moment it opens. An item with neither sorts last.
func (q *Queries) agendaSortKey(item store.Item) time.Time {
	if deadline, ok := q.DeadlineValue(item); ok {
		if boundary, err := q.dueBoundary(deadline); err == nil {
			return boundary
		}
	}
	if scheduled, ok := q.ScheduledValue(item); ok {
		if instant, err := scheduled.ReleaseInstant(q.context); err == nil {
			return instant
		}
	}
	return time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)
}

// dueBoundary is when a deadline stops being on time. A date-only deadline is
// on time all day, so its boundary is the first instant of the NEXT day; a
// timed one is on time until its own instant, exactly.
func (q *Queries) dueBoundary(value temporal.Value) (time.Time, error) {
	if !value.AllDay() {
		return value.Instant(q.context)
	}
	return earliestOn(value.Date.AddDays(1), q.context.Timezone)
}

// AgendaItems is the `agenda` view: every OPEN, AVAILABLE item carrying a date,
// soonest first, priority breaking ties, file order breaking those.
func (q *Queries) AgendaItems() []store.Item {
	selected := []store.Item{}
	for _, item := range q.liveView() {
		if !isOpen(item.State) {
			continue
		}
		if !q.AvailabilityFor(item).Available() {
			continue
		}
		if item.Deadline == "" && item.Scheduled == "" {
			continue
		}
		selected = append(selected, store.CloneItem(item))
	}
	sort.SliceStable(selected, func(left, right int) bool {
		leftKey, rightKey := q.agendaSortKey(selected[left]), q.agendaSortKey(selected[right])
		if !leftKey.Equal(rightKey) {
			return leftKey.Before(rightKey)
		}
		return priorityKey(selected[left]) < priorityKey(selected[right])
	})
	return selected
}

func recordsByLine(records []record.Record) map[int]record.Record {
	byLine := make(map[int]record.Record, len(records))
	for _, parsed := range records {
		byLine[parsed.Line] = parsed
	}
	return byLine
}

// recordsOf is one file's records by line, the archive's copied on first use.
func (q *Queries) recordsOf(source store.Source) map[int]record.Record {
	if source == store.SourceArchive {
		q.archiveOnce.Do(func() {
			q.archiveRecords = recordsByLine(q.snapshot.ArchiveRecords())
		})
		return q.archiveRecords
	}
	return q.records[source]
}

type projectRanksKey struct {
	urgentDays   int
	showDeferred bool
}

// liveView is the read model's own live items for a loop that only reads
// them, capped so an append cannot write past them.
func (q *Queries) liveView() []store.Item { return q.items[:len(q.items):len(q.items)] }

// detached replaces every item in a result built from liveView with a deep
// copy, so a caller's edits cannot reach the read model's own items.
func detached(items []store.Item) []store.Item {
	for index := range items {
		items[index] = store.CloneItem(items[index])
	}
	return items
}
