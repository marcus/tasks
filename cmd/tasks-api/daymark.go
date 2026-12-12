//go:build (ios || daymark_embed) && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"os"
	"path/filepath"
	_ "time/tzdata"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/timezones"
)

// DaymarkRequest borrows three NUL-terminated UTF-8 strings for the duration
// of the call. The host copies the JSON result and releases it with free().
//
//export DaymarkRequest
func DaymarkRequest(root, timezone, frame *C.char) *C.char {
	return C.CString(daymarkJSON(C.GoString(root), C.GoString(timezone), C.GoString(frame)))
}

func daymarkJSON(root, timezone, frame string) (result string) {
	// A Go panic must not unwind through a foreign caller or expose paths.
	const failure = `{"status":500,"body":{"error":{"code":"unavailable","message":"The Tasks engine could not finish the request.","details":{},"request_id":"embedded"}}}`
	defer func() {
		if recover() != nil {
			result = failure
		}
	}()
	response := embeddedRequest(root, timezone, frame)
	data, err := json.Marshal(response)
	if err != nil {
		return failure
	}
	return string(data)
}

func embeddedRequest(root, timezone, frame string) stdioResponse {
	if len(frame) > maxSyncFrame {
		return frameError(413, "payload_too_large", "The request exceeds 32 MiB.")
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) == "/" {
		return frameError(400, "malformed_request", "A private library directory is required.")
	}
	root = filepath.Clean(root)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return frameError(503, "unavailable", "The library directory is unavailable.")
	}
	if timezone == "GMT" {
		timezone = "Etc/UTC"
	}
	zone, err := timezones.Get(timezone)
	if err != nil {
		return frameError(422, "validation_failed", "An IANA time zone is required.")
	}

	// No inherited task paths, harness pins or process-wide environment changes.
	// Every request re-resolves the timezone and opens only this app's files.
	env := determinism.Env{
		"HOME": root, "TASKS_DIR": root,
		"TASKS_FILE":      filepath.Join(root, "tasks.jsonl"),
		"TASKS_ARCHIVE":   filepath.Join(root, "archive.jsonl"),
		"XDG_CONFIG_HOME": filepath.Join(root, ".config"),
		"XDG_STATE_HOME":  filepath.Join(root, ".local", "state"),
		"TASKS_TIMEZONE":  zone,
	}
	paths := config.Resolve("", env, nil)
	// A synthetic host is required by the same in-memory handler as --stdio.
	server, err := buildServer(paths, env, 4747, nil)
	if err != nil {
		return frameError(503, "unavailable", "The Tasks engine could not open the library.")
	}
	return dispatchFrame([]byte(frame), "127.0.0.1:4747", server)
}
