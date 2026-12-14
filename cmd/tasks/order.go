package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/store"
)

const orderUsage = `tasks order <view> <ref> [<ref>...] [--store-revision REV] [--json] | tasks order <view> --clear [--store-revision REV] [--json]`

// order sets a view's own task order (ADR 0019): the listed tasks get ranks
// in the view so that they sort in the order given, and --clear removes the
// view's ranks from every task. A view is a client's key, such as `today` or
// `smart:<uuid>`; the store orders whatever it is given and computes nothing
// about which tasks the view shows.
func (s *surfaceContext) order(args []string) int {
	pin, rest, pinned, status := takeFlagValue(args, "--store-revision")
	if status != 0 {
		return status
	}
	if pinned && strings.TrimSpace(pin) == "" {
		return abort("--store-revision needs a revision (see tasks history --json)")
	}
	flags, rest, err := takeFlags(rest, "--json", "--clear")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" || flags["--clear"] == (len(rest) > 1) {
		return abort("usage: " + orderUsage)
	}
	view, refs := rest[0], rest[1:]

	var ids []string
	if !flags["--clear"] {
		queries, status := s.readQueries(args, "order")
		if status != 0 {
			return status
		}
		// Any live task can hold a rank, whatever its state: a view decides
		// which tasks it shows, and the store only keeps their order.
		for _, ref := range refs {
			item, code := resolveRef(queries, ref, refScope{includeDone: true, includeProposed: true})
			if code != 0 {
				return code
			}
			if item.ID == "" {
				return abort("task has no stable id")
			}
			ids = append(ids, item.ID)
		}
	}

	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	action := "order"
	var result store.MutationResult
	if flags["--clear"] {
		result = app.ClearViewOrder(view, pin, nil).MutationResult
	} else {
		result = app.OrderView(view, ids, pin, nil).MutationResult
	}
	summary := defaultText(result.FirstError(), "could not order "+strconv.Quote(view))
	if result.Status == store.MutationStale {
		summary = "the task list changed. Reload before ordering."
	}
	if code := mutationResultFailed(result, args, action, summary); code != 0 {
		return code
	}

	changed := result.Status == store.MutationOK
	touched := nonNilStrings(result.TouchedIDs)
	if flags["--json"] {
		document, _ := json.Marshal(struct {
			View    string   `json:"view"`
			TaskIDs []string `json:"task_ids"`
			Changed bool     `json:"changed"`
		}{view, touched, changed})
		out(string(document))
		return 0
	}
	switch {
	case !changed && flags["--clear"]:
		out(strconv.Quote(view) + " has no order of its own")
	case !changed:
		out(strconv.Quote(view) + " is already in that order")
	case flags["--clear"]:
		out(fmt.Sprintf("cleared %s's order from %s (undo restores it)", strconv.Quote(view), pluralize(len(touched), "task")))
	default:
		out(fmt.Sprintf("ordered %s: re-ranked %s (undo restores it)", strconv.Quote(view), pluralize(len(touched), "task")))
	}
	return 0
}

func init() {
	register("order", (*surfaceContext).order)
}
