package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/marcus/tasks/internal/store"
)

const restoreUsage = "usage: tasks restore <id> [--dry-run] [--keep-closed] [--if-match REV] [--json] | tasks restore --sections [--json]"

func init() { register("restore", (*surfaceContext).restoreArchived) }

func (s *surfaceContext) restoreArchived(args []string) int {
	pin, rest, pinned, status := takeFlagValue(args, "--if-match")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(rest, "--json", "--dry-run", "--keep-closed", "--sections")
	if err != nil {
		return abort(err.Error())
	}
	if status := s.refuseUnsupportedSchema(args, "restore"); status != 0 {
		return status
	}
	if flags["--sections"] {
		if len(rest) > 0 || pinned || flags["--dry-run"] || flags["--keep-closed"] {
			return abort(restoreUsage)
		}
		read, err := s.store.CheckedReadSnapshot()
		if err != nil {
			return abort(store.UnavailableMessage(err))
		}
		if !read.OK() {
			return abort("run tasks check --all-files before reading the archive")
		}
		sections := read.Snapshot.ArchiveSections()
		if flags["--json"] {
			return restoreJSON(sections, read.StoreRevision)
		}
		for _, section := range sections {
			out(fmt.Sprintf("%s  %s (%s)", section.ID, section.Title, pluralize(section.TaskCount, "task")))
		}
		return 0
	}
	if len(rest) != 1 || !chainID.MatchString(strings.ToLower(rest[0])) || (pinned && pin == "") {
		return abort(restoreUsage)
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	options := store.RestoreRequest{ID: strings.ToLower(rest[0]), KeepClosed: flags["--keep-closed"], Preview: flags["--dry-run"], ExpectedRevision: pin}
	if !pinned && !options.Preview {
		options.ExpectedRevision, err = app.StoreRevision()
		if err != nil {
			return abort(store.UnavailableMessage(err))
		}
	}
	result := app.RestoreArchived(options)
	if !result.OK() {
		message := defaultText(result.FirstError(), "could not restore from the archive")
		switch result.Status {
		case store.MutationStale:
			message = "the library changed. Preview the restore again."
		case store.MutationNotFound:
			message = "no archived task or section with that id"
		}
		return mutationResultFailed(result.MutationResult, args, "restore", message)
	}
	plan := result.Plan
	if flags["--json"] {
		return restoreJSON(plan, result.StoreRevision)
	}
	verb := "would restore"
	if plan.Restored {
		verb = "restored"
	}
	hint := ""
	if plan.Fallback {
		hint = " (original location unavailable)"
	}
	out(fmt.Sprintf("%s %s and %s to %s%s", verb, plan.Title, pluralize(plan.DescendantCount, "descendant"), plan.DestinationTitle, hint))
	return 0
}

func restoreJSON(data any, revision string) int {
	raw, err := json.Marshal(map[string]any{"data": data, "meta": map[string]string{"store_revision": revision}})
	if err != nil {
		return abort(err.Error())
	}
	out(string(raw))
	return 0
}
