package api

import (
	"encoding/json"
	"net/http"

	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

// snapshot projects every view from one checked read. A task is serialized
// once within its source. Ordered ID arrays preserve the separate view and
// group order, including an item in several Next contexts.
func (s *Server) snapshot(request *http.Request) (response, error) {
	params, err := queryParams(request, "archive")
	if err != nil {
		return response{}, err
	}
	no := false
	archive, err := booleanQuery(params, "archive", &no)
	if err != nil {
		return response{}, err
	}
	read, err := s.options.Read()
	if err != nil || !read.OK() {
		return response{}, readFailure(read, err)
	}

	q := read.Queries
	resources := newResourceContext(q)
	modes := s.options.App.DelegationModes().Modes()
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.KeyStr("today", q.Today().ISO())
		w.KeyStr("timezone", q.Context().TimezoneID)
		w.KeyInt("time_format", q.Context().TimeFormat)
		w.Key("delegation_modes")
		w.Strings(modes)
		// This is the validator for conditional /meta polls. It does not
		// describe time-dependent view membership or the archive option.
		w.KeyStr("meta_etag", metaETagValue(read.Revision, metaDigest(s.metaDocument(modes))))
		w.Key("tasks")
		resources.writeTasks(w, q.LiveItems())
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
		for _, name := range taskquery.NamedViews {
			view, _ := q.NamedView(name, taskquery.NamedViewOptions{})
			w.Key(name)
			w.BeginObject()
			w.Key("task_ids")
			w.Strings(itemIDs(view.Items))
			w.Key("groups")
			writeViewGroups(w, view.Groups)
			w.EndObject()
		}
		w.EndObject()
		if *archive {
			w.Key("archive")
			resources.writeTasks(w, q.ArchiveItems())
			w.Key("archive_sections")
			raw, _ := json.Marshal(q.Snapshot().ArchiveSections())
			w.Raw(raw)
		}
		w.EndObject()
	}, read.Revision)
	if err := w.Err(); err != nil {
		return response{}, err
	}
	return response{status: http.StatusOK, body: w.Bytes()}, nil
}

func (c *resourceContext) writeTasks(w *jsonout.Writer, items []store.Item) {
	w.BeginArray()
	for _, item := range items {
		c.writeTask(w, item)
	}
	w.EndArray()
}
