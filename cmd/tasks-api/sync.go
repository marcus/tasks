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
