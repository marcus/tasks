package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/checklist"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

const checklistUsage = `usage: tasks checklist <ref> [add "text" [--note "text"] | heading "text" | check <n> | uncheck <n> | cancel <n> | uncancel <n> | remove <n> | --set-json '[...]'] [--json] [--dry-run]`

// checklist reads or changes a task's structured checklist (ADR 0018). Items
// are numbered from 1 in order, headings included. Every change replaces the
// whole field under the store's own baseline, the same write PATCH
// `checklist` makes.
func (s *surfaceContext) checklist(args []string) int {
	if refusal := s.refuseUnsupportedSchema(args, "checklist"); refusal != 0 {
		return refusal
	}
	note, args, _, status := takeFlagValue(args, "--note")
	if status != 0 {
		return status
	}
	setJSON, args, setting, status := takeFlagValue(args, "--set-json")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(args, "--dry-run", "--json", "--include-done")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return abort(checklistUsage)
	}
	queries, status := s.readQueries(args, "checklist")
	if status != 0 {
		return status
	}
	item, code := resolveRef(queries, rest[0], refScope{includeDone: flags["--include-done"], includeProposed: true})
	if code != 0 {
		return code
	}
	verb := ""
	if len(rest) > 1 {
		verb = rest[1]
	}
	if verb == "" && !setting {
		items, _ := checklist.Parse(item.Checklist)
		return printChecklist(item, items, flags["--json"])
	}
	// The change is computed from the store's own baseline, and the write is
	// pinned to it, so an edit made in between refuses rather than vanishing.
	writer := s.writeStore()
	expected, found := writer.ExpectedFor(item.ID, store.FieldChecklist)
	if !found {
		if message := writer.LastLockError(); message != "" {
			return abort(message)
		}
		return abort("cannot change checklist: task is missing or the file is invalid — run `tasks check`")
	}
	items, _ := checklist.Parse(json.RawMessage(expected))

	number := func() (int, bool) {
		if len(rest) != 3 {
			return 0, false
		}
		n, err := strconv.Atoi(rest[2])
		return n - 1, err == nil && n >= 1 && n <= len(items)
	}
	text := ""
	if len(rest) > 2 {
		text = joinPositional(rest[2:])
	}
	next := append([]checklist.Item(nil), items...)
	describe := ""
	switch {
	case setting:
		if verb != "" {
			return abort(checklistUsage)
		}
		if trimmed := strings.TrimSpace(setJSON); !strings.HasPrefix(trimmed, "[") {
			return abort("--set-json needs a JSON array; use '[]' to clear the checklist")
		}
		parsed, problems := checklist.Parse(json.RawMessage(setJSON))
		if len(problems.Errors) > 0 {
			return abort("checklist: " + strings.Join(problems.Errors, "; "))
		}
		next, describe = parsed, "replace checklist"
	case verb == "add" && text != "":
		next, describe = append(next, checklist.Item{Title: text, Note: note}), "add "+strconv.Quote(text)
	case verb == "heading" && text != "":
		next, describe = append(next, checklist.Item{Heading: text}), "add heading "+strconv.Quote(text)
	case verb == "check" || verb == "uncheck":
		index, ok := number()
		if !ok || items[index].IsHeading() {
			return abort(verb + " needs the number of an entry (see `tasks checklist " + rest[0] + "`)")
		}
		next[index].Done = verb == "check"
		if next[index].Done {
			next[index].Cancelled = false
		}
		describe = verb + " " + strconv.Quote(items[index].Title)
	case verb == "cancel" || verb == "uncancel":
		index, ok := number()
		if !ok || items[index].IsHeading() {
			return abort(verb + " needs the number of an entry (see `tasks checklist " + rest[0] + "`)")
		}
		next[index].Cancelled = verb == "cancel"
		if next[index].Cancelled {
			next[index].Done = false
		}
		describe = verb + " " + strconv.Quote(items[index].Title)
	case verb == "remove":
		index, ok := number()
		if !ok {
			return abort("remove needs an item number (see `tasks checklist " + rest[0] + "`)")
		}
		next = append(next[:index:index], next[index+1:]...)
		describe = "remove item " + rest[2]
	default:
		return abort(checklistUsage)
	}
	if _, problems := checklist.Parse(checklist.Encode(next)); len(problems.Errors) > 0 {
		return abort("checklist: " + problems.Errors[0])
	}
	if flags["--dry-run"] {
		out("would " + describe + " on " + taskquery.Headline(item))
		return 0
	}
	today, status := s.today()
	if status != 0 {
		return status
	}
	context, status := s.temporalContext()
	if status != 0 {
		return status
	}
	return s.finishPatch(writer.Patch(store.PatchRequest{
		ID: item.ID, Field: store.FieldChecklist, Value: store.ChecklistValue(next),
		Expected: expected, Label: "checklist: " + item.Title, Today: today, Context: context,
	}), args, item, "checklist", "failed to change checklist", flags["--json"])
}

func printChecklist(item store.Item, items []checklist.Item, asJSON bool) int {
	if asJSON {
		raw := checklist.Encode(items)
		if raw == nil {
			raw = json.RawMessage("[]")
		}
		out(`{"id":` + strconv.Quote(item.ID) + `,"checklist":` + string(raw) + `}`)
		return 0
	}
	if len(items) == 0 {
		out(taskquery.Headline(item) + " has no checklist")
		return 0
	}
	for index, entry := range items {
		switch {
		case entry.IsHeading():
			out(fmt.Sprintf("%3d  %s", index+1, bold(entry.Heading)))
		default:
			box := "[ ]"
			switch {
			case entry.Done:
				box = "[x]"
			case entry.Cancelled:
				box = "[-]"
			}
			out(fmt.Sprintf("%3d  %s %s", index+1, box, entry.Title))
			if entry.Note != "" {
				out("       " + dim(entry.Note))
			}
		}
	}
	return 0
}

// migrate runs a one-time library migration. `checklists` moves "- [ ]"
// body lines into each task's structured checklist (ADR 0018);
// `cancelled-checklist-items` turns entries imported as done with a
// " (canceled)" suffix into cancelled entries (daymark GH #36). Each is
// idempotent and one undo step.
func (s *surfaceContext) migrate(args []string) int {
	flags, rest, err := takeFlags(args, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || (rest[0] != "checklists" && rest[0] != "cancelled-checklist-items") {
		return abort("usage: tasks migrate checklists|cancelled-checklist-items [--json]")
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	cancelled := rest[0] == "cancelled-checklist-items"
	outcome := app.MigrateChecklists(nil)
	if cancelled {
		outcome = app.MigrateCancelledChecklistItems(nil)
	}
	if status := mutationResultFailed(outcome.MutationResult, args, "migrate", "failed to migrate checklists"); status != 0 {
		return status
	}
	ids, skipped := outcome.TouchedIDs, outcome.Summary.SkippedIDs
	if flags["--json"] {
		raw, _ := json.Marshal(nonNilStrings(ids))
		left, _ := json.Marshal(nonNilStrings(skipped))
		out(`{"migrated_ids":` + string(raw) + `,"skipped_ids":` + string(left) + `}`)
		return 0
	}
	if cancelled {
		if len(ids) == 0 {
			out(`no checklist items marked " (canceled)" to convert`)
		} else {
			out(fmt.Sprintf(`marked the " (canceled)" checklist items of %s as cancelled (undo restores them)`, pluralize(len(ids), "task")))
		}
		return 0
	}
	if len(ids) == 0 {
		out("no checklists to migrate")
	} else {
		out(fmt.Sprintf("moved the checklists of %s into their checklist field (undo restores them)", pluralize(len(ids), "task")))
	}
	if len(skipped) > 0 {
		out(fmt.Sprintf("left %s as they were: a checklist line is too long or there are more than %d (%s); shorten them and run this again",
			pluralize(len(skipped), "task"), checklist.MaxItems, strings.Join(skipped, ", ")))
	}
	return 0
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func init() {
	register("checklist", (*surfaceContext).checklist)
	register("migrate", (*surfaceContext).migrate)
}
