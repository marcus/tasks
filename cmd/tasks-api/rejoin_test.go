package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

// rejoinRemote is the fixture library with one task renamed and one added, as
// a disconnected peer would have it.
func rejoinRemote(t *testing.T, live string) store.SyncPair {
	t.Helper()
	text := strings.Replace(live, `"title":"Measure the existing slab"`, `"title":"Measure the slab twice"`, 1)
	text += `{"type":"section","id":"1a2b3cff","title":"Added in the library"}` + "\n"
	return store.SyncPair{Live: text, Revision: store.StoreRevisionForContents([]byte(text), nil)}
}

func rejoinCall(t *testing.T, host *engine, frame map[string]any, status int) map[string]any {
	t.Helper()
	raw := transferBytes(t, dispatchFrame(transferBytes(t, frame), "127.0.0.1:4747", host))
	var out struct {
		Status int            `json:"status"`
		Body   map[string]any `json:"body"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Status != status {
		t.Fatalf("wanted %d, got %s (%v)", status, raw, err)
	}
	return out.Body
}

func errorCode(body map[string]any) string {
	return body["error"].(map[string]any)["code"].(string)
}

func TestRejoinFrames(t *testing.T) {
	host, root := transferFixture(t)
	original, _ := os.ReadFile(filepath.Join(root, "tasks.jsonl"))
	local := string(original)
	revision := store.StoreRevisionForContents(original, nil)
	remote := rejoinRemote(t, local)

	// The old first-link merge is unchanged: a differing shared id refuses.
	merged := rejoinCall(t, host, map[string]any{"sync": "merge", "if_match": revision, "body": map[string]any{"base": nil, "remote": remote}}, 409)
	if errorCode(merged) != "sync_conflict" {
		t.Fatal(merged)
	}

	if got := rejoinCall(t, host, map[string]any{"sync": "recovery"}, 200); got["data"] != nil {
		t.Fatal("a fresh library has no recovery record")
	}
	reviewed := rejoinCall(t, host, map[string]any{"sync": "review", "body": map[string]any{"remote": remote, "detail": []string{"1a2b3c09"}}}, 200)["data"].(map[string]any)
	differs := reviewed["differs"].([]any)
	row := differs[0].(map[string]any)
	counts := reviewed["counts"].(map[string]any)
	if len(differs) != 1 || row["id"] != "1a2b3c09" || row["suggested"] != "library" || counts["library_only"] != 1.0 ||
		reviewed["plan"].(map[string]any)["ok"] != true || reviewed["token"] == "" {
		t.Fatalf("review %v", reviewed)
	}
	if detail := reviewed["detail"].(map[string]any)["1a2b3c09"].(map[string]any)["title"].(map[string]any); detail["device"] != "Measure the existing slab" {
		t.Fatalf("detail %v", detail)
	}
	for _, refusal := range []struct {
		frame  map[string]any
		status int
		code   string
	}{
		{map[string]any{"sync": "review", "if_match": revision, "body": map[string]any{"remote": remote}}, 400, "malformed_request"},
		{map[string]any{"sync": "review", "body": map[string]any{}}, 422, "validation_failed"},
		{map[string]any{"sync": "review", "body": map[string]any{"remote": remote, "choices": map[string]string{"1a2b3c02": "device"}}}, 422, "validation_failed"},
		{map[string]any{"sync": "review", "body": map[string]any{"remote": remote, "path": "/tmp"}}, 422, "validation_failed"},
		{map[string]any{"sync": "join", "body": map[string]any{"remote": remote, "token": reviewed["token"]}}, 428, "missing_precondition"},
		{map[string]any{"sync": "join", "if_match": revision, "body": map[string]any{"remote": remote}}, 422, "validation_failed"},
		{map[string]any{"sync": "join", "if_match": revision, "body": map[string]any{"remote": remote, "token": reviewed["token"]}}, 409, "sync_conflict"},
		{map[string]any{"sync": "join", "if_match": revision, "body": map[string]any{"remote": remote, "prefer": "device", "token": reviewed["token"]}}, 409, "review_stale"},
		{map[string]any{"sync": "join", "if_match": "stale", "body": map[string]any{"remote": remote, "prefer": "library", "token": reviewed["token"]}}, 412, "stale_revision"},
		{map[string]any{"sync": "restore", "if_match": revision, "body": map[string]any{"rejoin": "0000000000000000"}}, 404, "rejoin_missing"},
	} {
		if got := rejoinCall(t, host, refusal.frame, refusal.status); errorCode(got) != refusal.code {
			t.Fatalf("%v: %v", refusal.frame, got)
		}
	}
	conflict := rejoinCall(t, host, map[string]any{"sync": "join", "if_match": revision, "body": map[string]any{"remote": remote, "token": reviewed["token"]}}, 409)
	if details := conflict["error"].(map[string]any)["details"].(map[string]any); len(details["differs"].([]any)) != 1 {
		t.Fatalf("conflict lists the differing tasks: %v", details)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "tasks.jsonl")); string(after) != local {
		t.Fatal("a refusal changed the library")
	}

	joined := rejoinCall(t, host, map[string]any{"sync": "join", "if_match": revision, "body": map[string]any{"remote": remote, "choices": map[string]string{"1a2b3c09": "library"}, "token": reviewed["token"]}}, 200)
	meta := joined["meta"].(map[string]any)
	data := joined["data"].(map[string]any)
	if meta["changed"] != true || meta["rejoin"] == "" || data["revision"] != remote.Revision || meta["store_revision"] != reviewed["plan"].(map[string]any)["target_revision"] {
		t.Fatalf("join %v", joined)
	}
	recovery := rejoinCall(t, host, map[string]any{"sync": "recovery"}, 200)["data"].(map[string]any)
	if recovery["id"] != meta["rejoin"] || recovery["undo_available"] != true || recovery["library_chosen"] != 1.0 {
		t.Fatalf("recovery %v", recovery)
	}
	rejoinCall(t, host, map[string]any{"sync": "restore", "if_match": revision, "body": map[string]any{"rejoin": meta["rejoin"]}}, 412)
	restored := rejoinCall(t, host, map[string]any{"sync": "restore", "if_match": data["revision"], "body": map[string]any{"rejoin": meta["rejoin"]}}, 200)
	if restored["data"].(map[string]any)["revision"] != revision || restored["meta"].(map[string]any)["changed"] != true {
		t.Fatalf("restore %v", restored)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "tasks.jsonl")); string(after) != local {
		t.Fatal("undo did not restore this device")
	}
	if recovery := rejoinCall(t, host, map[string]any{"sync": "recovery"}, 200)["data"].(map[string]any); recovery["undo_available"] != false || recovery["restored"] == "" {
		t.Fatalf("recovery after undo %v", recovery)
	}
}
