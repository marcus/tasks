package api

import (
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

var restorePath = regexp.MustCompile(`^/api/v1/archive/([^/]+)/restore$`)

func (s *Server) archiveSections(request *http.Request) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	read, err := s.options.Read()
	if err != nil || !read.OK() {
		return response{}, readFailure(read, err)
	}
	return archiveResult(read.Queries.Snapshot().ArchiveSections(), read.Revision), nil
}

func (s *Server) restoreArchived(request *http.Request, id string) (response, error) {
	if _, err := validTaskID(id); err != nil {
		return response{}, err
	}
	params, err := queryParams(request, "keep_closed")
	if err != nil {
		return response{}, err
	}
	no := false
	keep, err := booleanQuery(params, "keep_closed", &no)
	if err != nil {
		return response{}, err
	}
	options := store.RestoreRequest{ID: id, KeepClosed: *keep, Preview: request.Method == http.MethodGet}
	if !options.Preview {
		if err := rejectBody(request, "Restore requests"); err != nil {
			return response{}, err
		}
		options.ExpectedRevision, err = ifMatch(request)
		if err != nil {
			return response{}, err
		}
	}
	result := s.options.App.RestoreArchived(options)
	switch result.Status {
	case store.MutationConflict:
		return response{}, errorWith(409, "conflict", result.FirstError())
	case store.MutationStale:
		return response{}, errorWith(412, "stale_revision", "The library changed. Preview the restore again.")
	case store.MutationNotFound:
		return response{}, errorWith(404, "not_found", "No archived task or section with that id.")
	}
	if err := s.mutationFailure(application.Outcome{MutationResult: result.MutationResult}, mutationRefusal{SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	return archiveResult(result.Plan, result.StoreRevision), nil
}

func archiveResult(data any, revision string) response {
	raw, _ := json.Marshal(data)
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) { w.Raw(raw) }, revision)
	return response{status: 200, headers: map[string]string{"etag": etag(revision)}, body: w.Bytes()}
}
