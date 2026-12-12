package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/store"
)

func transferFixture(t *testing.T) (*engine, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/fixtures/valid/small-gtd/store")); err != nil {
		t.Fatal(err)
	}
	env := determinism.Env{"HOME": root, "TASKS_DIR": root, "TASKS_TIMEZONE": "UTC", "XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state")}
	host, err := buildServer(config.Resolve("", env, nil), env, 4747, nil)
	if err != nil {
		t.Fatal(err)
	}
	return host, root
}

type transferred struct {
	Status int `json:"status"`
	Body   struct {
		Data store.SyncPair `json:"data"`
		Meta struct {
			Changed  bool   `json:"changed"`
			Revision string `json:"store_revision"`
		} `json:"meta"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	} `json:"body"`
}

func transferBytes(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func transferCall(t *testing.T, host *engine, input any, status int) transferred {
	t.Helper()
	data := transferBytes(t, input)
	result := dispatchFrame(data, "127.0.0.1:4747", host)
	raw := transferBytes(t, result)
	var typed transferred
	if err := json.Unmarshal(raw, &typed); err != nil || typed.Status != status {
		t.Fatalf("wanted %d, got %s (%v)", status, raw, err)
	}
	return typed
}

func TestSyncFramesArePrivateAndStrict(t *testing.T) {
	host, root := transferFixture(t)
	req := httptest.NewRequest("GET", "/api/v1/sync/export", nil)
	req.Host = "127.0.0.1:4747"
	w := httptest.NewRecorder()
	host.Server.ServeHTTP(w, req)
	if w.Code != 404 || strings.Contains(w.Body.String(), "tasks.jsonl") {
		t.Fatalf("HTTP exposed sync: %s", w.Body.String())
	}
	before, _ := os.ReadFile(filepath.Join(root, "tasks.jsonl"))
	original := transferCall(t, host, map[string]any{"sync": "export"}, 200)
	pair := original.Body.Data
	if pair.Archive != nil || pair.Live != string(before) || pair.Revision == "" || pair.Revision != original.Body.Meta.Revision || original.Body.Meta.Changed {
		t.Fatal("export does not describe the local bytes")
	}
	transferCall(t, host, map[string]any{"sync": "export", "method": "GET", "path": "/api/v1/meta"}, 400)
	transferCall(t, host, map[string]any{"sync": "merge"}, 428)
	merge := map[string]any{"sync": "merge", "if_match": pair.Revision}
	for _, body := range []any{
		map[string]any{"base": nil, "remote": map[string]any{"live": pair.Live, "revision": pair.Revision}},
		map[string]any{"remote": pair},
		map[string]any{"base": nil, "remote": pair, "destination": "/tmp/other"},
		map[string]any{"base": pair, "remote": map[string]any{"live": "bad", "archive": nil, "revision": pair.Revision}},
	} {
		merge["body"] = body
		failed := transferCall(t, host, merge, 422)
		if failed.Body.Error.Code != "validation_failed" {
			t.Fatal(failed.Body.Error.Code)
		}
	}
	archive := "{\"type\":\"meta\",\"version\":2}\n"
	remote := store.SyncPair{Live: pair.Live, Archive: &archive, Revision: store.StoreRevisionForContents(before, []byte(archive))}
	merge["body"] = map[string]any{"base": pair, "remote": remote}
	changed := transferCall(t, host, merge, 200)
	if !changed.Body.Meta.Changed || changed.Body.Data.Archive == nil || *changed.Body.Data.Archive != archive || changed.Body.Data.Revision != remote.Revision {
		t.Fatalf("incorrect archive: %+v", changed)
	}
	transferCall(t, host, merge, 412)
	merge["if_match"] = remote.Revision
	merge["body"] = map[string]any{"base": nil, "remote": remote}
	if noOp := transferCall(t, host, merge, 200); noOp.Body.Meta.Changed {
		t.Fatal("duplicate transfer rewrote the file")
	}
}

func TestSyncFrameLimitKeepsOrdinaryRequestsSmall(t *testing.T) {
	host, _ := transferFixture(t)
	var out bytes.Buffer
	padding := strings.Repeat(" ", maxFrame)
	lines := padding + `{"sync":"export"}` + "\n" + padding + `{"method":"GET","path":"/healthz"}` + "\n" + `{"method":"GET","path":"/healthz"}` + "\n"
	if err := serveStdio(strings.NewReader(lines), &out, "127.0.0.1:4747", host); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(&out)
	for _, want := range []int{200, 413, 200} {
		var got struct{ Status int }
		if err := d.Decode(&got); err != nil || got.Status != want {
			t.Fatalf("wanted %d, got %d %v", want, got.Status, err)
		}
	}
}

func TestSyncExportRequiresPriorArchiveWhenPresent(t *testing.T) {
	host, _ := transferFixture(t)
	pair := transferCall(t, host, map[string]any{"sync": "export"}, 200).Body.Data
	archive := "{\"type\":\"meta\",\"version\":2}\n"
	base := store.SyncPair{Live: pair.Live, Archive: &archive, Revision: store.StoreRevisionForContents([]byte(pair.Live), []byte(archive))}
	checked := func(value any, status int) transferred {
		return transferCall(t, host, map[string]any{"sync": "export", "body": map[string]any{"base": value}}, status)
	}
	checked(nil, 200)
	checked(pair, 200)
	if refused := checked(base, 409); refused.Body.Error.Code != "archive_missing" || refused.Body.Data.Live != "" {
		t.Fatal("lost archive was published")
	}
	base.Revision = "invalid"
	checked(base, 422)
}
