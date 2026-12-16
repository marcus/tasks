package main

import (
	"fmt"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/temporal"
)

const snapshotUsage = "tasks snapshot [--closed all|today|none] [--archive] [--include history,capabilities] [--json]"

func init() { register("snapshot", (*surfaceContext).snapshot) }

func (s *surfaceContext) snapshot(args []string) int {
	closed, args, supplied, status := takeFlagValue(args, "--closed")
	if status != 0 {
		return status
	}
	if !supplied {
		closed = "all"
	}
	include, args, supplied, status := takeFlagValue(args, "--include")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(args, "--archive", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) > 0 || supplied && include == "" {
		return abort("usage: " + snapshotUsage)
	}
	context, status := s.temporalContext()
	if status != 0 {
		return status
	}
	options, err := api.LibraryOptions(s.paths, s.writeStore, func() temporal.Context { return context })
	if err != nil {
		return abort(err.Error())
	}
	server, err := api.New(options)
	if err != nil {
		return abort(err.Error())
	}
	document, err := server.SnapshotJSON(flags["--archive"], closed, include)
	if err != nil {
		return abort(err.Error())
	}
	fmt.Println(string(document))
	return 0
}
