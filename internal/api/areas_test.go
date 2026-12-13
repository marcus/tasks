package api

import (
	"strings"
	"testing"
)

// daymark GH #4: people create, rename, reorder and remove areas, and the
// order they choose is the order a client lists.
func projectOrder(t *testing.T, h *harness) []string {
	t.Helper()
	listed := h.get("/api/v1/projects?order=file")
	assertStatus(t, listed, 200)
	titles := []string{}
	for _, entry := range listed.dig("data").([]any) {
		titles = append(titles, entry.(map[string]any)["title"].(string))
	}
	return titles
}

func TestAreasAreCreatedOrderedRenamedAndRemoved(t *testing.T) {
	h := newProjectHarness(t)
	created := h.json("POST", "/api/v1/projects", `{"title":"Home","kind":"area"}`, nil)
	assertStatus(t, created, 201)
	home, _ := created.data()["id"].(string)
	if created.data()["kind"] != "area" || created.data()["parent_id"] != nil {
		t.Fatalf("created %v", created.data())
	}
	if record := h.recordFor("Home"); record == nil || record["parent"] != nil {
		t.Fatalf("not a top-level section: %v", record)
	}
	// File order, empty areas included: the done-only "Done pile" lists too.
	assertStrings(t, projectOrder(t, h), []string{"Site launch", "Stuck reno", "Empty project", "Tasks", "Done pile", "Home"}, "file order")
	// The default review order is unchanged and still skips empty areas.
	review := h.get("/api/v1/projects")
	for _, entry := range review.dig("data").([]any) {
		if entry.(map[string]any)["title"] == "Home" {
			t.Fatal("the review listing gained an empty area")
		}
	}

	assertStatus(t, h.json("POST", "/api/v1/projects/"+home+"/move", `{"before":"`+pfxTasks+`"}`, nil), 200)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxEmpty+"/move", `{"before":"`+pfxSite+`"}`, nil), 200)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/move", `{"after":"`+pfxReno+`"}`, nil), 200)
	assertStrings(t, projectOrder(t, h), []string{"Empty project", "Stuck reno", "Site launch", "Home", "Tasks", "Done pile"}, "reordered")
	// The moved project kept its whole subtree.
	if h.recordFor("Draft the about page")["parent"] != pfxSiteSub || h.recordFor("Copywriting")["parent"] != pfxSite {
		t.Fatal("a moved project lost its contents")
	}
	// Only siblings: a project can't move among areas, and one of before/after.
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/move", `{"before":"`+pfxTasks+`"}`, nil), 422)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/move", `{"before":"`+pfxReno+`","after":"`+pfxReno+`"}`, nil), 422)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxInbox+"/move", `{"after":"`+pfxTasks+`"}`, nil), 409)

	renamed := h.json("PATCH", "/api/v1/projects/"+home, `{"title":"Household"}`, nil)
	assertStatus(t, renamed, 200)
	if renamed.data()["title"] != "Household" {
		t.Fatalf("renamed %v", renamed.data())
	}

	// Removing: an empty area or project goes; one holding anything stays.
	before := string(h.storeBytes())
	conflict := h.do(request{method: "DELETE", path: "/api/v1/projects/" + pfxDonepile})
	assertStatus(t, conflict, 409)
	if string(h.storeBytes()) != before {
		t.Fatal("a refused removal changed the file")
	}
	assertStatus(t, h.do(request{method: "DELETE", path: "/api/v1/projects/" + pfxProjects}), 409)
	assertStatus(t, h.do(request{method: "DELETE", path: "/api/v1/projects/" + home}), 204)
	assertStatus(t, h.do(request{method: "DELETE", path: "/api/v1/projects/" + pfxEmpty}), 204)
	assertStrings(t, projectOrder(t, h), []string{"Stuck reno", "Site launch", "Tasks", "Done pile"}, "after removal")

	// Undo restores the last removal.
	undo := h.json("POST", "/api/v1/history/undo", `{"store_revision":"`+h.storeRevision()+`"}`, nil)
	assertStatus(t, undo, 200)
	if h.recordFor("Empty project") == nil {
		t.Fatal("undo did not restore the removed project")
	}
}

func TestAreaTitlesFollowTheProjectRules(t *testing.T) {
	h := newProjectHarness(t)
	for _, title := range []string{"Tasks", "site LAUNCH", "Inbox", "Projects", "Someday"} {
		answered := h.json("POST", "/api/v1/projects", `{"title":"`+title+`","kind":"area"}`, nil)
		assertStatus(t, answered, 422)
	}
	assertStatus(t, h.json("POST", "/api/v1/projects", `{"title":"X","kind":"folder"}`, nil), 422)
	assertStatus(t, h.json("PATCH", "/api/v1/projects/"+pfxTasks, `{"title":"Y","kind":"area"}`, nil), 422)
	// A new project can't take an empty area's name either.
	assertStatus(t, h.json("POST", "/api/v1/projects", `{"title":"Garden","kind":"area"}`, nil), 201)
	answered := h.json("POST", "/api/v1/projects", `{"title":"garden"}`, nil)
	assertStatus(t, answered, 422)
	if !strings.Contains(string(h.storeBytes()), `"title":"Garden"`) || strings.Contains(string(h.storeBytes()), `"title":"garden"`) {
		t.Fatal("a duplicate project was written")
	}

}

// Review of GH #4: protections hold under the write lock, a missing anchor is
// named, and a move that changes nothing keeps redo.
func TestAreaWritesRefuseUnsafeOrPointlessChanges(t *testing.T) {
	h := newProjectHarness(t)
	missing := h.json("POST", "/api/v1/projects/"+pfxSite+"/move", `{"after":"ffff0001"}`, nil)
	assertStatus(t, missing, 422)
	if !strings.Contains(missing.Body, "ffff0001") {
		t.Fatalf("missing anchor not named: %s", missing.Body)
	}

	// Make a redo entry, then a move into the place a project already holds.
	assertStatus(t, h.json("PATCH", "/api/v1/projects/"+pfxReno, `{"title":"Kitchen"}`, nil), 200)
	assertStatus(t, h.json("POST", "/api/v1/history/undo", `{"store_revision":"`+h.storeRevision()+`"}`, nil), 200)
	before := string(h.storeBytes())
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/move", `{"before":"`+pfxReno+`"}`, nil), 200)
	if string(h.storeBytes()) != before {
		t.Fatal("an unchanged move rewrote the file")
	}
	redo := h.json("POST", "/api/v1/history/redo", `{"store_revision":"`+h.storeRevision()+`"}`, nil)
	assertStatus(t, redo, 200)
	if h.recordFor("Kitchen") == nil {
		t.Fatal("an unchanged move discarded redo")
	}

	// A file that no longer checks clean is never edited by a move or removal.
	h.writeStore(projectsFixture + "{not json}\n")
	assertStatus(t, h.do(request{method: "DELETE", path: "/api/v1/projects/" + pfxEmpty}), 503)
	if !strings.Contains(string(h.storeBytes()), "{not json}") {
		t.Fatal("a malformed line was dropped")
	}
}
