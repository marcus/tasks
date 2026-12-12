package check

import "github.com/marcus/tasks/internal/record"

// ChainProblem validates the whole graph. Exactly one member in each closed
// loop owns the current turn. All other members have the ordinary defer marker
// so every existing query, including older readers, sees them as unavailable.
func ChainProblem(records []record.Record) *Entry {
	links := make(map[string]record.ChainLink)
	for i, row := range records {
		if !row.Has("chain") {
			continue
		}
		id := row.String("id")
		link := row.Chain()
		tags, _ := row.Get("tags")
		switch {
		case !idPattern.MatchString(link.NextID) || link.NextID == id || link.DelayDays < 0 || link.DelayDays > record.MaxChainDays:
			return &Entry{row.Line, "invalid chain link (expected another task id, a nonnegative day count and an active flag)"}
		case row.String("type") != "task" || !contains(OpenStates, row.String("state")) ||
			row.Has("closed") || row.Has("rejected") || row.Has("archived"):
			return &Entry{row.Line, "chain steps must be open tasks. Remove the chain before closing a step."}
		case i+1 < len(records) && records[i+1].String("parent") == id:
			return &Entry{row.Line, "chain steps cannot have subtasks"}
		case row.Has("recur") || row.Has("lead") || row.Has("lead_skip") ||
			row.Has("deadline") || row.Has("deadline_time") || row.Has("delegation"):
			return &Entry{row.Line, "chain steps cannot have a deadline, repeat, lead time or delegation"}
		case !link.Active && (row.Has("scheduled") || row.Has("scheduled_time")):
			return &Entry{row.Line, "only the current step of a chain can be scheduled"}
		case contains(record.DecodeStrings(tags), "defer") == link.Active:
			return &Entry{row.Line, "the chain controls which step is on hold"}
		}
		links[id] = link
	}
	if len(links) == 0 {
		return nil
	}
	visited := make(map[string]bool)
	for _, row := range records {
		if !row.Has("chain") {
			continue
		}
		start := row.String("id")
		if visited[start] {
			continue
		}
		active, id := 0, start
		for !visited[id] {
			link, exists := links[id]
			if !exists {
				return &Entry{row.Line, "chain points to a missing step"}
			}
			if link.Active {
				active++
			}
			visited[id] = true
			id = link.NextID
		}
		if id != start || active != 1 {
			return &Entry{row.Line, "a chain must form a loop with exactly one current step"}
		}
	}
	return nil
}
