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

// Review of area-projects, P1: an explicit kind is kept or refused, never
// changed. A project --into a plain list, an area --into anything, and a
// project inside a project are refused with the reason; a project --into an
// area is a marked project there.
func TestInterchangeExplicitKindsAreKeptOrRefused(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Lists"}
`)
	project := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Garden","children":[{"title":"Plant bulbs"}]}]}`)
	area := []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Work","children":[{"title":"File report"}]}]}`)
	for _, testCase := range []struct {
		name   string
		source []byte
		into   string
		says   string
	}{
		{"project into a list", project, "aaaa0003", "a project goes in an area or under Projects"},
		{"project into the Inbox", project, "aaaa0001", "a project goes in an area or under Projects"},
		{"area into an area", area, "aaaa0002", "an area belongs at the top level"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, refusal := Preview(testCase.source, Options{Into: testCase.into}, testEnv, lib)
			if refusal == nil || !strings.Contains(refusal.Message, testCase.says) {
				t.Fatalf("refusal %+v", refusal)
			}
		})
	}
	nested := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Outer","children":[{"kind":"project","title":"Inner"}]}]}`)
	if _, refusal := Preview(nested, Options{}, testEnv, lib); refusal == nil || !strings.Contains(refusal.Message, "a project belongs at the top level or directly inside an area") {
		t.Fatalf("nested refusal %+v", refusal)
	}
	plan := mustPreview(t, project, Options{Into: "aaaa0002"}, lib)
	_, written := built(t, plan, lib, Selection{})
	if garden := titled(t, written, "Garden"); garden.String("parent") != "aaaa0002" || garden.String("role") != "project" {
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

// Review of area-projects, P2: projects and areas share one title namespace.
// A project of the file joins the open project of that name wherever it now
// lives (moved into an area), and a file that would make two of one name is
// refused with both items named.
func TestImportKeepsTheTitleNamespace(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0003","title":"Home"}
{"type":"section","id":"aaaa0004","parent":"aaaa0003","title":"Garden","role":"project"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"garden","children":[{"title":"Plant bulbs"}]}]}`)
	plan := mustPreview(t, source, Options{}, lib)
	_, written := built(t, plan, lib, Selection{})
	if strings.Count(strings.ToLower(written), `"title":"garden"`) != 1 || titled(t, written, "Plant bulbs").String("parent") != "aaaa0004" {
		t.Fatalf("did not join the moved project: %s", written)
	}
	twice := []byte(`{"format":"tasks-import/1","items":[
{"kind":"area","title":"Work","children":[{"kind":"project","title":"Misc"}]},
{"kind":"area","title":"Play","children":[{"kind":"project","title":"Misc"}]}]}`)
	if _, refusal := Preview(twice, Options{}, testEnv, lib); refusal == nil || !strings.Contains(refusal.Message, `two projects or areas named "Misc"`) {
		t.Fatalf("refusal %+v", refusal)
	}
}
