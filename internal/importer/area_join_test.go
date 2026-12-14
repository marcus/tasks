package importer

import (
	"strings"
	"testing"
)

func TestInterchangeAreaJoinsAnExistingOne(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home","children":[{"title":"Fix the gate"}]}]}`)
	plan := mustPreview(t, source, Options{}, lib)
	_, written := built(t, plan, lib, Selection{})
	if strings.Count(written, `"title":"Home"`) != 1 || titled(t, written, "Fix the gate").String("parent") != "aaaa0002" {
		t.Fatalf("did not join: %s", written)
	}
}

// daymark GH #6: a project inside an area in tasks-import/1 is a marked
// project there; a project under Projects is marked too, and a task with
// children (no kind) stays a task.
func TestInterchangeProjectsInsideAnAreaAreMarked(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[
{"kind":"area","title":"Home","children":[{"kind":"project","title":"Garden","children":[{"title":"Plant bulbs"}]}]},
{"kind":"area","title":"Work","children":[{"kind":"project","title":"Hiring"}]},
{"kind":"project","title":"Launch"},
{"title":"Parent task","children":[{"title":"Child task"}]}]}`)
	plan := mustPreview(t, source, Options{}, lib)
	_, written := built(t, plan, lib, Selection{})
	garden := titled(t, written, "Garden")
	if garden.String("parent") != "aaaa0002" || garden.String("role") != "project" {
		t.Fatalf("Garden: %s", written)
	}
	work := titled(t, written, "Work")
	if hiring := titled(t, written, "Hiring"); hiring.String("parent") != work.String("id") || hiring.String("role") != "project" {
		t.Fatalf("Hiring: %s", written)
	}
	if launch := titled(t, written, "Launch"); launch.String("role") != "project" {
		t.Fatalf("Launch: %s", written)
	}
	if parent := titled(t, written, "Parent task"); parent.String("type") != "task" || parent.Has("role") {
		t.Fatalf("Parent task: %s", written)
	}
}

// A project imported --into a plain list stays a plain list: it is not where
// a project lives.
func TestInterchangeProjectIntoAListIsNotMarked(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Lists"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Garden","children":[{"title":"Plant bulbs"}]}]}`)
	plan := mustPreview(t, source, Options{Into: "aaaa0003"}, lib)
	_, written := built(t, plan, lib, Selection{})
	if garden := titled(t, written, "Garden"); garden.String("parent") != "aaaa0003" || garden.Has("role") {
		t.Fatalf("Garden: %s", written)
	}
}

// A closed area takes no new projects: --into it is refused, and an area of
// the file that names it does not put projects inside it.
func TestImportNeverFilesIntoAClosedArea(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home","state":"DONE","closed":"2026-01-01"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home","children":[{"kind":"project","title":"Garden","children":[{"title":"Plant bulbs"}]}]}]}`)
	if _, refusal := Preview(source, Options{Into: "aaaa0002"}, testEnv, lib); refusal == nil || refusal.Code != RefusalUnknownDestination {
		t.Fatalf("into a closed area: %+v", refusal)
	}
	plan := mustPreview(t, source, Options{}, lib)
	_, written := built(t, plan, lib, Selection{})
	if garden := titled(t, written, "Garden"); garden.String("parent") == "aaaa0002" {
		t.Fatalf("filed into the closed area: %s", written)
	}
}
