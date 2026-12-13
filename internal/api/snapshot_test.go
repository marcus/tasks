package api

import (
	"reflect"
	"strings"
	"testing"
)

// Compare actual resources rather than just counts. The same ID in the
// archive must never replace its live counterpart.
func TestSnapshotMatchesCanonicalReads(t *testing.T) {
	const proposal = "abcd1234"
	live := strings.Replace(fixtureOrg, `"tags":["@computer","important"]`, `"tags":["@computer","@home","important"]`, 1)
	live = strings.Replace(live, `{"type":"section","id":"aaaa0003"`, `{"type":"task","id":"abcd1234","parent":"aaaa0001","title":"Review draft","state":"PROPOSED"}
{"type":"section","id":"aaaa0003"`, 1)
	h := newHarnessWith(t, live, fixtureArchive, "")
	bundle := h.get("/api/v1/snapshot?archive=true")
	assertStatus(t, bundle, 200)
	assertStrings(t, taskIDsOf(bundle), []string{fixGarden, proposal, fixFlight, fixPR, fixChild, fixGrand, fixEval, fixTravel, fixOld, fixPlants}, "live file order")
	byID := map[string]any{}
	for _, entry := range bundle.dig("data", "tasks").([]any) {
		id := entry.(map[string]any)["id"].(string)
		byID[id] = entry
		expected := h.get("/api/v1/tasks/" + id)
		if !reflect.DeepEqual(entry, expected.data()) {
			t.Errorf("resource mismatch for %s", id)
		}
	}
	for key, path := range map[string]string{"sections": "/sections", "projects": "/projects?closed=include&order=file", "archive": "/tasks?scope=archived", "archive_sections": "/archive/sections"} {
		want := h.get("/api/v1" + path)
		assertStatus(t, want, 200)
		if !reflect.DeepEqual(bundle.dig("data", key), want.dig("data")) {
			t.Errorf("%s differs from %s", key, path)
		}
	}
	for _, name := range []string{"agenda", "next", "quadrants", "inbox"} {
		want := h.get("/api/v1/views/" + name)
		assertStatus(t, want, 200)
		view := bundle.dig("data", "views", name).(map[string]any)
		assertStrings(t, stringsOf(view["task_ids"]), taskIDsOf(want), name)
		if _, dup := view["tasks"]; dup || !reflect.DeepEqual(view["groups"], want.dig("data", "groups")) {
			t.Fatalf("%s has duplicated resources or different groups: %v", name, view)
		}
		for _, raw := range view["groups"].([]any) {
			for _, id := range stringsOf(raw.(map[string]any)["task_ids"]) {
				if byID[id] == nil {
					t.Fatalf("unknown group member %s", id)
				}
			}
		}
	}
	memberships := 0
	for _, raw := range bundle.dig("data", "views", "next", "groups").([]any) {
		for _, id := range stringsOf(raw.(map[string]any)["task_ids"]) {
			if id == fixPR {
				memberships++
			}
		}
	}
	if memberships != 2 {
		t.Fatalf("lost a context membership, got %d", memberships)
	}
	meta := h.get("/api/v1/meta")
	for _, key := range []string{"timezone", "time_format", "delegation_modes"} {
		if !reflect.DeepEqual(bundle.dig("data", key), meta.dig("data", key)) {
			t.Fatalf("mismatched %s", key)
		}
	}
	if bundle.dig("data", "today") != "2026-07-15" || bundle.dig("meta", "store_revision") != h.storeRevision() || bundle.dig("data", "meta_etag") != strings.Trim(meta.etag(), `"`) {
		t.Fatal("wrong clock or revision")
	}
}

func TestSnapshotSingleReadAndConditionalPoll(t *testing.T) {
	h := newHarness(t)
	other := newHarnessSharing(t, h)
	original := h.get("/api/v1/snapshot")
	token := `"` + original.dig("data", "meta_etag").(string) + `"`
	poll := func() answer {
		return h.do(request{method: "GET", path: "/api/v1/meta", headers: map[string]string{"If-None-Match": token}})
	}
	assertStatus(t, poll(), 304)
	read := h.server.options.Read
	calls := 0
	h.server.options.Read = func() (CheckedRead, error) {
		snapshot, err := read()
		calls++
		if calls == 1 {
			other.patchPriority(fixEval, "C")
		}
		return snapshot, err
	}
	during := h.get("/api/v1/snapshot")
	h.server.options.Read = read
	if calls != 1 || !reflect.DeepEqual(original.Decoded, during.Decoded) {
		t.Fatalf("incoherent snapshot (%d checked reads)", calls)
	}
	assertStatus(t, poll(), 200)
	current := h.get("/api/v1/snapshot")
	if current.dig("data", "meta_etag") == original.dig("data", "meta_etag") || current.dig("meta", "store_revision") != h.storeRevision() {
		t.Fatal("lost external update")
	}
}

func TestSnapshotOptionsAndTime(t *testing.T) {
	h := newProjectHarness(t)
	assertStatus(t, h.postProject("/api/v1/projects/"+pfxSite+"/complete"), 200)
	snap := h.get("/api/v1/snapshot")
	assertStatus(t, snap, 200)
	if !reflect.DeepEqual(snap.dig("data", "projects"), h.get("/api/v1/projects?closed=include&order=file").dig("data")) {
		t.Fatal("closed project missing")
	}
	for _, key := range []string{"archive", "archive_sections"} {
		if _, found := snap.data()[key]; found {
			t.Fatalf("leaked %s into default response", key)
		}
	}
	if !reflect.DeepEqual(snap.Decoded, h.get("/api/v1/snapshot?archive=false").Decoded) {
		t.Fatal("archive defaults to false")
	}
	h.now = h.now.AddDate(0, 0, 1)
	next := h.get("/api/v1/snapshot?archive=true")
	if snap.dig("data", "today") == next.dig("data", "today") || snap.dig("data", "meta_etag") != next.dig("data", "meta_etag") {
		t.Fatal("day change must not require a store change")
	}
	for _, key := range []string{"archive", "archive_sections"} {
		if rows, ok := next.dig("data", key).([]any); !ok || len(rows) != 0 {
			t.Fatalf("%s should be present as an empty array", key)
		}
	}
	assertError(t, h.get("/api/v1/snapshot?archive=1"), 422, "validation_failed")
	assertError(t, h.get("/api/v1/snapshot?archive=true&archive=false"), 400, "malformed_request")
	assertError(t, h.get("/api/v1/snapshot?other=true"), 422, "validation_failed")
	h.writeStore("{broken\n")
	assertError(t, h.get("/api/v1/snapshot"), 503, "store_invalid")
}
