//go:build (ios || daymark_embed) && cgo

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

// The embedded host (Mac and iOS) and the pipe host (CLI and WASI) answer the
// same rejoin frames identically for the same libraries.
func TestRejoinEmbeddedParity(t *testing.T) {
	host, root := transferFixture(t)
	embedded := filepath.Join(t.TempDir(), "Library")
	if err := os.Mkdir(embedded, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(embedded, os.DirFS("../../testdata/fixtures/valid/small-gtd/store")); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(filepath.Join(root, "tasks.jsonl"))
	remote := rejoinRemote(t, string(original))
	both := func(frame map[string]any) (any, any) {
		t.Helper()
		data := transferBytes(t, frame)
		var pipe, app any
		if err := json.Unmarshal(transferBytes(t, dispatchFrame(data, "127.0.0.1:4747", host)), &pipe); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(daymarkJSON(embedded, "UTC", string(data))), &app); err != nil {
			t.Fatal(err)
		}
		return pipe, app
	}
	pipe, app := both(map[string]any{"sync": "review", "body": map[string]any{"remote": remote, "choices": map[string]string{"1a2b3c09": "device"}}})
	if !reflect.DeepEqual(pipe, app) {
		t.Fatalf("review differs:\n%v\n%v", pipe, app)
	}
	token := pipe.(map[string]any)["body"].(map[string]any)["data"].(map[string]any)["token"]
	join := map[string]any{"sync": "join", "if_match": store.StoreRevisionForContents(original, nil),
		"body": map[string]any{"remote": remote, "choices": map[string]string{"1a2b3c09": "device"}, "token": token}}
	pipe, app = both(join)
	data := func(response any) any { return response.(map[string]any)["body"].(map[string]any)["data"] }
	if pipe.(map[string]any)["status"] != 200.0 || !reflect.DeepEqual(data(pipe), data(app)) {
		t.Fatalf("join differs:\n%v\n%v", pipe, app)
	}
	// Both refuse the same repeat with a stale precondition.
	if pipe, app = both(join); !reflect.DeepEqual(pipe, app) || pipe.(map[string]any)["status"] != 412.0 {
		t.Fatalf("stale join differs:\n%v\n%v", pipe, app)
	}
}
