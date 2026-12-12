package api

import (
	"net/http"
	"regexp"
)

var (
	flowPath         = regexp.MustCompile(`^/api/v1/flows/([^/]+)$`)
	weatherReadyPath = regexp.MustCompile(`^/api/v1/tasks/([^/]+)/weather_ready$`)
)

func (s *Server) changeFollowups(request *http.Request, id string) (response, error) {
	if _, err := validTaskID(id); err != nil {
		return response{}, err
	}
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	var payload []byte
	action := "clear"
	if request.Method == http.MethodPut {
		action = "set"
		if mediaType(request) != "application/json" {
			return response{}, errorOf(415, "unsupported_media_type")
		}
		payload, err = readLimitedBody(request)
		if err != nil {
			return response{}, err
		}
		if _, err := parseJSONObject(payload); err != nil {
			return response{}, err
		}
	} else {
		if request.Method == http.MethodPost {
			action = "weather-ready"
		}
		if err := rejectBody(request, "This action's requests"); err != nil {
			return response{}, err
		}
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	outcome := s.options.App.ChangeFollowups(id, expected, action, payload)
	if err := s.mutationFailure(outcome, mutationRefusal{ID: id, SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	return s.taskWriteResponse(outcome, id)
}
