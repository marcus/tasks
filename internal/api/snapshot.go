package api

import (
	"encoding/json"
	"net/http"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

// snapshot projects every view from one checked read. A task is serialized
// once within its source. Ordered ID arrays preserve the separate view and
// group order, including an item in several Next contexts.
//
// closed=none leaves out the closed work an everyday refresh never draws
// (daymark GH #12): a large library is mostly finished tasks, and decoding
// them on every refresh is what made phones slow. closed=today also keeps
// what was closed today, so a task just completed stays on screen as done.
// closed_counts still lets a client draw project progress without them.
func (s *Server) snapshot(request *http.Request) (response, error) {
	params, err := queryParams(request, "archive", "closed", "include")
	if err != nil {
		return response{}, err
	}
	no := false
	archive, err := booleanQuery(params, "archive", &no)
	if err != nil {
		return response{}, err
	}
	closed := "all"
	if params.Has("closed") {
		closed = params.Get("closed")
	}
	include := params.Get("include")
	if params.Has("include") && include == "" {
		return response{}, invalidInclude()
	}
	body, err := s.SnapshotJSON(*archive, closed, include)
	if err != nil {
		return response{}, err
	}
	return response{status: http.StatusOK, body: body}, nil
}

func invalidInclude() error {
	return validationError(reason("include", "must list history, capabilities or both, once each"))
}

// SnapshotJSON is the complete v1 envelope shared by tasks snapshot and
// GET /snapshot. The history plan belongs to the same capture as the views.
func (s *Server) SnapshotJSON(archive bool, closed, include string) ([]byte, error) {
	if closed != "all" && closed != "none" && closed != "today" {
		return nil, validationError(reason("closed", "must be all, none or today"))
	}
	var history, capabilities bool
	switch include {
	case "":
	case "history":
		history = true
	case "capabilities":
		capabilities = true
	case "history,capabilities", "capabilities,history":
		history, capabilities = true, true
	default:
		return nil, invalidInclude()
	}
	var read CheckedRead
	var peek store.HistoryPeek
	var err error
	if history {
		var checked store.CheckedRead
		checked, peek, err = s.options.App.ReadWithHistory()
		read = CheckedRead{Revision: checked.StoreRevision, Status: checked.Status, Errors: checked.Errors}
		if err == nil && checked.OK() {
			read.Queries = taskquery.New(checked.Snapshot, s.options.TemporalContext(), s.options.QueryOptions...)
		}
	} else {
		read, err = s.options.Read()
	}
	if err != nil || !read.OK() {
		return nil, readFailure(read, err)
	}
	q := read.Queries
	resources := newResourceContext(q)
	views := make([]taskquery.NamedViewResult, len(taskquery.NamedViews))
	for index, name := range taskquery.NamedViews {
		views[index], _ = q.NamedView(name, taskquery.NamedViewOptions{})
	}
	live := q.LiveItems()
	tasks := live
	if closed != "all" {
		since := ""
		if closed == "today" {
			since = q.Today().ISO()
		}
		tasks = withoutClosed(live, views, since)
	}
	modes := s.options.App.DelegationModes().Modes()
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.KeyStr("today", q.Today().ISO())
		w.KeyStr("timezone", q.Context().TimezoneID)
		w.KeyInt("time_format", q.Context().TimeFormat)
		w.Key("delegation_modes")
		w.Strings(modes)
		w.Key("delegation_agents")
		w.Strings(s.options.App.DelegationAgents())
		// The recent delegation targets, newest first, read from the task data
		// (live and archived markers) so they sync where config does not.
		w.Key("delegation_targets")
		writeDelegationTargets(w, application.DelegationTargetsFrom(live, q.Snapshot().ArchiveDelegationItems()))
		// This is the validator for conditional /meta polls. It does not
		// describe time-dependent view membership or the archive option.
		w.KeyStr("meta_etag", metaETagValue(read.Revision, metaDigest(s.metaDocument(modes))))
		w.Key("tasks")
		resources.writeTasks(w, tasks)
		w.Key("closed_counts")
		resources.writeClosedCounts(w, live)
		w.Key("sections")
		w.BeginArray()
		for _, section := range q.Sections() {
			writeSection(w, section)
		}
		w.EndArray()
		w.Key("projects")
		w.BeginArray()
		// The person's own order, empty areas included (daymark GH #4).
		for _, project := range q.ProjectsInFileOrder() {
			writeProject(w, project)
		}
		w.EndArray()
		w.Key("views")
		w.BeginObject()
		for index, name := range taskquery.NamedViews {
			view := views[index]
			w.Key(name)
			w.BeginObject()
			w.Key("task_ids")
			w.Strings(itemIDs(view.Items))
			w.Key("groups")
			writeViewGroups(w, view.Groups)
			w.EndObject()
		}
		w.EndObject()
		if history {
			w.Key("history")
			writeHistoryPeek(w, peek)
		}
		if capabilities {
			w.Key("capabilities")
			writeCapabilities(w)
		}
		if archive {
			w.Key("archive")
			resources.writeTasks(w, q.ArchiveItems())
			w.Key("archive_sections")
			raw, _ := json.Marshal(q.Snapshot().ArchiveSections())
			w.Raw(raw)
		}
		w.EndObject()
	}, read.Revision)
	if err := w.Err(); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// writeDelegationTargets renders the recent targets: kind, agent (null for
// the pool and for a person), assignee (a person's address, else null), the
// mode last used (null when a person was given none), and when.
func writeDelegationTargets(w *jsonout.Writer, targets []application.DelegationTarget) {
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
}

func (c *resourceContext) writeTasks(w *jsonout.Writer, items []store.Item) {
	w.BeginArray()
	for _, item := range items {
		c.writeTask(w, item)
	}
	w.EndArray()
}

func isClosedState(state string) bool {
	for _, closed := range check.ClosedStates {
		if state == closed {
			return true
		}
	}
	return false
}

// withoutClosed keeps open work and proposals in file order, plus the closed
// tasks a client needs to draw them: every task a view names, a closed
// ancestor of a kept task (so each parent_id resolves), and a closed child
// of a kept open task (so a parent's subtask list stays whole). With since
// set, a task closed on or after that ISO day is kept too.
func withoutClosed(items []store.Item, views []taskquery.NamedViewResult, since string) []store.Item {
	byID := make(map[string]store.Item, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	keep := map[string]bool{}
	var hold func(id string)
	hold = func(id string) {
		for !keep[id] {
			item, found := byID[id]
			if !found {
				return
			}
			keep[id] = true
			if !item.HasParent {
				return
			}
			id = item.Parent
		}
	}
	for _, item := range items {
		if !isClosedState(item.State) || (since != "" && item.Closed >= since) {
			hold(item.ID)
		}
	}
	for _, view := range views {
		for _, item := range view.Items {
			hold(item.ID)
		}
	}
	for _, item := range items {
		if !item.HasParent || keep[item.ID] {
			continue
		}
		if parent, found := byID[item.Parent]; found && !isClosedState(parent.State) {
			keep[item.ID] = true
		}
	}
	kept := make([]store.Item, 0, len(keep))
	for _, item := range items {
		if keep[item.ID] {
			kept = append(kept, item)
		}
	}
	return kept
}

// writeClosedCounts is the number of closed live tasks in each section, by
// the same nearest section a task resource reports as section_id. Sections
// without closed work are absent, and the counts never depend on closed=.
func (c *resourceContext) writeClosedCounts(w *jsonout.Writer, items []store.Item) {
	counts := map[string]int{}
	order := []string{}
	for _, item := range items {
		if !isClosedState(item.State) {
			continue
		}
		section, found := c.live.section(item.ID)
		if !found {
			continue
		}
		id := section.String("id")
		if counts[id] == 0 {
			order = append(order, id)
		}
		counts[id]++
	}
	w.BeginObject()
	for _, id := range order {
		w.KeyInt(id, counts[id])
	}
	w.EndObject()
}
