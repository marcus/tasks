package store

import (
	"encoding/json"
	"fmt"
	"github.com/marcus/tasks/internal/checklist"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

const (
	FieldFlow         PatchField = "flow"
	FieldWeatherReady PatchField = "weather_ready"
)

func patchFlow(target *record.Record, value PatchValue, context patchContext) patchOutcome {
	if value.IsNone() {
		target.Delete("flow")
		if origin, ok := target.FlowOrigin(); ok && origin.FlowID == target.String("id") {
			target.Delete("flow_origin")
		}
		return patchOK(*target)
	}
	graph, err := record.ParseFlow([]byte(value.Text()))
	if err != nil {
		return patchInvalid(err.Error())
	}
	// A template saved now keeps within a task checklist's limits (ADR 0018),
	// since every copy it creates gets these entries. Templates saved before
	// the limits stay valid; their copies are clamped (see FromTitles).
	for _, step := range graph.Steps {
		if len(step.Checklist) > checklist.MaxItems {
			return patchInvalid(fmt.Sprintf("a checklist holds at most %d items", checklist.MaxItems))
		}
		for _, line := range step.Checklist {
			if len(line) > checklist.MaxTitleBytes {
				return patchInvalid(fmt.Sprintf("a checklist item is at most %d bytes", checklist.MaxTitleBytes))
			}
		}
	}
	for _, step := range graph.Steps {
		for _, edge := range step.Next {
			if !validChainDelay(context.today, edge.DelayDays) {
				return patchInvalid("follow-up date exceeds the supported calendar")
			}
		}
	}
	origin, found := target.FlowOrigin()
	if found && origin.StepID != graph.CurrentID {
		return patchInvalid("keep the current step id when editing this task")
	}
	if !found {
		origin = record.FlowOrigin{FlowID: target.String("id"), StepID: graph.CurrentID}
		raw, _ := json.Marshal(origin)
		target.Set("flow_origin", raw)
	}
	raw, _ := json.Marshal(graph)
	target.Set("flow", raw)
	return patchOK(*target)
}

func releaseWeather(target *record.Record) patchOutcome {
	if _, ok := target.WeatherHold(); !ok {
		return patchInvalid("this task has no weather hold")
	}
	target.Delete("weather_hold")
	target.SetOptional("tags", record.RawStrings(withoutTag(semanticTags(*target), DeferTag)))
	return patchOK(*target)
}

// finishFlow runs under the same lock, revision check, post-write validation
// and journal entry as the DONE itself. Only the outgoing edges are evaluated.
// Every accepted edge mints its own task, even when branches converge later.
func (s *Store) finishFlow(rows *[]record.Record, index int, context patchContext) patchOutcome {
	records := *rows
	current := &records[index]
	if issue := check.FlowProblem(records); issue != nil {
		return patchInvalid(issue.Message)
	}
	raw, _ := current.Get("flow")
	graph, err := record.ParseFlow(raw)
	if err != nil {
		return patchInvalid(err.Error())
	}
	origin, _ := current.FlowOrigin()
	steps := make(map[string]record.FlowStep)
	for _, step := range graph.Steps {
		steps[step.ID] = step
	}

	current.Delete("flow")
	closed := patchState(records, index, TextValue("DONE"), context)
	if closed.status != MutationOK {
		return closed
	}

	// Count after closing the current task. A self-loop limited to one can
	// replace that task. Siblings created below count immediately as well.
	open := map[string]int{}
	for _, row := range records {
		if !contains(check.OpenStates, row.String("state")) {
			continue
		}
		if ref, ok := row.FlowOrigin(); ok && ref.FlowID == origin.FlowID {
			open[ref.StepID]++
		}
	}
	var archived []string
	if context.capture != nil {
		archived = idsOf(context.capture.archive.records)
	} else {
		archived = s.archivedIDs()
	}
	taken := append(idsOf(records), archived...)
	var spawned []record.Record
	closed.summary.Action = "followups"
	for _, edge := range steps[graph.CurrentID].Next {
		step := steps[edge.ID]
		if step.MaxOpen > 0 && open[step.ID] >= step.MaxOpen {
			closed.summary.SkippedSteps = append(closed.summary.SkippedSteps, step.ID)
			continue
		}
		if !validChainDelay(context.today, edge.DelayDays) {
			return patchInvalid("follow-up date exceeds the supported calendar")
		}
		id := s.genID(taken)
		taken = append(taken, id)
		child := record.Record{}
		child.SetString("type", "task")
		child.SetString("id", id)
		if parent := current.String("parent"); parent != "" {
			child.SetString("parent", parent)
		}
		child.SetString("state", "TODO")
		child.SetString("title", step.Title)
		child.SetString("scheduled", context.today.AddDays(edge.DelayDays).ISO())
		// The template's checklist becomes the new task's own (ADR 0018).
		if raw := checklist.Encode(checklist.FromTitles(step.Checklist)); raw != nil {
			child.Set("checklist", raw)
		}
		child.SetString("body", "Captured ["+context.today.ISO()+"].")
		ref, _ := json.Marshal(record.FlowOrigin{FlowID: origin.FlowID, StepID: step.ID})
		child.Set("flow_origin", ref)
		if len(step.Next) > 0 {
			followup := graph
			followup.CurrentID = step.ID
			raw, _ := json.Marshal(followup)
			child.Set("flow", raw)
		}
		if edge.Weather != nil {
			weather, _ := json.Marshal(edge.Weather)
			child.Set("weather_hold", weather)
			child.Set("tags", record.RawStrings([]string{DeferTag}))
		}
		open[step.ID]++
		spawned = append(spawned, child)
		closed.touchedIDs = append(closed.touchedIDs, id)
	}
	*rows = spliceAt(records, index+1, spawned)
	return closed
}
