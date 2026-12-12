package check

import "github.com/marcus/tasks/internal/record"

// FlowProblem also runs on the proposed record set. An indirect close must
// never bypass a completion or leave a weather restriction on a closed task.
func FlowProblem(rows []record.Record) *Entry {
	for i, row := range rows {
		flow, held := row.Has("flow"), row.Has("weather_hold")
		if !flow && !held && !row.Has("flow_origin") {
			continue
		}
		origin, ok := row.FlowOrigin()
		if !ok || !idPattern.MatchString(origin.FlowID) || row.String("type") != "task" {
			return &Entry{Line: row.Line, Message: "invalid follow-up origin"}
		}
		if !flow && !held {
			continue
		} // Terminal or historical provenance only.
		if !contains(OpenStates, row.String("state")) || row.Has("closed") || row.Has("archived") || row.Has("rejected") {
			return &Entry{Line: row.Line, Message: "resolve follow-ups or weather holds before closing this task"}
		}
		if row.Has("chain") || row.Has("recur") {
			return &Entry{Line: row.Line, Message: "follow-ups cannot also have a chain or recurrence"}
		}
		if i+1 < len(rows) && rows[i+1].String("parent") == row.String("id") {
			return &Entry{Line: row.Line, Message: "a task with follow-ups or a weather hold cannot have subtasks"}
		}
		if flow {
			raw, _ := row.Get("flow")
			graph, err := record.ParseFlow(raw)
			if err != nil {
				return &Entry{Line: row.Line, Message: err.Error()}
			}
			if graph.CurrentID != origin.StepID {
				return &Entry{Line: row.Line, Message: "the follow-up cursor does not match this task"}
			}
		}
		if held {
			tags, _ := row.Get("tags")
			if _, ok := row.WeatherHold(); !ok || !contains(record.DecodeStrings(tags), "defer") || row.String("scheduled") == "" {
				return &Entry{Line: row.Line, Message: "a weather hold needs a city, condition, scheduled date and hold marker"}
			}
		}
	}
	return nil
}
