package api

import (
	"testing"
)

func TestRestoreAPIPreviewGuardAndKeepClosed(t *testing.T) {
	h := newHarness(t)
	preview := h.get("/api/v1/archive-preview")
	fingerprint := preview.dig("data", "fingerprint").(string)
	assertStatus(t, h.json("POST", "/api/v1/archive-sweeps", `{"fingerprint":`+jsonString(fingerprint)+`}`, nil), 200)
	path := "/api/v1/archive/" + fixOld + "/restore"
	plan := h.get(path)
	assertStatus(t, plan, 200)
	if plan.dig("data", "original_parent_id") != fixWork || plan.dig("data", "destination_id") != fixWork || plan.dig("data", "state") != "TODO" || plan.dig("data", "restored") != false {
		t.Fatalf("preview: %s", plan.Body)
	}
	assertError(t, h.json("POST", path, "", nil), 428, "missing_precondition")
	assertError(t, h.json("POST", path, "{}", h.withIfMatch(plan.etag())), 400, "malformed_request")
	h.patchPriority(fixEval, "C")
	before, archive := string(h.storeBytes()), h.archiveBytes()
	assertError(t, h.json("POST", path, "", h.withIfMatch(plan.etag())), 412, "stale_revision")
	if before != string(h.storeBytes()) || archive != h.archiveBytes() {
		t.Fatal("stale restore wrote")
	}
	path += "?keep_closed=true"
	plan = h.get(path)
	restored := h.json("POST", path, "", h.withIfMatch(plan.etag()))
	assertStatus(t, restored, 200)
	if restored.dig("data", "state") != "DONE" || restored.dig("data", "restored") != true || restored.dig("meta", "store_revision") != h.storeRevision() {
		t.Fatalf("apply: %s", restored.Body)
	}
	if task := h.get("/api/v1/tasks/" + fixOld); task.dig("data", "closed") != "2026-06-20" || task.dig("data", "archived") != false {
		t.Fatal(task.Body)
	}
	assertError(t, h.get(path), 404, "not_found")
}

func TestRestoreArchivedSectionAndEmptyProject(t *testing.T) {
	h := newProjectHarness(t)
	assertStatus(t, h.postProject("/api/v1/projects/"+pfxSite+"/archive?force=true"), 200)
	assertStatus(t, h.postProject("/api/v1/projects/"+pfxEmpty+"/archive"), 200)
	sections := h.get("/api/v1/archive/sections")
	assertStatus(t, sections, 200)
	assertStrings(t, sections.ids(), []string{pfxSite, pfxSiteSub, pfxEmpty}, "archived sections")
	rows := sections.Decoded["data"].([]any)
	if rows[0].(map[string]any)["task_count"] != float64(4) || rows[1].(map[string]any)["archived_on"] != "2026-07-15" || rows[2].(map[string]any)["task_count"] != float64(0) {
		t.Fatal(sections.Body)
	}
	for _, id := range []string{pfxEmpty, pfxSite} {
		path := "/api/v1/archive/" + id + "/restore"
		plan := h.get(path)
		if plan.dig("data", "destination_id") != pfxProjects || plan.dig("data", "kind") != "section" || plan.dig("data", "fallback") != false {
			t.Fatal(plan.Body)
		}
		assertStatus(t, h.json("POST", path, "", h.withIfMatch(plan.etag())), 200)
		assertStatus(t, h.get("/api/v1/projects/"+id), 200)
	}
	if got := h.get("/api/v1/archive/sections"); len(got.ids()) != 0 {
		t.Fatal(got.Body)
	}
}

func TestRestoreLegacyFallbackAndDuplicateIDRefusal(t *testing.T) {
	h := newHarness(t)
	assertError(t, h.get("/api/v1/archive/"+fixPR+"/restore"), 409, "conflict")
	legacy := h.get("/api/v1/archive/dddd0001/restore")
	if legacy.dig("data", "fallback") != true || legacy.dig("data", "destination_id") != fixInbox || legacy.dig("data", "state") != "INBOX" {
		t.Fatal(legacy.Body)
	}
}
