package main

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/store"
)

// Only the private frame entry points receive the engine. The HTTP listener
// receives Server alone and has no route to export or replace the library.
type engine struct {
	*api.Server
	app *application.Application
}

const maxSyncFrame = 32 << 20

func strictObject(raw []byte, out any) bool {
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.DisallowUnknownFields()
	return reader.Decode(out) == nil && reader.Decode(new(any)) == io.EOF
}

// Require archive explicitly, including null for an absent archive.
// A dropped member must never masquerade as a deletion.
func decodePair(raw []byte) (store.SyncPair, bool) {
	var input struct {
		Live     string          `json:"live"`
		Archive  json.RawMessage `json:"archive"`
		Revision string          `json:"revision"`
	}
	if !strictObject(raw, &input) || input.Live == "" || input.Revision == "" || input.Archive == nil {
		return store.SyncPair{}, false
	}
	pair := store.SyncPair{Live: input.Live, Revision: input.Revision}
	if err := json.Unmarshal(input.Archive, &pair.Archive); err != nil {
		return store.SyncPair{}, false
	}
	return pair, true
}

func (e *engine) syncFrame(frame stdioRequest) stdioResponse {
	if frame.Method != "" || frame.Path != "" || frame.IfNoneMatch != "" {
		return frameError(400, "malformed_request", "Sync cannot be combined with an HTTP request.")
	}
	var request *store.SyncMerge
	switch frame.Sync {
	case "export":
		if frame.IfMatch != nil {
			return frameError(400, "malformed_request", "Export takes no precondition.")
		}
		if frame.Body != nil {
			var body struct {
				Base json.RawMessage `json:"base"`
			}
			if !strictObject(frame.Body, &body) || body.Base == nil {
				return frameError(422, "validation_failed", "Supply the last shared library as base.")
			}
			if string(body.Base) != "null" {
				base, ok := decodePair(body.Base)
				if !ok {
					return frameError(422, "validation_failed", "The base pair is incomplete.")
				}
				request = &store.SyncMerge{Base: &base, ExportOnly: true}
			}
		}
	case "review", "join", "restore", "recovery":
		return e.rejoinFrame(frame)
	case "merge":
		request = &store.SyncMerge{}
		if json.Unmarshal(frame.IfMatch, &request.ExpectedRevision) != nil || request.ExpectedRevision == "" {
			return frameError(428, "missing_precondition", "Supply the local revision in if_match.")
		}
		var body struct {
			Base   json.RawMessage `json:"base"`
			Remote json.RawMessage `json:"remote"`
		}
		if !strictObject(frame.Body, &body) || body.Base == nil || body.Remote == nil {
			return frameError(422, "validation_failed", "Supply base and remote. Use an explicit null base on first link.")
		}
		var ok bool
		request.Remote, ok = decodePair(body.Remote)
		if !ok {
			return frameError(422, "validation_failed", "The remote pair is incomplete.")
		}
		if string(body.Base) != "null" {
			base, ok := decodePair(body.Base)
			if !ok {
				return frameError(422, "validation_failed", "The base pair is incomplete.")
			}
			request.Base = &base
		}
	default:
		return frameError(400, "malformed_request", "Unknown sync operation.")
	}
	result := e.app.SyncLibrary(request)
	switch result.Status {
	case store.MutationOK, store.MutationNoChange:
		return stdioResponse{Status: 200, Body: map[string]any{
			"data": result.Pair,
			"meta": map[string]any{"store_revision": result.Pair.Revision, "changed": result.Status == store.MutationOK},
		}}
	case store.MutationStale:
		return frameError(412, "stale_revision", "The local library changed. Read it again.")
	case store.MutationInvalid:
		return frameError(422, "validation_failed", "A sync pair failed validation or its revision does not match.")
	case store.SyncArchiveMissing:
		return frameError(409, "archive_missing", "An archive is missing. Recover the missing file before syncing.")
	case store.SyncDetached:
		return frameError(409, "sync_detached", "A previous sync was undone. Restore the synced library before publishing.")
	case store.MutationConflict:
		return frameError(409, "sync_conflict", "The libraries contain conflicting changes. Review both before syncing.")
	case store.MutationStoreInvalid:
		return frameError(503, "store_invalid", "The local library needs repair before syncing.")
	default:
		return frameError(503, "unavailable", "Could not safely access both library files.")
	}
}

func frameErrorDetails(status int, code, message string, details any) stdioResponse {
	response := frameError(status, code, message)
	response.Body.(map[string]any)["error"].(map[string]any)["details"] = details
	return response
}

// rejoinFrame serves the reviewed rejoin after Disconnect (td-3ddaf5):
// review (read-only), join with choices, restore (Undo, this device only)
// and recovery (the latest recovery record).
func (e *engine) rejoinFrame(frame stdioRequest) stdioResponse {
	var body struct {
		Remote  json.RawMessage   `json:"remote"`
		Choices map[string]string `json:"choices"`
		Prefer  string            `json:"prefer"`
		Token   string            `json:"token"`
		Detail  []string          `json:"detail"`
		Rejoin  string            `json:"rejoin"`
	}
	if frame.Body != nil && !strictObject(frame.Body, &body) {
		return frameError(422, "validation_failed", "The request body is malformed.")
	}
	var expected string
	if frame.Sync == "join" || frame.Sync == "restore" {
		if json.Unmarshal(frame.IfMatch, &expected) != nil || expected == "" {
			return frameError(428, "missing_precondition", "Supply the local revision in if_match.")
		}
	} else if frame.IfMatch != nil {
		return frameError(400, "malformed_request", "This operation takes no precondition.")
	}
	switch frame.Sync {
	case "recovery":
		if frame.Body != nil {
			return frameError(422, "validation_failed", "Recovery takes no body.")
		}
		info, status := e.app.RejoinRecord()
		switch status {
		case store.MutationOK:
			return stdioResponse{Status: 200, Body: map[string]any{"data": info}}
		case store.RejoinMissing:
			return stdioResponse{Status: 200, Body: map[string]any{"data": nil}}
		}
		return rejoinError(store.RejoinResult{Status: status})
	case "restore":
		if body.Rejoin == "" || body.Remote != nil || body.Choices != nil || body.Prefer != "" || body.Token != "" || body.Detail != nil {
			return frameError(422, "validation_failed", "Supply only the recovery record id as rejoin.")
		}
		return rejoinPairResponse(e.app.RejoinRestore(body.Rejoin, expected))
	}
	if body.Remote == nil || body.Rejoin != "" {
		return frameError(422, "validation_failed", "Supply the library pair as remote.")
	}
	remote, ok := decodePair(body.Remote)
	if !ok {
		return frameError(422, "validation_failed", "The remote pair is incomplete.")
	}
	request := store.RejoinRequest{ExpectedRevision: expected, Remote: remote, Choices: body.Choices, Prefer: body.Prefer}
	if frame.Sync == "review" {
		if body.Token != "" {
			return frameError(422, "validation_failed", "A review takes no token.")
		}
		request.Detail = body.Detail
		result := e.app.RejoinReview(request)
		if result.Status != store.MutationOK {
			return rejoinError(result)
		}
		return stdioResponse{Status: 200, Body: map[string]any{"data": result.Review}}
	}
	if body.Token == "" || body.Detail != nil {
		return frameError(422, "validation_failed", "Supply the token from the review.")
	}
	request.Token = body.Token
	return rejoinPairResponse(e.app.RejoinJoin(request))
}

func rejoinPairResponse(result store.RejoinResult) stdioResponse {
	if result.Status != store.MutationOK && result.Status != store.MutationNoChange {
		return rejoinError(result)
	}
	return stdioResponse{Status: 200, Body: map[string]any{
		"data": result.Pair,
		"meta": map[string]any{"store_revision": result.Pair.Revision, "changed": result.Status == store.MutationOK, "rejoin": result.Record},
	}}
}

func rejoinError(result store.RejoinResult) stdioResponse {
	switch result.Status {
	case store.RejoinUnsettled:
		return frameErrorDetails(409, "sync_conflict", "Choose a version for every task that differs.", map[string]any{"differs": result.Review.Differs})
	case store.RejoinBlocked:
		return frameErrorDetails(409, "rejoin_blocked", "These choices cannot form a valid library.", map[string]any{"blocked": result.Review.Blocked, "problems": result.Review.Plan.Problems})
	case store.RejoinReviewStale:
		return frameError(409, "review_stale", "The choices or the library changed since the review. Review again.")
	case store.RejoinBadChoice:
		return frameError(422, "validation_failed", "A choice names a task that does not differ, or a side other than library or device.")
	case store.RejoinMissing:
		return frameError(404, "rejoin_missing", "There is no matching reconnect to undo.")
	case store.MutationStale:
		return frameError(412, "stale_revision", "The local library changed. Read it again.")
	case store.MutationInvalid:
		return frameError(422, "validation_failed", "A sync pair failed validation or its revision does not match.")
	case store.SyncDetached:
		return frameError(409, "sync_detached", "A previous sync was undone. Restore the synced library before publishing.")
	case store.MutationStoreInvalid:
		return frameError(503, "store_invalid", "The local library needs repair before syncing.")
	default:
		return frameError(503, "unavailable", "Could not safely access both library files.")
	}
}
