package api

import (
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

var chainPath = regexp.MustCompile(`^/api/v1/chains/([^/]+)$`)

// A membership change can affect several tasks anywhere in the live tree.
// If-Match therefore names the snapshot, not one member's revision.
func (s *Server) changeChain(request *http.Request, id string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	revision, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	change := store.ChainChange{ID: id, ExpectedRevision: revision, Dissolve: request.Method == http.MethodDelete}
	if change.Dissolve {
		if err := rejectBody(request, "DELETE requests"); err != nil {
			return response{}, err
		}
	} else {
		body, err := jsonBody(request)
		if err != nil {
			return response{}, err
		}
		if err := rejectUnknownFields(body, []string{"steps", "repeat"}); err != nil {
			return response{}, err
		}
		if body.has("repeat") {
			var repeating bool
			if body.isNull("repeat") || json.Unmarshal(body.raw("repeat"), &repeating) != nil {
				return response{}, validationError(reason("repeat", "must be true or false"))
			}
			change.Once = !repeating
		}
		var steps []json.RawMessage
		if err := json.Unmarshal(body.raw("steps"), &steps); err != nil || steps == nil {
			return response{}, validationError(reason("steps", "must be a list of tasks in order"))
		}
		for _, raw := range steps {
			entry, err := parseJSONObject(raw)
			if err != nil {
				return response{}, validationError(reason("steps", "each step must be a task object"))
			}
			if err := rejectUnknownFields(entry, []string{"id", "delay_days"}); err != nil {
				return response{}, err
			}
			stepID, _ := entry.text("id")
			if !taskIDPattern.MatchString(stepID) {
				return response{}, validationError(reason("steps", "each step needs a stable task id"))
			}
			step := store.ChainStep{ID: stepID}
			if entry.has("delay_days") {
				if entry.isNull("delay_days") || json.Unmarshal(entry.raw("delay_days"), &step.DelayDays) != nil {
					return response{}, validationError(reason("steps", "delay_days must be an integer"))
				}
			}
			change.Steps = append(change.Steps, step)
		}
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	outcome := s.options.App.ChangeChain(change)
	if outcome.Status == store.MutationStale {
		return response{}, errorWith(412, "stale_revision", outcome.FirstError())
	}
	if err := s.mutationFailure(outcome, mutationRefusal{SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	w := jsonout.New()
	writeSuccessWithEffects(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.Key("task_ids")
		w.Strings(outcome.TouchedIDs)
		w.EndObject()
	}, outcome.StoreRevision, outcome.Changed(), application.Effects{})
	return response{status: 200, body: w.Bytes(), headers: map[string]string{"etag": etag(outcome.StoreRevision)}}, nil
}
