package check

import "github.com/marcus/tasks/internal/record"

// ChainProblem validates the whole graph. Exactly one member per
// chain owns the current turn. All other members have the ordinary defer marker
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
		case link == nil || link.DelayDays < 0 || link.DelayDays > record.MaxChainDays:
			return &Entry{row.Line, "invalid chain delay or missing chain fields"}
		case link.NextID == "" && (link.Repeating || link.Active || link.DelayDays != 0):
			return &Entry{row.Line, "only a waiting final step with no delay may omit its successor"}
		case link.NextID != "" && (!idPattern.MatchString(link.NextID) || link.NextID == id):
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
		links[id] = *link
	}
	if len(links) == 0 {
		return nil
	}
	// Walk from each current step. A path must end at a terminal step, or
	// return to its own start when repeating. No member may be shared.
	visited := make(map[string]bool)
	for _, row := range records {
		if !row.Has("chain") {
			continue
		}
		start := row.String("id")
		if !links[start].Active {
			continue
		}
		repeat := links[start].Repeating
		id := start
		for id != "" && !visited[id] {
			link, exists := links[id]
			if !exists {
				return &Entry{row.Line, "chain points to a missing step"}
			}
			if link.Repeating != repeat || (id != start && link.Active) {
				return &Entry{row.Line, "a chain must have one mode and one current step"}
			}
			visited[id] = true
			id = link.NextID
		}
		if (repeat && id != start) || (!repeat && id != "") {
			return &Entry{row.Line, "chain steps cannot overlap or form a partial loop"}
		}
	}
	if len(visited) != len(links) {
		for _, row := range records {
			if row.Has("chain") && !visited[row.String("id")] {
				return &Entry{row.Line, "chain step cannot be reached from a current step"}
			}
		}
	}
	return nil
}
