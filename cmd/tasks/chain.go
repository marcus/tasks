package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

const chainUsage = "usage: tasks chain set [--once] <id>[:days] <id>[:days] ... | chain clear <id> | chain show <id>"

var chainID = regexp.MustCompile(`^[a-f0-9]{8}$`)

func init() { register("chain", (*surfaceContext).chain) }

func (s *surfaceContext) chain(args []string) int {
	pin, rest, pinned, status := takeFlagValue(args, "--if-match")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(rest, "--json", "--once")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) < 2 {
		return abort(chainUsage)
	}
	verb := rest[0]
	action := "chain " + verb
	if code := s.refuseUnsupportedSchema(args, action); code != 0 {
		return code
	}
	if flags["--once"] && verb != "set" {
		return abort(chainUsage)
	}
	change := store.ChainChange{Dissolve: verb == "clear", Once: flags["--once"]}
	switch verb {
	case "set":
		for _, text := range rest[1:] {
			id, count, given := strings.Cut(strings.ToLower(text), ":")
			if !chainID.MatchString(id) {
				return abort(chainUsage)
			}
			step := store.ChainStep{ID: id}
			if given {
				days, err := strconv.Atoi(count)
				if err != nil {
					return abort("expected a whole number of days after the colon")
				}
				step.DelayDays = days
			}
			change.Steps = append(change.Steps, step)
		}
		change.ID = change.Steps[0].ID
	case "clear", "show":
		change.ID = strings.ToLower(rest[1])
		if len(rest) != 2 || !chainID.MatchString(change.ID) || (verb == "show" && pinned) {
			return abort(chainUsage)
		}
	default:
		return abort(chainUsage)
	}
	read, err := s.store.CheckedReadSnapshot()
	if err != nil {
		return abort(store.UnavailableMessage(err))
	}
	if !read.OK() {
		return abort("run tasks check before editing the chain")
	}
	if verb == "show" {
		byID := map[string]store.Item{}
		for _, item := range read.Snapshot.Items() {
			byID[item.ID] = item
		}
		ids := read.Snapshot.ChainIDs(change.ID)
		if len(ids) == 0 {
			return abort("this task is not part of a chain")
		}
		ordered := make([]store.Item, 0, len(ids))
		for _, id := range ids {
			ordered = append(ordered, byID[id])
		}
		if flags["--json"] {
			w := jsonout.New()
			w.BeginObject()
			w.KeyStr("store_revision", read.StoreRevision)
			w.KeyBool("repeat", ordered[0].Chain.Repeating)
			w.Key("steps")
			w.BeginArray()
			for _, item := range ordered {
				w.BeginObject()
				w.KeyStr("id", item.ID)
				w.KeyStr("title", item.Title)
				w.KeyInt("delay_days", item.Chain.DelayDays)
				w.EndObject()
			}
			w.EndArray()
			w.EndObject()
			out(w.String())
		} else {
			for i, item := range ordered {
				line := fmt.Sprintf("%d. %s  %s", i+1, item.ID, item.Title)
				if item.Chain.NextID != "" {
					line += "  → " + chainWait(item.Chain.DelayDays)
				}
				out(line)
			}
		}
		return 0
	}
	change.ExpectedRevision = read.StoreRevision
	if pinned {
		change.ExpectedRevision = pin
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	result := app.ChangeChain(change).MutationResult
	if !result.OK() {
		return mutationResultFailed(result, args, action, defaultText(result.FirstError(), "could not "+verb+" the chain. Check the task IDs."))
	}
	if !flags["--json"] {
		if change.Dissolve {
			out("Removed chain. Remaining tasks stay open.")
		} else {
			out("Current step: " + change.ID)
		}
	}
	return s.reportTouchedSnapshot(result.ReadSnapshot, result.TouchedIDs, flags["--json"], func(w *jsonout.Writer) { w.KeyStr("store_revision", result.StoreRevision) })
}

func chainWait(days int) string {
	if days == 0 {
		return "immediately"
	}
	return "after " + pluralize(days, "day")
}
