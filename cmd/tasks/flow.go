package main

import (
	"io"
	"os"
	"strings"

	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
)

func init() { register("flow", (*surfaceContext).flow) }

const flowUsage = "usage: tasks flow set <id> --file <path|-> | flow show|clear|weather-ready <id>"

func (s *surfaceContext) flow(args []string) int {
	path, rest, hasFile, status := takeFlagValue(args, "--file")
	if status != 0 {
		return status
	}
	pin, rest, pinned, status := takeFlagValue(rest, "--if-match")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 2 || !chainID.MatchString(strings.ToLower(rest[1])) {
		return abort(flowUsage)
	}
	action, id := rest[0], strings.ToLower(rest[1])
	if (action == "set") != hasFile || (pinned && action == "show") {
		return abort(flowUsage)
	}
	switch action {
	case "set", "clear", "show", "weather-ready":
	default:
		return abort(flowUsage)
	}
	if code := s.refuseUnsupportedSchema(args, "flow "+action); code != 0 {
		return code
	}
	read, err := s.store.CheckedReadSnapshot()
	if err != nil {
		return abort(store.UnavailableMessage(err))
	}
	if !read.OK() {
		return abort("check the task library before editing follow-ups")
	}
	for _, item := range read.Snapshot.Items() {
		if item.ID != id {
			continue
		}
		revision := read.Snapshot.RevisionFor(item)
		if action == "show" {
			if !flags["--json"] {
				return s.show([]string{id, "--include-done"})
			}
			w := jsonout.New()
			w.BeginObject()
			w.KeyStr("id", id)
			w.KeyStr("revision", revision)
			writeFollowups(w, item)
			w.EndObject()
			out(w.String())
			return 0
		}
		var graph []byte
		if hasFile {
			input := os.Stdin
			if path != "-" {
				input, err = os.Open(path)
				if err != nil {
					return abort(err.Error())
				}
				defer input.Close()
			}
			graph, err = io.ReadAll(io.LimitReader(input, 65537))
			if err != nil {
				return abort(err.Error())
			}
			if len(graph) > 65536 {
				return abort("the template exceeds 64 KiB")
			}
		}
		if pinned {
			revision = pin
		}
		app, _, status := s.projectApplication()
		if status != 0 {
			return status
		}
		result := app.ChangeFollowups(id, revision, action, graph).MutationResult
		if !result.OK() {
			return mutationResultFailed(result, args, "flow "+action, defaultText(result.FirstError(), "the task changed. Reload before editing follow-ups."))
		}
		return s.reportTouched(result, []string{id}, flags["--json"])
	}
	return abort("no live task with that id")
}

func writeFollowups(w *jsonout.Writer, item store.Item) {
	if len(item.Flow) > 0 {
		w.Key("flow")
		w.Raw(item.Flow)
	}
	if len(item.FlowOrigin) > 0 {
		w.Key("flow_origin")
		w.Raw(item.FlowOrigin)
	}
	if len(item.WeatherHold) > 0 {
		w.Key("weather_hold")
		w.Raw(item.WeatherHold)
	}
}

func describeFollowups(item store.Item) {
	if len(item.Flow) > 0 {
		if graph, err := record.ParseFlow(item.Flow); err == nil {
			titles := make(map[string]string)
			for _, step := range graph.Steps {
				titles[step.ID] = step.Title
			}
			for _, step := range graph.Steps {
				if step.ID != graph.CurrentID {
					continue
				}
				for _, edge := range step.Next {
					line := "  then:      " + titles[edge.ID] + " " + chainWait(edge.DelayDays)
					if edge.Weather != nil {
						line += " when " + edge.Weather.Condition + " in city " + edge.Weather.City
					}
					out(line)
				}
			}
		}
	}
	if len(item.WeatherHold) > 0 {
		out("  weather:   " + string(item.WeatherHold))
	}
}
