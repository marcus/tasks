package api

import (
	"strings"
	"testing"
)

// Projects inside areas (daymark GH #6): create in an area, place between
// areas and the Projects heading, mark an area's plain lists, and the area
// archive refusal, over HTTP with the CLI's outcomes.
func TestAreaProjectsOverHTTP(t *testing.T) {
	h := newProjectHarness(t)
	if capabilities, _ := h.get("/api/v1/meta").dig("data", "capabilities").(map[string]any); capabilities["area_projects"] != true {
		t.Fatal("area_projects is not advertised")
	}

	created := h.json("POST", "/api/v1/projects", `{"title":"Vendors","area_id":"`+pfxTasks+`"}`, nil)
	assertStatus(t, created, 201)
	vendors, _ := created.data()["id"].(string)
	if created.data()["kind"] != "project" || created.data()["parent_id"] != pfxTasks {
		t.Fatalf("created %v", created.data())
	}
	if record := h.recordFor("Vendors"); record["role"] != "project" {
		t.Fatalf("not marked: %v", record)
	}
	assertStatus(t, h.json("POST", "/api/v1/projects", `{"title":"Other","kind":"area","area_id":"`+pfxTasks+`"}`, nil), 422)
	assertStatus(t, h.json("POST", "/api/v1/projects", `{"title":"Other","area_id":"`+pfxSite+`"}`, nil), 422)
	assertStatus(t, h.json("POST", "/api/v1/projects", `{"title":"vendors","area_id":"`+pfxTasks+`"}`, nil), 422)

	// Place: into an area, back under Projects, and the same place again.
	placed := h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{"area_id":"`+pfxTasks+`"}`, nil)
	assertStatus(t, placed, 200)
	if placed.data()["parent_id"] != pfxTasks || placed.data()["kind"] != "project" {
		t.Fatalf("placed %v", placed.data())
	}
	if h.recordFor("Draft the about page")["parent"] != pfxSiteSub {
		t.Fatal("the placed project lost its contents")
	}
	back := h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{"area_id":null}`, nil)
	assertStatus(t, back, 200)
	if back.data()["parent_id"] != pfxProjects || h.recordFor("Site launch")["role"] != "project" {
		t.Fatalf("back %v", back.data())
	}
	before := string(h.storeBytes())
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{"area_id":null}`, nil), 200)
	if string(h.storeBytes()) != before {
		t.Fatal("the same place wrote")
	}
	assertError(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{}`, nil), 400, "malformed_request")
	assertError(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{"area_id":7}`, nil), 422, "validation_failed")
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxSite+"/place", `{"area_id":"`+pfxDonepile+`","x":1}`, nil), 422)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxTasks+"/place", `{"area_id":"`+pfxDonepile+`"}`, nil), 409)
	assertStatus(t, h.json("POST", "/api/v1/projects/"+pfxInbox+"/place", `{"area_id":"`+pfxDonepile+`"}`, nil), 409)

	// Archiving an area holding a project is refused, with force too.
	before = string(h.storeBytes())
	refused := h.json("POST", "/api/v1/projects/"+pfxTasks+"/archive?force=true", "", nil)
	assertError(t, refused, 409, "conflict")
	if !strings.Contains(refused.Body, "Vendors") || string(h.storeBytes()) != before {
		t.Fatalf("refusal %s", refused.Body)
	}

	// Renaming an area holding projects to a built-in list is refused.
	assertStatus(t, h.json("PATCH", "/api/v1/projects/"+pfxTasks, `{"title":"Waiting For"}`, nil), 409)
	_ = vendors
}

func TestPlaceAllInAreaOverHTTP(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"TODO","title":"Plant bulbs"}
{"type":"section","id":"aaaa0009","parent":"aaaa0005","title":"Garage"}
`
	h := newHarnessWith(t, tree, "", "")
	preview := h.json("POST", "/api/v1/projects/aaaa0005/place_all", `{"dry_run":true}`, nil)
	assertStatus(t, preview, 200)
	if got := preview.data()["placed_ids"]; len(got.([]any)) != 2 || string(h.storeBytes()) != tree {
		t.Fatalf("preview %v", preview.data())
	}
	done := h.json("POST", "/api/v1/projects/aaaa0005/place_all", `{}`, nil)
	assertStatus(t, done, 200)
	if h.recordFor("Garden")["role"] != "project" || h.recordFor("Garage")["role"] != "project" {
		t.Fatal("the lists were not marked")
	}
	listed := h.get("/api/v1/projects?order=file")
	kinds := map[string]any{}
	for _, entry := range listed.dig("data").([]any) {
		row := entry.(map[string]any)
		kinds[row["title"].(string)] = row["kind"]
	}
	if kinds["Garden"] != "project" || kinds["Garage"] != "project" {
		t.Fatalf("listing %v", kinds)
	}
	again := h.json("POST", "/api/v1/projects/aaaa0005/place_all", `{}`, nil)
	assertStatus(t, again, 200)
	if len(again.data()["placed_ids"].([]any)) != 0 {
		t.Fatalf("repeat %v", again.data())
	}
	assertStatus(t, h.json("POST", "/api/v1/projects/aaaa0007/place_all", `{}`, nil), 422)
}

// Review of area-projects, P2: the place_all preview answers with the
// revision of the snapshot it listed, and a pinned request whose revision
// is not that snapshot's is stale, never stamped with a later file.
func TestPlaceAllPreviewCarriesItsOwnRevision(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
`
	h := newHarnessWith(t, tree, "", "")
	revision := h.storeRevision()
	preview := h.json("POST", "/api/v1/projects/aaaa0005/place_all", `{"dry_run":true}`, h.withIfMatch(etag(revision)))
	assertStatus(t, preview, 200)
	if got := preview.dig("meta", "store_revision"); got != revision || preview.Header.Get("ETag") != etag(revision) {
		t.Fatalf("preview revision %v, etag %q, want %q", got, preview.Header.Get("ETag"), revision)
	}
	// Another list appears; applying with the preview's revision is stale.
	other := h.json("POST", "/api/v1/projects", `{"title":"Office","kind":"area"}`, nil)
	assertStatus(t, other, 201)
	assertError(t, h.json("POST", "/api/v1/projects/aaaa0005/place_all", `{}`, h.withIfMatch(etag(revision))), 412, "stale_revision")
	if h.recordFor("Garden")["role"] != nil {
		t.Fatal("a stale apply wrote")
	}
}
