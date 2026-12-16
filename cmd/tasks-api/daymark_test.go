//go:build (ios || daymark_embed) && cgo

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

// Exercise the same per-request path as the C export in a host-side test.
// Neither ambient task settings nor a file override inside the root may
// redirect app writes to a different library.
func TestDaymarkPrivateLibrary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Test Library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(root, os.DirFS("../../testdata/fixtures/valid/small-gtd/store")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	wrong := filepath.Join(outside, "wrong.jsonl")
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "TASKS_DIR"} {
		t.Setenv(key, outside)
	}
	for _, key := range []string{"TASKS_FILE", "TASKS_ARCHIVE"} {
		t.Setenv(key, wrong)
	}
	conf := filepath.Join(root, ".config", "tasks")
	if err := os.MkdirAll(conf, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "config"), []byte("file = "+wrong+"\narchive = "+wrong+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Status int
		ETag   string
		Body   struct {
			Data struct {
				ID, Title, Timezone string
				MetaTag             string `json:"meta_etag"`
				History             struct {
					Undo     string
					Revision string `json:"store_revision"`
				}
				Capabilities map[string]bool
			}
			Meta struct {
				Revision string `json:"store_revision"`
			}
		}
	}
	call := func(zone, frame string, status int) response {
		t.Helper()
		raw := daymarkJSON(root, zone, frame)
		var r response
		if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Status != status {
			t.Fatalf("expected %d, got %s (%v)", status, raw, err)
		}
		return r
	}
	const snap = `{"method":"GET","path":"/api/v1/snapshot"}`
	initial := call("Asia/Tokyo", snap, 200)
	if initial.Body.Data.Timezone != "Asia/Tokyo" {
		t.Fatal("did not use the caller’s time zone")
	}
	call("Asia/Tokyo", fmt.Sprintf(`{"method":"GET","path":"/api/v1/meta","if_none_match":%q}`, initial.Body.Data.MetaTag), 304)
	if changed := call("Europe/Paris", snap, 200); changed.Body.Data.Timezone != "Europe/Paris" || changed.Body.Data.MetaTag == initial.Body.Data.MetaTag {
		t.Fatal("stale time zone after a change")
	}
	created := call("UTC", `{"method":"POST","path":"/api/v1/tasks","body":{"title":"Café 🌱"}}`, 201)
	id := created.Body.Data.ID
	if id == "" || created.Body.Data.Title != "Café 🌱" || created.ETag == "" {
		t.Fatal("missing created task or revision")
	}
	edit := fmt.Sprintf(`{"method":"PATCH","path":"/api/v1/tasks/%s","if_match":%q,"body":{"priority":"A"}}`, id, created.ETag)
	update := call("UTC", edit, 200)
	bundle := call("UTC", `{"method":"GET","path":"/api/v1/snapshot?closed=today&include=history,capabilities"}`, 200)
	if bundle.Body.Data.History.Undo == "" || bundle.Body.Data.History.Revision != update.Body.Meta.Revision || bundle.Body.Meta.Revision != update.Body.Meta.Revision || !bundle.Body.Data.Capabilities["undo"] {
		t.Fatal("inconsistent snapshot after edit")
	}
	call("UTC", `{"method":"GET","path":"/api/v1/snapshot?include=unknown"}`, 422)
	call("UTC", edit, 412)
	call("UTC", fmt.Sprintf(`{"method":"POST","path":"/api/v1/history/undo","body":{"store_revision":%q}}`, update.Body.Meta.Revision), 200)
	if got := call("UTC", snap, 200); got.Body.Meta.Revision != created.Body.Meta.Revision {
		t.Fatal("undo did not restore the previous library")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("wrote outside root: %v, %v", entries, err)
	}
	if local, err := filepath.Glob(filepath.Join(root, ".local", "state", "tasks", "journal", "*", "index.json")); err != nil || len(local) != 1 {
		t.Fatal("expected a journal under the private root")
	}
	if os.Getenv("TASKS_FILE") != wrong {
		t.Fatal("engine changed caller environment")
	}
}

func TestDaymarkRefusalsAreFramed(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		root, zone, frame string
		status            int
	}{
		{"", "UTC", "{}", 400},
		{"relative", "UTC", "{}", 400},
		{filepath.Join(root, "absent"), "UTC", "{}", 503},
		{root, "not-a-zone", "{}", 422},
		{root, "GMT", "bad", 400},
		{root, "GMT", `{"method":"GET","path":"/api/v1/events"}`, 400},
		{root, "GMT", strings.Repeat("x", maxFrame), 413},
	} {
		raw := daymarkJSON(tc.root, tc.zone, tc.frame)
		var response struct {
			Status int
			Body   struct{ Error struct{ Message string } }
		}
		if err := json.Unmarshal([]byte(raw), &response); err != nil || response.Status != tc.status || response.Body.Error.Message == "" || strings.Contains(raw, root) {
			t.Fatalf("unexpected error %s", raw)
		}
	}
}

func TestDaymarkEmbeddedSync(t *testing.T) {
	_, root := transferFixture(t)
	var first transferred
	if err := json.Unmarshal([]byte(daymarkJSON(root, "UTC", `{"sync":"export"}`)), &first); err != nil || first.Status != 200 {
		t.Fatalf("export failed: %d %v", first.Status, err)
	}
	remote := first.Body.Data
	remote.Live = strings.Replace(remote.Live, "Measure the existing slab", "Measure twice", 1)
	remote.Revision = store.StoreRevisionForContents([]byte(remote.Live), nil)
	payload := transferBytes(t, map[string]any{
		"sync": "merge", "if_match": first.Body.Data.Revision,
		"body": map[string]any{"base": first.Body.Data, "remote": remote},
	})
	var merged transferred
	if err := json.Unmarshal([]byte(daymarkJSON(root, "UTC", string(payload))), &merged); err != nil || merged.Status != 200 || !merged.Body.Meta.Changed || merged.Body.Data.Revision != remote.Revision {
		t.Fatalf("embedded sync failed: %d %v", merged.Status, err)
	}
}
