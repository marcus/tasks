package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/lead"
	"github.com/marcus/tasks/internal/query"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/recur"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/temporal"
)

// listUsage is the list grammar as `help --json` publishes it. The scopes are
// alternatives, and so are the two delegation refinements; everything else
// composes, `--unavailable` with `--someday` included.
const listUsage = `tasks list [@context] [+tag] [/text] [-A|-B|-C] [--open|--proposed|--done|--archived|--all|--rejected] [--unavailable] [--someday] [--recurring] [--delegated|--agent-ready [--agent <name|none>]|--awaiting-review] [--body] [--project <ref>] [--json]`

// list prints the tasks a filter names, grouped by state. It is the everyday
// read, so its defaults matter: `--open` scope, and within that only what is
// AVAILABLE — a task held behind its own future start date, or behind an
// ancestor's, is not something you can act on today and does not belong in the
// list you work from.
func (s *surfaceContext) list(args []string) int {
	parsed, err := query.ParseCLI(args)
	if err != nil {
		return abort(err.Error())
	}
	filter := parsed.Filter()
	// `--project` limits the listing to the tasks inside one section. The
	// limit is part of the FILTER rather than a pass over the answer, so every
	// scope and every other filter composes with it by construction: the read
	// model applies one predicate, and no combination can drop it.
	//
	// A subtree computed from a file that fails its check would be a guess, so
	// the limited listing reads through the checked path, once: the section
	// is resolved and its tasks are listed from the snapshot that passed.
	var queries *taskquery.Queries
	var section *taskquery.ProjectView
	var status int
	if ref, limited := parsed.ProjectRef(); limited {
		if queries, status = s.readCheckedQueries(args, "list"); status != 0 {
			return status
		}
		view, status := resolveListSection(args, queries, ref)
		if status != 0 {
			return status
		}
		filter, section = filter.InProject(view.ID), &view
	} else if queries, status = s.readQueries(args, "list"); status != 0 {
		return status
	}
	items := queries.List(filter)

	// What a limited listing leaves out without it being "none". Open tasks
	// that cannot be worked now are counted over the section, by the same
	// membership as the rows, so an area's count includes its projects'
	// tasks. Archived tasks that cannot be placed (no recorded origin, or one
	// since deleted) belong to no section, so their count is the same
	// whichever one is named.
	hidden, unplaced := "", ""
	if section != nil {
		hidden = hiddenNote(queries.HiddenByAvailability(filter), len(items))
		unplaced = unplacedNote(len(queries.ArchivedUnplaceable(filter)))
	}
	// The archive note goes to stderr in both forms, so it never reads as a
	// row. Under --json the availability note joins it: stdout is the rows.
	defer func() {
		if unplaced != "" {
			fmt.Fprintln(os.Stderr, unplaced)
		}
	}()

	if parsed.JSON() {
		if hidden != "" {
			fmt.Fprintln(os.Stderr, hidden)
		}
		return s.emitItemsJSON(queries, items)
	}

	if len(items) == 0 {
		if section != nil {
			out(`No matching tasks in "` + section.Title + `".`)
			if hidden != "" {
				out(dim(hidden))
			}
			return 0
		}
		out("No matching tasks.")
		return 0
	}
	// A project ref can be a title fragment, so the listing says which section
	// it resolved to before the rows, the same line `project show` opens with.
	if section != nil {
		out(bold(section.Title) + "  " + dim("["+section.Kind+"]"))
		out("")
	}

	// The delegation scopes are about who HOLDS the task, not what state it is
	// in, so they print one flat ranked list of delegation summaries instead of
	// the state-grouped view.
	if filter.DelegatedOnly() || filter.AgentReadyOnly() || filter.AwaitingReview() {
		for _, item := range items {
			out(delegationHeadline(queries, item))
			for _, line := range delegationPreviews(item) {
				out(line)
			}
		}
		if hidden != "" {
			out("")
			out(dim(hidden))
		}
		return 0
	}

	// The decline scope is about WHEN a proposal was declined, not what state it
	// is in — every row is CANCELLED — so it prints one flat newest-first list
	// with the decline date and the restore verb, the same way the delegation
	// scopes print who holds the task.
	if filter.RejectedOnly() {
		for _, item := range items {
			archived := ""
			if item.Source == store.SourceArchive {
				archived = dim("  (archived)")
			}
			out("  " + dim(item.Rejected+"  ") + format(item) + archived)
		}
		out("")
		out(dim("restore one with: tasks unreject \"<ref>\""))
		return 0
	}

	byState := map[string][]store.Item{}
	for _, item := range items {
		byState[item.State] = append(byState[item.State], item)
	}
	for _, state := range taskquery.StateOrder() {
		group, present := byState[state]
		if !present {
			continue
		}
		out(bold(state))
		// Priority orders the group; ties keep FILE order.
		//
		// This is a deliberate divergence, not a translation. tasks' cmd_list
		// sorts with a bare `sort_by { |i| i.priority || "Z" }`, and MRI's sort_by
		// is not stable, so rows that tie on priority come out wherever
		// introsort's partitioning left them. That order is reproducible for a
		// given array and meaningless as an order: capturing one unrelated task
		// into the same state group reshuffles rows you did not touch.
		//
		// Ruby's own read model already rejects this — TaskQueries#stable_sort
		// carries the source index precisely so the named views keep file order —
		// and cmd_list is the one place in the read path that never adopted it.
		// This stable file-order tie break is an intentional compatibility decision.
		sorted := append([]store.Item{}, group...)
		sort.SliceStable(sorted, func(left, right int) bool {
			return priorityKey(sorted[left]) < priorityKey(sorted[right])
		})
		for _, item := range sorted {
			due := shortDue(queries, item)
			if due != "" {
				due = "  " + due
			}
			archived := ""
			if item.Source == store.SourceArchive {
				archived = dim("  (archived)")
			}
			deferred := availabilityLabel(queries, item)
			recurring := ""
			if item.Recur != "" {
				recurring = dim("  ↻ " + recurSummary(item.Recur))
			}
			out(fmt.Sprintf("  %s%s%s%s%s", format(item), due, recurring, deferred, archived))
		}
		out("")
	}
	if hidden != "" {
		out(dim(hidden))
	}
	return 0
}

// hiddenNote is the line that keeps the default listing of a project from
// reading as all of its open work: how many open tasks it left out because
// they cannot be worked now, and the flag that lists them.
func hiddenNote(hidden, listed int) string {
	switch {
	case hidden == 0:
		return ""
	case listed == 0:
		return fmt.Sprintf("%d open, not available now (--unavailable)", hidden)
	}
	return fmt.Sprintf("%d more open, not available now (--unavailable)", hidden)
}

// unplacedNote says how many archived tasks a section-limited listing could
// not place. Without it an archive written before origins were recorded, or
// one whose former parent was deleted since, is indistinguishable from a
// section that never archived anything. It speaks of where a task was filed
// rather than of its project: the listing may be of an area or a list, and
// the tasks it could not place may have sat in either.
func unplacedNote(unplaced int) string {
	switch unplaced {
	case 0:
		return ""
	case 1:
		return "note: 1 archived task cannot be placed and is not listed here: " +
			"it was archived before v1.20.0, or what it was filed under was deleted"
	}
	return fmt.Sprintf("note: %d archived tasks cannot be placed and are not listed here: "+
		"they were archived before v1.20.0, or what they were filed under was deleted", unplaced)
}

// resolveListSection resolves `list --project <ref>` to the one section the
// listing is limited to.
//
// A ref that names a project names the same project here as it does for
// `project show <ref>`: the project resolver's candidates answer first, with
// its precedence and its refusals. That set is the projects wherever they
// live (under the Projects heading or marked inside an area), the areas and
// the saved lists. This read is wider in three ways, none of which changes
// what a project ref means:
//
//   - the exact id of any live section resolves, a subsection's included: it
//     is the id the HTTP `project` parameter takes;
//   - the Inbox and the Projects heading resolve by their line or their exact
//     title, so `Projects` lists the tasks of every project filed under it
//     rather than matching a longer title, and a fragment such as `box` still
//     names the project it names for `project show`;
//   - when none of those matches, a subsection (a plain list inside an area,
//     or a list nested inside a project or another list) is found by
//     `L<line>`, by exact title, then by a title fragment, the title a row's
//     `project` member carries, and what `capture --project` files under.
//
// Projects are matched ahead of subsections, always, so adding a list inside
// a project can never change which section an existing project ref resolves
// to. Marking a plain list as a project (`project place`) moves it from the
// second set to the first, which is the point of marking it.
//
// What each section IS comes from the one classifier (internal/outline, read
// through taskquery): the view that comes back carries that kind, and so does
// every candidate of a refusal.
func resolveListSection(args []string, queries *taskquery.Queries, ref string) (taskquery.ProjectView, int) {
	projects := classified(queries, projectRefCandidates(queries, false))
	headings := classified(queries, headingViews(queries))
	subsections := classified(queries, subsectionViews(queries))

	wanted := strings.TrimSpace(ref)
	for _, group := range [][]taskquery.ProjectView{projects, headings, subsections} {
		for _, view := range group {
			if view.ID != "" && strings.EqualFold(view.ID, wanted) {
				return view, 0
			}
		}
	}
	match := matchSectionRef(projects, ref)
	// The Inbox and the Projects heading answer to their line or their exact
	// title only. A fragment such as "box" means the project it matches, as it
	// does for `project show`, and never the Inbox. An exact heading beats a
	// project matched only by a fragment; a project with the same exact title
	// is a tie the reader settles.
	for _, heading := range headings {
		if !exactSectionRef(heading, ref) {
			continue
		}
		rivals := []taskquery.ProjectView{}
		for _, candidate := range append([]taskquery.ProjectView{match.view}, match.candidates...) {
			if candidate.ID != "" && exactSectionRef(candidate, ref) {
				rivals = append(rivals, candidate)
			}
		}
		if len(rivals) == 0 {
			return heading, 0
		}
		match = sectionMatch{candidates: append(rivals, heading)}
		break
	}
	if match.found {
		return match.view, 0
	}
	if len(match.candidates) > 1 {
		return taskquery.ProjectView{}, refuseSectionRef(args, "list", ref, match, "project", "", nil)
	}
	match = matchSectionRef(subsections, ref)
	if match.found {
		return match.view, 0
	}
	// Two subsections may share a title, so each candidate says where it sits.
	within := func(view taskquery.ProjectView) string {
		if parent, found := queries.SectionView(view.ParentID); found {
			return " (in " + parent.Title + ")"
		}
		return ""
	}
	return taskquery.ProjectView{}, refuseSectionRef(args, "list", ref, match, taskquery.SectionSubsection,
		"no section on line ", within)
}

// headingViews is the Inbox and the Projects heading: the structural sections
// a read may name, which no project verb acts on.
func headingViews(queries *taskquery.Queries) []taskquery.ProjectView {
	views := []taskquery.ProjectView{}
	for _, section := range queries.Sections() {
		if section.Kind != taskquery.SectionInbox && section.Kind != taskquery.SectionProjectsRoot {
			continue
		}
		if view, found := queries.SectionView(section.ID); found {
			views = append(views, view)
		}
	}
	return views
}

// exactSectionRef reports a ref that names this section by its `L<line>` or
// its whole title, not by a fragment of it.
func exactSectionRef(view taskquery.ProjectView, ref string) bool {
	wanted := strings.TrimSpace(ref)
	if match := projectLineRef.FindStringSubmatch(wanted); match != nil {
		line, _ := strconv.Atoi(match[1])
		return view.Line == line
	}
	return strings.EqualFold(strings.TrimSpace(view.Title), wanted)
}

// subsectionViews is every section the classifier calls a subsection: a plain
// list inside an area, or a list nested inside a project or another list, at
// any depth, in file order.
func subsectionViews(queries *taskquery.Queries) []taskquery.ProjectView {
	views := []taskquery.ProjectView{}
	for _, section := range queries.Sections() {
		if section.Kind != taskquery.SectionSubsection {
			continue
		}
		if view, found := queries.SectionView(section.ID); found {
			views = append(views, view)
		}
	}
	return views
}

// classified gives each view the classifier's kind for its section: `project`,
// `area`, `list`, `subsection`, `inbox` or `projects_root`, the words the
// outline and the HTTP section resources use. A project view's own kind has
// only `project`, `area` and `list`, and files the Inbox, the Projects heading
// and every subsection under one of those; the listing's opening line and a
// refusal's candidates say which section it really is.
func classified(queries *taskquery.Queries, views []taskquery.ProjectView) []taskquery.ProjectView {
	labelled := make([]taskquery.ProjectView, 0, len(views))
	for _, view := range views {
		if kind, found := queries.SectionKind(view.ID); found {
			view.Kind = kind
		}
		labelled = append(labelled, view)
	}
	return labelled
}

// readQueries takes the coherent snapshot every read surface renders from, and
// builds the reader's own view over it.
//
// The unsupported-schema gate lives HERE rather than in each command, for the
// reason Ruby learned the hard way: wired per command it drifted, with three
// call sites carrying it and thirty not, and nothing making the gap visible. A
// read that cannot interpret the file must refuse, not answer — an empty list
// and a list this build cannot read are indistinguishable to a caller.
func (s *surfaceContext) readQueries(args []string, action string) (*taskquery.Queries, int) {
	if status := s.refuseUnsupportedSchema(args, action); status != 0 {
		return nil, status
	}
	context, status := s.readContext()
	if status != 0 {
		return nil, status
	}
	snapshot, err := s.store.ReadSnapshot(true)
	if err != nil {
		return nil, abort(store.UnavailableMessage(err))
	}
	return s.queriesOver(snapshot, context), 0
}

// readCheckedQueries is readQueries for a read that must not answer from a
// store that fails its check. It takes ONE snapshot through the checked path,
// so the file that passed the check is the file the answer is computed from,
// and a large store is parsed once rather than once to list and again to
// validate.
func (s *surfaceContext) readCheckedQueries(args []string, action string) (*taskquery.Queries, int) {
	if status := s.refuseUnsupportedSchema(args, action); status != 0 {
		return nil, status
	}
	context, status := s.readContext()
	if status != 0 {
		return nil, status
	}
	checked, err := s.store.CheckedReadSnapshot()
	if err != nil {
		return nil, abort(store.UnavailableMessage(err))
	}
	switch {
	case checked.OK():
		return s.queriesOver(checked.Snapshot, context), 0
	case checked.Status == store.StatusStoreInvalid:
		return nil, abort(invalidStoreMessage(checked.Errors))
	}
	// Unavailable, or a schema the gate above did not see: the read's own
	// sentence says which.
	if len(checked.Errors) > 0 {
		return nil, abort(checked.Errors[0].Message)
	}
	return nil, abort("task file is invalid — run `tasks check`")
}

// invalidStoreMessage points at the check that will show the problem. Plain
// `tasks check` validates the live file only, so when the archive is the file
// that failed it would answer "ok" and send the reader in a circle.
func invalidStoreMessage(errors []store.Entry) string {
	for _, entry := range errors {
		if entry.Source != store.SourceArchive {
			return "task file is invalid — run `tasks check`"
		}
	}
	if len(errors) == 0 {
		return "task file is invalid — run `tasks check`"
	}
	return "archive file is invalid — run `tasks check --all-files`"
}

// readContext is the instant and zone a read renders in.
func (s *surfaceContext) readContext() (temporal.Context, int) {
	instant, err := determinism.NowForAdapter(env)
	if err != nil {
		return temporal.Context{}, abort(err.Error())
	}
	context, err := temporal.NewContext(instant, s.paths.Timezone, s.paths.TimeFormat)
	if err != nil {
		return temporal.Context{}, abort(err.Error())
	}
	return context, 0
}

// queriesOver builds the reader's view over one snapshot.
//
// The link configuration rides along because `show`, `links` and `open` all
// read it, and a read model built without it would silently answer "no
// links" for every task whose note uses a configured shorthand.
func (s *surfaceContext) queriesOver(snapshot *store.Snapshot, context temporal.Context) *taskquery.Queries {
	return taskquery.New(snapshot, context,
		taskquery.WithLinkConfig(s.paths.Links, s.paths.LinkSystems),
		taskquery.WithDocLinkPatterns(s.paths.DocLinkPatterns))
}

// format is one row's headline: the priority cookie, the title, and the
// context cluster.
func format(item store.Item) string {
	priority := ""
	if item.Priority != "" {
		priority = "[" + item.Priority + "] "
	}
	tag := ""
	if len(item.Contexts) > 0 {
		tag = dim("  " + strings.Join(item.Contexts, " "))
	}
	return priority + item.Title + tag
}

// priorityKey is Ruby's `item.priority || "Z"`: unprioritized sorts after C.
func priorityKey(item store.Item) string {
	if item.Priority == "" {
		return "Z"
	}
	return item.Priority
}

// shortDue is the small dated tag beside a row: "7/1", or "6/14 5:00p" when the
// stamp carries a wall time. It prefers the DEADLINE and falls back to the
// available-from date, marked with a leading "~" so "starts" never reads as
// "due". Colour grades it by proximity.
func shortDue(queries *taskquery.Queries, item store.Item) string {
	deadline, hasDeadline := queries.DeadlineValue(item)
	scheduled, hasScheduled := queries.ScheduledValue(item)
	value := deadline
	if !hasDeadline {
		if !hasScheduled {
			return ""
		}
		value = scheduled
	}
	days := value.Date.Sub(queries.Today())
	label := fmt.Sprintf("%d/%d", int(value.Date.Month), value.Date.Day)
	if !value.AllDay() {
		if projected, err := value.Projected(queries.Context()); err == nil {
			hour, minute, ok := splitClock(projected.Local)
			if ok {
				label = fmt.Sprintf("%d/%d %s", int(projected.Date.Month), projected.Date.Day,
					queries.Context().Clock(hour, minute))
				if value.Fixed() && value.Timezone != queries.Context().TimezoneID {
					label += " " + value.Timezone
				}
			}
		}
	}
	if !hasDeadline {
		label = "~" + label
	}
	return colorize(label, dueColor(days))
}

func splitClock(value string) (int, int, bool) {
	hourText, minuteText, found := strings.Cut(value, ":")
	if !found {
		return 0, 0, false
	}
	hour, hourErr := parseInt(hourText)
	minute, minuteErr := parseInt(minuteText)
	return hour, minute, hourErr == nil && minuteErr == nil
}

// availabilityLabel explains, in the row itself, why a task the list is showing
// is not workable now. `list --open` never reaches most of these — it filters
// unavailable rows out — but the deferred and unavailable scopes exist to show
// exactly those, and a row that appeared with no reason attached would be a
// mystery.
func availabilityLabel(queries *taskquery.Queries, item store.Item) string {
	if queries.Deferred(item) {
		return dim("  (on hold)")
	}
	availability := queries.AvailabilityFor(item)
	if availability.Available() || availability.Reason == taskquery.ReasonClosed {
		return ""
	}
	blocker, hasBlocker := queries.FindLive(availability.BlockerID)
	switch availability.Reason {
	case taskquery.ReasonScheduled:
		return dim("  (unavailable until " + temporalLabel(availability.Value) + leadSpanSuffix(queries, item) + ")")
	case taskquery.ReasonAncestorScheduled:
		// The effective gate, which for an ancestor with a lead is the derived
		// date rather than any stamp the ancestor carries.
		value := availability.Value
		if value == nil && hasBlocker {
			if scheduled, ok := queries.ScheduledValue(blocker); ok {
				value = &scheduled
			}
		}
		until := ""
		if value != nil {
			until = " until " + temporalLabel(value)
		}
		return dim("  (unavailable" + until + " via " + blockerName(blocker, hasBlocker, availability.BlockerID) + ")")
	case taskquery.ReasonAncestorOnHold:
		return dim("  (on hold via " + blockerName(blocker, hasBlocker, availability.BlockerID) + ")")
	case taskquery.ReasonProposed:
		// A proposal is unavailable because it awaits review, and who suggested
		// it is what the reviewer wants to see next to it.
		if item.ProposedBy != nil {
			return dim("  (proposed by " + item.ProposedBy.Name + ")")
		}
		return dim("  (unavailable)")
	default:
		return dim("  (unavailable)")
	}
}

func blockerName(blocker store.Item, found bool, id string) string {
	if found && blocker.Title != "" {
		return blocker.Title
	}
	return id
}

// temporalLabel spells a stored value in full: the date, then whatever
// qualifies it.
func temporalLabel(value *temporal.Value) string {
	if value == nil {
		return ""
	}
	text := value.Date.ISO()
	if value.LocalTime != "" {
		text += " " + value.LocalTime
	}
	if value.Timezone != "" {
		text += " " + value.Timezone
	}
	if value.Fold == 1 {
		text += " (later fold)"
	}
	return text
}

// leadSpanSuffix is " · 3w before 11/1" on a row a lead is hiding, so an
// unavailable review shows the intent beside the derived date rather than only
// the date it produced.
//
// The span is the STORED cookie, not its rendering. A list row is already dense
// — priority, title, contexts, date, recurrence, availability — and "3w" is
// what the file says and what `tasks lead` would take back. `show` has room for
// the sentence and spells it out there; this line does not.
func leadSpanSuffix(queries *taskquery.Queries, item store.Item) string {
	opens, hasOpens := queries.LeadOpens(item)
	if !hasOpens {
		return ""
	}
	availability := queries.AvailabilityFor(item)
	if availability.Value == nil || !availability.Value.Date.Equal(opens) {
		return ""
	}
	anchorText := item.Deadline
	if anchorText == "" {
		anchorText = item.Scheduled
	}
	anchor, ok := temporal.ParseDate(anchorText)
	if !ok {
		return ""
	}
	// An unparseable stored value prints nothing rather than echoing itself
	// into the middle of a row.
	if !lead.Span(item.Lead) {
		return ""
	}
	return fmt.Sprintf(" · %s before %d/%d", item.Lead, int(anchor.Month), anchor.Day)
}

// recurSummary is the human gloss of a stored recurrence value. An unparsable
// value echoes verbatim rather than being hidden.
func recurSummary(cookie string) string {
	if human := recur.Humanize(cookie); human != nil {
		return *human
	}
	return cookie
}

// delegationHeadline is the one-line summary the delegation scopes print
// instead of a state-grouped row: who holds the task, and in what capacity.
func delegationHeadline(queries *taskquery.Queries, item store.Item) string {
	marker := delegationFields(item.Delegation)
	if marker == nil {
		return "not delegated: " + item.Title
	}
	switch marker["status"] {
	case "delegated":
		// The mode is optional on a human delegation and appears only when the
		// owner stated one, so it joins the state rather than replacing it.
		if mode := marker["mode"]; mode != "" {
			return fmt.Sprintf("delegated → %s (%s, %s): %s",
				marker["assignee"], mode, item.State, item.Title)
		}
		return fmt.Sprintf("delegated → %s (%s): %s", marker["assignee"], item.State, item.Title)
	case "ready":
		// A named agent sent no mode decides how far to go, so the row says
		// only whom it waits for: `agent-ready for clara: …`.
		return "agent-ready" + record.DelegationModeLabel(marker["mode"]) + agentSuffix(marker) + ": " + item.Title
	case "claimed":
		if queries.AwaitingReview(item) {
			return fmt.Sprintf("result from %s: %s", marker["assignee"], item.Title)
		}
		return fmt.Sprintf("claimed by %s: %s", marker["assignee"], item.Title)
	default:
		return "delegated: " + item.Title
	}
}

// delegationPreviews are the lines under a list row: the briefing, then what
// has been said about the work since.
//
// A list is a scan, so each is previewed rather than printed: a paragraph per
// row would bury the rows. The full text is one `tasks show` away, and `--json`
// carries it whole — which is what an agent heartbeat reads, and the reason
// truncating here is safe.
func delegationPreviews(item store.Item) []string {
	lines := []string{}
	add := func(label, text string) {
		first, _, multiline := strings.Cut(text, "\n")
		preview := []rune(strings.TrimSpace(first))
		switch {
		case len(preview) == 0:
			return
		case len(preview) > delegationNotePreview:
			first = string(preview[:delegationNotePreview]) + "…"
		case multiline:
			first = string(preview) + " …"
		default:
			first = string(preview)
		}
		lines = append(lines, "    "+dim(label+": "+first))
	}
	add("note", delegationFields(item.Delegation)["note"])
	now := record.HandoverOf(item.Delegation)
	if now.SentBack != nil {
		add("sent back", now.SentBack.Text)
	}
	if now.Result != nil {
		add("result", now.Result.Text)
	} else if now.Progress != nil {
		add("progress", now.Progress.Text)
	}
	return lines
}

// delegationNotePreview bounds each previewed text. 72 runes is one
// terminal-friendly line beside the four-space indent.
const delegationNotePreview = 72

func init() {
	register("list", (*surfaceContext).list)
}
