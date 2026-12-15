package main

import (
	"strings"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/record"
)

// delegationTargets prints where work was recently delegated: the recent
// targets every picker offers, newest first, one per target with the mode it
// was last used with. It is the CLI read of the snapshot's
// `delegation_targets`, computed by the same application function.
func (s *surfaceContext) delegationTargets(args []string) int {
	flags, rest, err := takeFlags(args, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 0 {
		return abort("usage: tasks delegation-targets [--json]")
	}
	queries, status := s.readQueries(args, "delegation-targets")
	if status != 0 {
		return status
	}
	targets := application.DelegationTargetsFrom(queries.LiveItems(), queries.Snapshot().ArchiveDelegationItems())
	if flags["--json"] {
		w := jsonWriter()
		w.BeginArray()
		for _, target := range targets {
			w.BeginObject()
			w.KeyStr("kind", target.Kind)
			w.KeyStrOrNull("agent", target.Agent)
			w.KeyStrOrNull("assignee", target.Assignee)
			w.KeyStrOrNull("mode", target.Mode)
			w.KeyStr("at", target.At)
			w.EndObject()
		}
		w.EndArray()
		if err := w.Err(); err != nil {
			return abort(err.Error())
		}
		out(w.String())
		return 0
	}
	if len(targets) == 0 {
		out("No delegation targets yet.")
		return 0
	}
	for _, target := range targets {
		out(delegationTargetLine(target))
	}
	return 0
}

// delegationTargetLine is one target as a person reads it: `clara · research`,
// `any agent · implement`, `pat@example.com` or `pat@example.com · refine`.
func delegationTargetLine(target application.DelegationTarget) string {
	name := target.Assignee
	if target.Kind == "agent" {
		name = target.Agent
		if name == "" {
			name = "any agent"
		}
	}
	parts := []string{name}
	switch target.Mode {
	case "":
	case record.ModeOpen:
		parts = append(parts, "agent decides")
	default:
		parts = append(parts, target.Mode)
	}
	return strings.Join(parts, " · ")
}

func init() {
	register("delegation-targets", (*surfaceContext).delegationTargets)
}
