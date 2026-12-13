package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/updatestamp"
)

const moveUsage = `tasks move <ref> (--top | ("Section" | --under <ref> | --root) [--before <ref>] [--store-revision REV] | --before <ref> [--store-revision REV])`

// move relocates a task's subtree. Only --before can infer a destination.
// --top is the legacy enclosing-section operation, never a root placement.
func (s *surfaceContext) move(args []string) int {
	under, rest, hasUnder, status := takeFlagValue(args, "--under")
	if status != 0 {
		return status
	}
	before, rest, hasBefore, status := takeFlagValue(rest, "--before")
	if status != 0 {
		return status
	}
	pin, rest, pinned, status := takeFlagValue(rest, "--store-revision")
	if status != 0 {
		return status
	}
	if pinned && strings.TrimSpace(pin) == "" {
		return abort("--store-revision needs a revision (see tasks history --json)")
	}
	if (hasUnder && strings.TrimSpace(under) == "") || (hasBefore && strings.TrimSpace(before) == "") {
		return abort("usage: " + moveUsage)
	}
	flags, rest, err := takeFlags(rest, "--dry-run", "--json", "--include-done", "--top", "--root")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: " + moveUsage)
	}
	ref := rest[0]
	section := joinPositional(rest[1:])
	top := flags["--top"]

	destinations := 0
	for _, given := range []bool{section != "", hasUnder, top, flags["--root"]} {
		if given {
			destinations++
		}
	}
	if destinations > 1 || (!hasBefore && destinations == 0) || (top && (hasBefore || pinned)) {
		return abort("usage: " + moveUsage)
	}

	queries, status := s.readQueries(args, "move")
	if status != 0 {
		return status
	}
	// A PROPOSED task resolves here exactly as `priority`, `retitle`, `tag` and
	// `note` resolve one: filing a proposal is a LOCATION change, not a decision
	// about it, and the store keeps the state untouched. Refusing it would leave
	// an agent's proposal stranded wherever it was captured, with the only fix
	// being an approval it has no authority to make.
	item, code := resolveRef(queries, ref, refScope{
		includeDone: flags["--include-done"], includeProposed: true,
	})
	if code != 0 {
		return code
	}
	if item.ID == "" {
		return abort("task has no stable id")
	}

	switch {
	case hasBefore || flags["--root"] || pinned:
		return s.movePlacement(args, queries, item, before, under, section, pin, flags)
	case top:
		return s.moveTop(args, queries, item, flags)
	case under != "":
		return s.moveUnder(args, queries, item, under, flags)
	default:
		return s.moveToSection(args, item, section, flags)
	}
}

// movePlacement resolves CLI refs and leaves structural checks to the same
// changeset for previews and writes. The task revision comes from the snapshot
// that resolved the source, even when another writer edits it in the meantime.
func (s *surfaceContext) movePlacement(args []string, queries *taskquery.Queries, item store.Item,
	before, under, section, pin string, flags map[string]bool) int {

	scope := refScope{includeDone: flags["--include-done"], includeProposed: proposalDestinations(item)}
	var anchor store.Item
	if before != "" {
		var code int
		anchor, code = resolveRef(queries, before, scope)
		if code != 0 {
			return code
		}
		if anchor.ID == "" {
			return abort("anchor task has no stable id")
		}
		if anchor.ID == item.ID {
			return abort("can't place a task before itself")
		}
		if anchor.State == "PROPOSED" && !scope.includeProposed {
			return abort("can't place accepted work before a proposed task")
		}
	}

	writer := s.writeStore()
	parentID, kind, title := store.RootParent, "root", ""
	switch {
	case under != "":
		parent, code := resolveRef(queries, under, scope)
		if code != 0 {
			return code
		}
		parentID, kind, title = parent.ID, "task", parent.Title
	case section != "":
		parent, found := writer.SectionNamed(section)
		if !found {
			return abort(`could not move (no "` + section + `" section?)`)
		}
		parentID, kind, title = parent.String("id"), "section", parent.String("title")
	case !flags["--root"] && anchor.HasParent:
		node := queries.NodeFor(anchor)
		if node == nil || node.Parent == nil {
			return abort("anchor has no live task or section parent")
		}
		parentID, kind, title = node.Parent.ID, "section", node.Parent.Title
		if node.Parent.Task() {
			kind = "task"
		}
	}

	destination := "at the file root"
	switch kind {
	case "task":
		destination = `under task "` + title + `"`
	case "section":
		destination = `in section "` + title + `"`
	}
	summary := ` "` + item.Title + `" ` + destination
	label := "move " + destination + ": " + item.Title
	if before != "" {
		summary += ` before "` + anchor.Title + `"`
		label = "move before " + anchor.Title + ": " + item.Title
	}
	if flags["--dry-run"] {
		dir, cleanup, err := copyStoreToTemp(s.paths.Org, s.paths.Archive)
		if err != nil {
			return abort(err.Error())
		}
		defer cleanup()
		writer = s.previewStore(dir)
	}
	context, status := s.temporalContext()
	if status != 0 {
		return status
	}
	placement := store.Placement{ParentID: parentID, BeforeID: anchor.ID, StoreRevision: pin}
	result := settlePatch(writer.ApplyChangeset(store.Changeset{
		ID: item.ID, Changes: []store.Change{{Field: store.FieldLocation, Value: placement.Value()}},
		ExpectedRevision: queries.Snapshot().RevisionFor(item), HistoryLabel: label,
		Today: context.LocalDate().ISO(), Context: context,
	}))
	switch result.Status {
	case store.MutationTooDeep:
		return abort(depthRefusal(s.paths.MaxDepth))
	case store.MutationCycle:
		return abort("can't place a task relative to its own subtree")
	case store.MutationConflict:
		if kind == "root" {
			return abort(`"` + anchor.Title + `" is not at the file root`)
		}
		return abort(`"` + anchor.Title + `" is not directly ` + destination)
	case store.MutationStale:
		return mutationResultFailed(result, args, "move", "the task list changed. Reload before moving.")
	}
	if code := mutationResultFailed(result, args, "move", "could not place task "+destination); code != 0 {
		return code
	}
	if flags["--dry-run"] {
		out("would move" + summary)
		out(taskquery.Headline(item))
		return 0
	}

	if flags["--json"] {
		return s.reportTouchedSnapshot(result.ReadSnapshot, []string{item.ID}, true,
			func(w *jsonout.Writer) {
				w.Key("placement")
				w.BeginObject()
				w.KeyStr("parent_id", parentID)
				w.KeyStr("parent_type", kind)
				w.KeyStrOrNull("parent_title", title)
				w.KeyStrOrNull("before_id", anchor.ID)
				w.KeyStrOrNull("before_title", anchor.Title)
				w.EndObject()
			})
	}
	verb := "moved"
	if result.Status == store.MutationNoChange {
		verb = "already placed"
	}
	out(verb + summary)
	return s.reportTouched(result, []string{item.ID}, false)
}

// moveTop unnests a task to its enclosing section.
//
// It is deliberately NOT forced: a task already parented to its section is a
// clean no-op that burns no undo slot, which is the difference between "move
// this" and "make sure it is here".
func (s *surfaceContext) moveTop(args []string, queries *taskquery.Queries, item store.Item,
	flags map[string]bool) int {

	if flags["--dry-run"] {
		out("would unnest to top level: " + taskquery.Headline(item))
		return 0
	}
	writer := s.writeStore()
	sectionID := nearestSectionID(queries, item.ID)
	if sectionID == "" {
		return abort("failed to unnest")
	}
	result := s.patchLocation(writer, item, sectionID, "unnest: "+item.Title, false)
	if status := mutationResultFailed(result, args, "move", "failed to unnest"); status != 0 {
		return status
	}
	if result.Status == store.MutationNoChange {
		out("already at top level")
		out(taskquery.Headline(item))
		return 0
	}
	return s.reportTouched(result, []string{item.ID}, flags["--json"])
}

// moveUnder nests a task below another task. This is the one destination the
// nesting cap applies to, because it is the only one that can deepen a subtree.
func (s *surfaceContext) moveUnder(args []string, queries *taskquery.Queries, item store.Item,
	under string, flags map[string]bool) int {

	parent, code := resolveRef(queries, under, refScope{includeProposed: proposalDestinations(item)})
	if code != 0 {
		return code
	}
	if flags["--dry-run"] {
		out(`would nest under "` + parent.Title + `": ` + taskquery.Headline(item))
		return 0
	}
	result := s.patchLocation(s.writeStore(), item, parent.ID,
		"nest under "+parent.Title+": "+item.Title, true)
	if result.Status == store.MutationTooDeep {
		return abort(depthRefusal(s.paths.MaxDepth))
	}
	if result.Status == store.MutationCycle {
		return abort("can't nest a task under its own subtree")
	}
	if status := mutationResultFailed(result, args, "move",
		`could not nest under "`+parent.Title+`"`); status != 0 {
		return status
	}
	return s.reportTouched(result, []string{item.ID}, flags["--json"])
}

// moveToSection files a task directly under a named heading. The name is
// resolved through the store's own widening tiers, so a nested project
// sub-section is reachable by name and not only a top-level heading.
func (s *surfaceContext) moveToSection(args []string, item store.Item, section string,
	flags map[string]bool) int {

	if flags["--dry-run"] {
		out("would move to " + rubyInspectQuote(section) + ": " + taskquery.Headline(item))
		return 0
	}
	writer := s.writeStore()
	target, found := writer.SectionNamed(section)
	if !found {
		return abort(`could not move (no "` + section + `" section?)`)
	}
	result := s.patchLocation(writer, item, target.String("id"),
		"move → "+section+": "+item.Title, true)
	if status := mutationResultFailed(result, args, "move",
		`could not move (no "`+section+`" section?)`); status != 0 {
		return status
	}
	return s.reportTouched(result, []string{item.ID}, flags["--json"])
}

// patchLocation is the shared single-field write behind the three append forms.
func (s *surfaceContext) patchLocation(writer *store.Store, item store.Item, parentID, label string,
	force bool) store.MutationResult {

	today, status := s.today()
	if status != 0 {
		return store.MutationResult{Status: store.MutationUnavailable}
	}
	return settlePatch(writer.Patch(store.PatchRequest{
		ID: item.ID, Field: store.FieldLocation, Value: store.TextValue(parentID),
		Expected: patchBaseline(writer, item.ID, store.FieldLocation),
		Label:    label, Today: today, Force: force,
	}))
}

// depthRefusal is the nesting cap's one message, shared by `move --under` and
// the anchored move so a user reads the same fix either way.
func depthRefusal(maxDepth int) string {
	return fmt.Sprintf("would exceed max depth %d (max_depth config / TASKS_MAX_DEPTH)", maxDepth)
}

// copyStoreToTemp makes an isolated byte-for-byte copy of both files.
//
// A dry run must be able to run the REAL write path — that is the only way its
// verdict can be trusted — while leaving the configured files and journal
// untouched. Copying is what makes those two requirements compatible.
func copyStoreToTemp(org, archive string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "tasks-move-preview")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	source, err := os.ReadFile(org)
	if err != nil {
		source = []byte{}
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks.jsonl"), source, 0o600); err != nil {
		cleanup()
		return "", func() {}, err
	}
	if archived, err := os.ReadFile(archive); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "archive.jsonl"), archived, 0o600); err != nil {
			cleanup()
			return "", func() {}, err
		}
	}
	return dir, cleanup, nil
}

// previewStore is a writable store over the copied files, with its journal
// inside the same temporary directory. Nothing it does can reach the real
// history.
func (s *surfaceContext) previewStore(dir string) *store.Store {
	options := store.Options{
		JournalDir:    filepath.Join(dir, "journal"),
		Device:        updatestamp.Device(env),
		CoalesceScope: coalesceScope(),
		MaxDepth:      s.paths.MaxDepth,
		UndoLimit:     journal.Limit,
		Modes:         s.paths.Modes(),
	}
	if clock := determinism.Clock(env); clock != nil {
		options.Now = clock
	}
	return store.NewWriter(filepath.Join(dir, "tasks.jsonl"), filepath.Join(dir, "archive.jsonl"),
		options)
}

// proposalDestinations is whether a move's DESTINATION refs (the `--under`
// parent, the `--before` anchor) may name a PROPOSED task.
//
// They may exactly when the subtree being moved is itself a proposal, which is
// the same rule `capture --under` applies to a new proposal's parent. The store
// settles a proposal tree leaves-first, so a proposal under a proposal is legal
// while accepted work under an undecided one is not. Leaving the tier closed for
// accepted work is what keeps that refusal at ref resolution — naming the state
// that blocked it — instead of a store refusal after the destination was
// accepted.
func proposalDestinations(item store.Item) bool { return item.State == "PROPOSED" }

// nearestSectionID walks up to the task's nearest ancestor SECTION. A rootless
// task has no top-level destination, which is the refusal `move --top` reports.
func nearestSectionID(queries *taskquery.Queries, id string) string {
	snapshot := queries.Snapshot()
	byID := map[string]record.Record{}
	for _, parsed := range snapshot.LiveRecords() {
		if key := parsed.String("id"); key != "" {
			byID[key] = parsed
		}
	}
	current, ok := byID[id]
	if !ok {
		return ""
	}
	for {
		parent := current.String("parent")
		if parent == "" {
			return ""
		}
		next, ok := byID[parent]
		if !ok {
			return ""
		}
		if next.String("type") == "section" {
			return next.String("id")
		}
		current = next
	}
}

func init() {
	register("move", (*surfaceContext).move)
}
