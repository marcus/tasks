package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
)

// A frame carries `GET /tasks?project=` (GH #21) to the same handler HTTP
// reaches, so an embedded host asks "what is in this project" in one request
// too. The scopes here do not depend on today's date, because this engine reads
// the real clock.
func TestStdioFramesCarryTheProjectFilter(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/fixtures/valid/project-listing/store")); err != nil {
		t.Fatal(err)
	}
	env := determinism.Env{"HOME": root, "TASKS_DIR": root, "TASKS_TIMEZONE": "UTC", "XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state")}
	host, err := buildServer(config.Resolve("", env, nil), env, 4747, nil)
	if err != nil {
		t.Fatal(err)
	}

	type envelope struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Meta struct {
			Unplaced int `json:"archived_without_origin"`
		} `json:"meta"`
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	frame := func(path string) (int, envelope, string) {
		t.Helper()
		line, err := json.Marshal(map[string]string{"method": "GET", "path": path})
		if err != nil {
			t.Fatal(err)
		}
		// Read the reply the way a host does: as the line the transport writes.
		written, err := json.Marshal(dispatchFrame(line, "127.0.0.1:4747", host))
		if err != nil {
			t.Fatal(err)
		}
		var answered struct {
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
		}
		var decoded envelope
		if err := json.Unmarshal(written, &answered); err != nil {
			t.Fatalf("%s: %v (%s)", path, err, written)
		}
		if err := json.Unmarshal(answered.Body, &decoded); err != nil {
			t.Fatalf("%s: %v (%s)", path, err, answered.Body)
		}
		return answered.Status, decoded, string(answered.Body)
	}
	ids := func(decoded envelope) string {
		listed := []string{}
		for _, row := range decoded.Data {
			listed = append(listed, row.ID)
		}
		return strings.Join(listed, " ")
	}

	for path, want := range map[string]string{
		"/api/v1/tasks?project=e1000020&scope=done":     "e1000026 e1000027 e100002a e1000032",
		"/api/v1/tasks?project=e1000020&scope=proposed": "e1000025",
		"/api/v1/tasks?project=e1000020&scope=archived": "e1000112 e1000101 e1000102 e1000103 e1000104 e1000113 e1000105",
		"/api/v1/tasks?project=e1000060":                "",
		// An area lists the tasks of the project inside it with its own; the
		// project inside the area lists only itself.
		"/api/v1/tasks?project=e1000070&scope=done":     "e1000082 e1000093",
		"/api/v1/tasks?project=e1000070&scope=archived": "e1000107 e1000120 e1000121 e1000131",
		"/api/v1/tasks?project=e1000090&scope=done":     "e1000093",
		"/api/v1/tasks?project=e1000090&scope=archived": "e1000120 e1000121",
	} {
		status, decoded, framed := frame(path)
		if status != 200 || ids(decoded) != want {
			t.Errorf("%s = %d %q, want 200 %q", path, status, ids(decoded), want)
		}
		// The frame's body is the HTTP body.
		recorder := httptest.NewRecorder()
		host.ServeHTTP(recorder, httptest.NewRequest("GET", "http://127.0.0.1:4747"+path, nil))
		if recorder.Code != status || strings.TrimSpace(recorder.Body.String()) != strings.TrimSpace(framed) {
			t.Errorf("%s: the frame and the HTTP request disagree\n frame %s\n http  %s", path, framed, recorder.Body.String())
		}
	}

	// The fixture's archive holds one root that records no origin: the frame
	// carries the count of what the request could not place, as HTTP does.
	if _, decoded, _ := frame("/api/v1/tasks?project=e1000020&scope=archived"); decoded.Meta.Unplaced != 1 {
		t.Errorf("meta.archived_without_origin = %d, want 1", decoded.Meta.Unplaced)
	}
	if _, decoded, _ := frame("/api/v1/tasks?project=e1000020&scope=done"); decoded.Meta.Unplaced != 0 {
		t.Errorf("a scope that does not read the archive reported %d unplaced", decoded.Meta.Unplaced)
	}

	if status, decoded, _ := frame("/api/v1/tasks?project=0badc0de"); status != 404 ||
		decoded.Error.Code != "not_found" || decoded.Error.Details["project"] != "0badc0de" {
		t.Errorf("an unknown project = %d %+v", status, decoded.Error)
	}
	if status, decoded, _ := frame("/api/v1/tasks?project=Website%20relaunch"); status != 422 || decoded.Error.Code != "validation_failed" {
		t.Errorf("a title as project = %d %+v", status, decoded.Error)
	}
}
