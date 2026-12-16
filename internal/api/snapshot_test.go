package api

import (
	"os"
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

// closed=none drops finished work a refresh never draws, but keeps what
// holds the tree together and every task a view names (daymark GH #12).
func TestSnapshotWithoutClosedWork(t *testing.T) {
	const (
		doneParent = "cccc1001" // closed, with an open child: kept as an ancestor
		openChild  = "cccc1002"
		doneLeaf   = "cccc1003" // closed child of an open task: kept
		doneTree   = "cccc1004" // closed, closed children only: dropped
		doneTwig   = "cccc1005"
		cancelled  = "cccc1006"
		doneToday  = "cccc1007" // closed on the library's today: kept by closed=today
	)
	live := strings.Replace(fixtureOrg, `{"type":"section","id":"aaaa0009"`, `{"type":"task","id":"cccc1001","parent":"aaaa0003","state":"DONE","title":"Done parent","closed":"2026-07-01"}
{"type":"task","id":"cccc1002","parent":"cccc1001","state":"TODO","title":"Still open"}
{"type":"task","id":"cccc1004","parent":"aaaa0003","state":"DONE","title":"Done tree","closed":"2026-07-11"}
{"type":"task","id":"cccc1005","parent":"cccc1004","state":"DONE","title":"Done twig","closed":"2026-07-11"}
{"type":"section","id":"aaaa0009"`, 1)
	live = strings.Replace(live, `"title":"Grandchild"}`, `"title":"Grandchild"}
{"type":"task","id":"cccc1003","parent":"aaaa0005","state":"DONE","title":"Done subtask","closed":"2026-07-10"}`, 1)
	live = strings.Replace(live, `"title":"Water the plants","tags":["@home","defer"]}`, `"title":"Water the plants","tags":["@home","defer"]}
{"type":"task","id":"cccc1006","parent":"aaaa0009","state":"CANCELLED","title":"Dropped","closed":"2026-07-12"}
{"type":"task","id":"cccc1007","parent":"aaaa0009","state":"DONE","title":"Finished this morning","closed":"2026-07-15"}`, 1)
	h := newHarnessWith(t, live, fixtureArchive, "")
	full := h.get("/api/v1/snapshot")
	assertStatus(t, full, 200)
	if !reflect.DeepEqual(h.get("/api/v1/snapshot?closed=all").dig("data"), full.dig("data")) {
		t.Fatal("closed=all must equal the default")
	}
	open := h.get("/api/v1/snapshot?closed=none")
	assertStatus(t, open, 200)
	assertStrings(t, taskIDsOf(open), []string{fixGarden, fixFlight, fixPR, fixChild, fixGrand, doneLeaf, fixEval, fixTravel, doneParent, openChild, fixPlants}, "open file order")
	resources := map[string]any{}
	for _, entry := range full.dig("data", "tasks").([]any) {
		resources[entry.(map[string]any)["id"].(string)] = entry
	}
	for _, entry := range open.dig("data", "tasks").([]any) {
		if !reflect.DeepEqual(entry, resources[entry.(map[string]any)["id"].(string)]) {
			t.Fatalf("closed=none changed a resource: %v", entry)
		}
	}
	for _, key := range []string{"views", "sections", "projects", "closed_counts", "meta_etag"} {
		if !reflect.DeepEqual(open.dig("data", key), full.dig("data", key)) {
			t.Errorf("closed=none changed %s", key)
		}
	}
	want := map[string]any{fixWork: float64(5), fixHome: float64(2)}
	if counts := open.dig("data", "closed_counts"); !reflect.DeepEqual(counts, want) {
		t.Fatalf("closed_counts = %v, want %v", counts, want)
	}
	today := h.get("/api/v1/snapshot?closed=today")
	assertStatus(t, today, 200)
	assertStrings(t, taskIDsOf(today), []string{fixGarden, fixFlight, fixPR, fixChild, fixGrand, doneLeaf, fixEval, fixTravel, doneParent, openChild, fixPlants, doneToday}, "closed today kept")
	if !reflect.DeepEqual(today.dig("data", "closed_counts"), want) {
		t.Fatal("closed=today changed closed_counts")
	}
	bad := h.get("/api/v1/snapshot?closed=recent")
	assertStatus(t, bad, 422)
}

func TestSnapshotIncludesSameHistoryAndCapabilities(t *testing.T) {
	h := newHarness(t)
	h.patchPriority(fixEval, "C")
	const path = "/api/v1/snapshot?closed=today&archive=true"
	original := h.get(path)
	want := original.data()
	if _, present := want["history"]; present {
		t.Fatal("history must be opt-in")
	}
	if _, present := want["capabilities"]; present {
		t.Fatal("capabilities must be opt-in")
	}
	want["history"] = h.get("/api/v1/history").data()
	want["capabilities"] = h.get("/api/v1/meta").dig("data", "capabilities")
	for _, selection := range []string{"history,capabilities", "capabilities%2Chistory"} {
		got := h.get(path + "&include=" + selection)
		assertStatus(t, got, 200)
		if !reflect.DeepEqual(got.Decoded, original.Decoded) || got.dig("data", "history", "store_revision") != got.dig("meta", "store_revision") {
			t.Fatal("combined snapshot differs from three separate reads")
		}
	}
	for _, selection := range []string{"history", "capabilities"} {
		got := h.get(path + "&include=" + selection)
		assertStatus(t, got, 200)
		if !reflect.DeepEqual(got.data()[selection], want[selection]) || len(got.data()) != len(want)-1 {
			t.Fatal("wrong included fields")
		}
	}
	for _, selection := range []string{"", "history,history", "capabilities,", "future"} {
		assertError(t, h.get(path+"&include="+selection), 422, "validation_failed")
	}
	assertError(t, h.get(path+"&include=history&include=capabilities"), 400, "malformed_request")
}

func TestPatchUsesLockedCaptureForValidationAndResponse(t *testing.T) {
	h := newHarness(t)
	id := fixPR
	tag := h.etagOf(id)
	h.server.options.Read = func() (CheckedRead, error) { t.Fatal("unexpected unlocked read"); return CheckedRead{}, nil }
	h.server.options.Ready = h.server.options.Read
	patch := func() answer {
		return h.json("PATCH", "/api/v1/tasks/"+id, `{"title":"New title"}`, h.withIfMatch(tag))
	}
	got := patch()
	assertStatus(t, got, 200)
	stale := patch()
	assertError(t, stale, 412, "stale_revision")
	if stale.etag() != got.etag() || !reflect.DeepEqual(stale.dig("error", "details", "current"), got.data()) {
		t.Fatal("stale refusal lost the committed resource")
	}
	if err := os.WriteFile(h.archive, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	before := string(h.storeBytes())
	assertError(t, h.json("PATCH", "/api/v1/tasks/"+id, `{"title":""}`, h.withIfMatch(tag)), 503, "store_invalid")
	if string(h.storeBytes()) != before {
		t.Fatal("bad archive allowed a write")
	}
}

// A single-task response uses its ancestor path and subtree, but revisions
// must still include siblings outside that slice. Compare with a full GET.
func TestWriteTaskContextMatchesFullRead(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{fixPR, fixChild, fixGrand} {
		path := "/api/v1/tasks/" + id
		for range 2 {
			got := h.json("PATCH", path, `{"title":"Updated","deferred":true}`, h.withIfMatch(h.etagOf(id)))
			assertStatus(t, got, 200)
			full := h.get(path)
			if got.etag() != full.etag() || got.dig("meta", "store_revision") != full.dig("meta", "store_revision") || !reflect.DeepEqual(got.data(), full.data()) {
				t.Fatalf("%s response differs from full read", id)
			}
		}
	}
}
