package api

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

// viewOrderPath is a view's own task order (ADR 0019). The view is any key a
// client orders by, such as `today` or `smart:<uuid>`, not only the views
// this server computes.
var viewOrderPath = regexp.MustCompile(`^/api/v1/views/([^/]+)/order$`)

// orderView is POST /views/{view}/order: rank the listed tasks in the view
// so that they sort in the listed order.
func (s *Server) orderView(request *http.Request, view, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, []string{"task_ids", "store_revision"}); err != nil {
		return response{}, err
	}
	ids, isList := body.stringList("task_ids")
	if !body.has("task_ids") || !isList {
		return response{}, validationError(reason("task_ids", "must be an array of task ids"))
	}
	pin := ""
	if body.has("store_revision") {
		text, isText := body.text("store_revision")
		if !isText || strings.TrimSpace(text) == "" {
			return response{}, validationError(reason("store_revision", "must be a non-empty revision"))
		}
		pin = text
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	return s.viewOrderResponse(s.options.App.OrderView(view, ids, pin, operation), view, operation)
}

// clearViewOrder is DELETE /views/{view}/order: remove the view's ranks from
// every live task.
func (s *Server) clearViewOrder(request *http.Request, view, requestID string) (response, error) {
	params, err := queryParams(request, "store_revision")
	if err != nil {
		return response{}, err
	}
	pin := params.Get("store_revision")
	if params.Has("store_revision") && strings.TrimSpace(pin) == "" {
		return response{}, validationError(reason("store_revision", "must be a non-empty revision"))
	}
	if err := rejectBody(request, "View order clears"); err != nil {
		return response{}, err
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	return s.viewOrderResponse(s.options.App.ClearViewOrder(view, pin, operation), view, operation)
}

// viewOrderResponse answers both order writes: the tasks whose record changed,
// in file order, and whether anything did. A stale pin is the same 412 a
// pinned placement gets, since both mean the list on screen is out of date.
func (s *Server) viewOrderResponse(outcome application.Outcome, view string,
	operation *application.OperationContext) (response, error) {

	if outcome.Status == store.MutationInvalid && len(outcome.FieldErrors) > 0 {
		return response{}, errorOf(422, "validation_failed").withDetails(fieldDetails(sortedFieldErrors(outcome.FieldErrors)))
	}
	if err := s.mutationFailure(outcome, mutationRefusal{Placement: true}); err != nil {
		return response{}, err
	}
	revision := outcome.StoreRevision
	if revision == "" {
		revision = s.options.App.ReadStatusResult(operation).StoreRevision
	}
	touched := nonNil(outcome.TouchedIDs)
	w := jsonout.New()
	writeSuccessWithEffects(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.KeyStr("view", view)
		w.Key("task_ids")
		w.Strings(touched)
		w.EndObject()
	}, revision, outcome.Status == store.MutationOK, application.Effects{TouchedIDs: outcome.TouchedIDs})
	return response{status: 200, headers: map[string]string{"etag": etag(revision)}, body: w.Bytes()}, nil
}
