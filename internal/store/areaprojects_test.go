package store

import (
	"os"
	"strings"
	"testing"
)

// An Inbox, the Projects heading with one project, an open area holding a
// plain list and a task, a second open area, and a closed area.
const areasFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Launch"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"TODO","title":"Ship it"}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"TODO","title":"Water plants"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"TODO","title":"Plant bulbs"}
{"type":"section","id":"aaaa0009","title":"Work"}
{"type":"section","id":"aaaa000a","title":"Old","state":"DONE","closed":"2026-01-01"}
`

func lineOf(t *testing.T, target *Store, id string) string {
	t.Helper()
	for _, line := range strings.Split(readStore(t, target), "\n") {
		if strings.Contains(line, `"id":"`+id+`"`) {
			return line
		}
	}
	t.Fatalf("no record %s", id)
	return ""
}

func idOrder(t *testing.T, target *Store) []string {
	t.Helper()
	ids := []string{}
	for _, line := range strings.Split(strings.TrimSpace(readStore(t, target)), "\n")[1:] {
		at := strings.Index(line, `"id":"`)
		ids = append(ids, line[at+6:at+14])
	}
	return ids
}

func TestCreateProjectInAreaIsAMarkedLastChild(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	result := target.CreateProjectInAreaAt("  Kitchen  ", "aaaa0005", "")
	if result.Status != MutationOK || result.Summary.CreatedID == "" {
		t.Fatalf("create = %+v", result)
	}
	id := result.Summary.CreatedID
	line := lineOf(t, target, id)
	if !strings.Contains(line, `"parent":"aaaa0005"`) || !strings.Contains(line, `"role":"project"`) ||
		!strings.Contains(line, `"title":"Kitchen"`) {
		t.Errorf("created %s", line)
	}
	assertIDs(t, idOrder(t, target), []string{"aaaa0001", "aaaa0002", "aaaa0003", "aaaa0004", "aaaa0005",
		"aaaa0006", "aaaa0007", "aaaa0008", id, "aaaa0009", "aaaa000a"}, "order")
	assertChecked(t, target)
	if status, label := target.HistoryStep(-1); status != HistoryOK || label != "create project: Kitchen" {
		t.Errorf("undo = %v %q", status, label)
	}
}

func TestCreateProjectInAreaRefusals(t *testing.T) {
	for _, testCase := range []struct {
		name, title, area string
		status            MutationStatus
		says              string
	}{
		{"closed area", "Kitchen", "aaaa000a", MutationConflict, "is DONE"},
		{"not an area", "Kitchen", "aaaa0003", MutationInvalid, "is not an area"},
		{"the Inbox", "Kitchen", "aaaa0001", MutationInvalid, "is not an area"},
		{"missing", "Kitchen", "ffffffff", MutationInvalid, "no area"},
		{"duplicate project", "launch", "aaaa0005", MutationInvalid, "already exists"},
		{"duplicate area", "WORK", "aaaa0005", MutationInvalid, "already exists"},
		{"blank", "  ", "aaaa0005", MutationInvalid, "blank"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			target, _ := writerFixture(t, areasFixture)
			result := target.CreateProjectInAreaAt(testCase.title, testCase.area, "")
			if result.Status != testCase.status || !strings.Contains(strings.Join(result.Errors, " "), testCase.says) {
				t.Errorf("got %v %v, want %v saying %q", result.Status, result.Errors, testCase.status, testCase.says)
			}
			if readStore(t, target) != areasFixture {
				t.Error("a refusal wrote bytes")
			}
		})
	}
}

// An area project's title is in the one namespace: a later project or area
// of the same name is refused wherever it is created.
func TestAreaProjectTitlesShareTheNamespace(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	if result := target.CreateProjectInAreaAt("Kitchen", "aaaa0005", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	if result := target.CreateProjectAt("kitchen", ""); result.Status != MutationInvalid {
		t.Errorf("project create = %v", result.Status)
	}
	if result := target.CreateAreaAt("Kitchen", "", func(string) bool { return false }); result.Status != MutationInvalid {
		t.Errorf("area create = %v", result.Status)
	}
	if result := target.CreateProjectInAreaAt("Kitchen", "aaaa0009", ""); result.Status != MutationInvalid {
		t.Errorf("second area create = %v", result.Status)
	}
}

func TestPlaceAPlainListIntoItsOwnAreaMarksItInPlace(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	result := target.PlaceProjectAt("aaaa0007", "aaaa0005", "")
	if result.Status != MutationOK {
		t.Fatalf("place = %+v", result)
	}
	if line := lineOf(t, target, "aaaa0007"); !strings.Contains(line, `"role":"project"`) {
		t.Errorf("not marked: %s", line)
	}
	assertIDs(t, idOrder(t, target), []string{"aaaa0001", "aaaa0002", "aaaa0003", "aaaa0004", "aaaa0005",
		"aaaa0006", "aaaa0007", "aaaa0008", "aaaa0009", "aaaa000a"}, "order")
	before := readStore(t, target)
	if again := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); again.Status != MutationNoChange {
		t.Errorf("repeat = %v", again.Status)
	}
	if readStore(t, target) != before {
		t.Error("a no-op wrote bytes")
	}
	assertChecked(t, target)
}

func TestPlaceMovesAProjectBetweenAreasAndBackUnderProjects(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	if result := target.PlaceProjectAt("aaaa0003", "aaaa0009", ""); result.Status != MutationOK {
		t.Fatalf("into Work = %+v", result)
	}
	line := lineOf(t, target, "aaaa0003")
	if !strings.Contains(line, `"parent":"aaaa0009"`) || !strings.Contains(line, `"role":"project"`) {
		t.Errorf("placed %s", line)
	}
	assertIDs(t, idOrder(t, target), []string{"aaaa0001", "aaaa0002", "aaaa0005", "aaaa0006", "aaaa0007",
		"aaaa0008", "aaaa0009", "aaaa0003", "aaaa0004", "aaaa000a"}, "order after into Work")
	assertChecked(t, target)

	if result := target.PlaceProjectAt("aaaa0003", "", ""); result.Status != MutationOK {
		t.Fatalf("back = %+v", result)
	}
	line = lineOf(t, target, "aaaa0003")
	if !strings.Contains(line, `"parent":"aaaa0002"`) || !strings.Contains(line, `"role":"project"`) {
		t.Errorf("the marker must stay under Projects: %s", line)
	}
	if again := target.PlaceProjectAt("aaaa0003", "", ""); again.Status != MutationNoChange {
		t.Errorf("repeat = %v", again.Status)
	}
	assertChecked(t, target)
}

func TestPlaceUnderProjectsCreatesTheHeadingInTheSameWrite(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden","role":"project"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"TODO","title":"Plant bulbs"}
`
	target, _ := writerFixture(t, tree)
	result := target.PlaceProjectAt("aaaa0007", "", "")
	if result.Status != MutationOK || !result.Summary.CreatedRoot {
		t.Fatalf("place = %+v", result)
	}
	root := result.Summary.RootID
	if line := lineOf(t, target, root); !strings.Contains(line, `"title":"Projects"`) {
		t.Errorf("root %s", line)
	}
	assertIDs(t, idOrder(t, target), []string{"aaaa0005", root, "aaaa0007", "aaaa0008"}, "order")
	assertChecked(t, target)
	if status, _ := target.HistoryStep(-1); status != HistoryOK || readStore(t, target) != tree {
		t.Error("one undo did not restore the file")
	}
}

func TestPlaceRefusals(t *testing.T) {
	const nested = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"section","id":"aaaa0008","parent":"aaaa0007","title":"Beds"}
{"type":"section","id":"aaaa0009","parent":"aaaa0007","title":"Shed","role":"project"}
{"type":"section","id":"aaaa000b","title":"Launch"}
`
	for _, testCase := range []struct {
		name, fixture, id, area string
		status                  MutationStatus
		says                    string
	}{
		{"an area", areasFixture, "aaaa0005", "aaaa0009", MutationConflict, "only a project"},
		{"a task", areasFixture, "aaaa0004", "aaaa0009", MutationNotFound, ""},
		{"closed area", areasFixture, "aaaa0003", "aaaa000a", MutationConflict, "is DONE"},
		{"into a project", areasFixture, "aaaa0007", "aaaa0003", MutationInvalid, "is not an area"},
		{"a nested list", nested, "aaaa0008", "", MutationConflict, "only a project"},
		{"holds a project", nested, "aaaa0007", "", MutationConflict, "holds a project"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			target, _ := writerFixture(t, testCase.fixture)
			result := target.PlaceProjectAt(testCase.id, testCase.area, "")
			if result.Status != testCase.status || !strings.Contains(strings.Join(result.Errors, " "), testCase.says) {
				t.Errorf("got %v %v, want %v saying %q", result.Status, result.Errors, testCase.status, testCase.says)
			}
			if readStore(t, target) != testCase.fixture {
				t.Error("a refusal wrote bytes")
			}
		})
	}
	// A plain list that would join the namespace under a taken title.
	const clash = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Work"}
{"type":"section","id":"aaaa0009","title":"Work"}
`
	target, _ := writerFixture(t, clash)
	if result := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); result.Status != MutationInvalid {
		t.Errorf("clash = %v %v", result.Status, result.Errors)
	}
}

func TestPlaceAllInAreaMarksEveryPlainListInOneWrite(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"TODO","title":"Water plants"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"section","id":"aaaa0008","parent":"aaaa0007","title":"Beds"}
{"type":"section","id":"aaaa0009","parent":"aaaa0005","title":"Kitchen","role":"project"}
{"type":"section","id":"aaaa000b","parent":"aaaa0005","title":"Garage"}
`
	target, _ := writerFixture(t, tree)
	ids, refusal := PlanPlaceAll(freshRecords(target.org), "aaaa0005")
	if refusal != nil {
		t.Fatal(refusal)
	}
	assertIDs(t, ids, []string{"aaaa0007", "aaaa000b"}, "preview")
	result := target.PlaceAllInAreaAt("aaaa0005", "")
	if result.Status != MutationOK {
		t.Fatalf("place all = %+v", result)
	}
	assertIDs(t, result.TouchedIDs, []string{"aaaa0007", "aaaa000b"}, "marked")
	for _, id := range []string{"aaaa0007", "aaaa000b"} {
		if line := lineOf(t, target, id); !strings.Contains(line, `"role":"project"`) {
			t.Errorf("not marked: %s", line)
		}
	}
	if line := lineOf(t, target, "aaaa0008"); strings.Contains(line, "role") {
		t.Errorf("a nested list was marked: %s", line)
	}
	assertChecked(t, target)
	if again := target.PlaceAllInAreaAt("aaaa0005", ""); again.Status != MutationNoChange {
		t.Errorf("repeat = %v", again.Status)
	}
	if status, _ := target.HistoryStep(-1); status != HistoryOK || readStore(t, target) != tree {
		t.Error("one undo did not restore the file")
	}
}

func TestPlaceAllInAreaRefusesAnyCollisionWhole(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"section","id":"aaaa0009","parent":"aaaa0005","title":"Work"}
{"type":"section","id":"aaaa000b","title":"Work"}
`
	target, _ := writerFixture(t, tree)
	result := target.PlaceAllInAreaAt("aaaa0005", "")
	if result.Status != MutationConflict || !strings.Contains(result.FirstError(), `"Work" already exists`) {
		t.Fatalf("got %+v", result)
	}
	if readStore(t, target) != tree {
		t.Error("a refusal wrote bytes")
	}
}

// Archiving an area never sweeps its projects, with force too: the store
// refuses under the lock and names them.
func TestArchiveRefusesAnAreaHoldingProjects(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	if result := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	before := readStore(t, target)
	result := target.ArchiveProjectResult("aaaa0005", "2026-12-14", "")
	if result.Status != MutationConflict || !strings.Contains(result.FirstError(), `holds projects ("Garden")`) {
		t.Fatalf("archive = %+v", result)
	}
	if readStore(t, target) != before {
		t.Error("a refusal wrote bytes")
	}
	if _, err := os.Stat(target.archive); err == nil {
		t.Error("a refusal created an archive file")
	}
	// The project itself archives, and then the area may.
	if result := target.ArchiveProjectResult("aaaa0007", "2026-12-14", ""); result.Status != MutationOK {
		t.Fatalf("project archive = %+v", result)
	}
	if result := target.ArchiveProjectResult("aaaa0005", "2026-12-14", ""); result.Status != MutationOK {
		t.Fatalf("area archive = %+v", result)
	}
}

func TestRenameRefusesTitlesThatChangeWhatASectionHolds(t *testing.T) {
	const rootless = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden","role":"project"}
{"type":"section","id":"aaaa0009","title":"Empty"}
`
	target, _ := writerFixture(t, rootless)
	for _, title := range []string{"Projects", "Next Actions", "someday"} {
		result := target.RenameSectionResult("aaaa0005", title, "")
		if result.Status != MutationConflict {
			t.Errorf("rename to %q = %+v", title, result)
		}
	}
	if readStore(t, target) != rootless {
		t.Error("a refusal wrote bytes")
	}
	// An empty section may become the Projects heading, and a nested list
	// may take any title.
	if result := target.RenameSectionResult("aaaa0009", "Projects", ""); result.Status != MutationOK {
		t.Errorf("empty to Projects = %+v", result)
	}
	if result := target.RenameSectionResult("aaaa0007", "Waiting", ""); result.Status != MutationOK {
		t.Errorf("nested = %+v", result)
	}
	if result := target.RenameSectionResult("aaaa0005", "Household", ""); result.Status != MutationOK {
		t.Errorf("plain rename = %+v", result)
	}
}

// An archived area project goes back under its area while that area is live
// and open, and under Projects otherwise, keeping its marker either way. The
// preview says which.
func TestRestoreReturnsAnAreaProjectToItsAreaOrProjects(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		closeArea bool
		parent    string
		kind      string
		fallback  bool
	}{
		{"open area", false, "aaaa0005", "area", false},
		{"closed area", true, "aaaa0002", "projects_root", true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			target, _ := writerFixture(t, areasFixture)
			if result := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); result.Status != MutationOK {
				t.Fatal(result)
			}
			if result := target.ArchiveProjectResult("aaaa0007", "2026-12-14", ""); result.Status != MutationOK {
				t.Fatal(result)
			}
			if testCase.closeArea {
				if _, status := target.CompleteProjectAt("aaaa0005", "2026-12-14", ""); status != MutationOK {
					t.Fatal(status)
				}
			}
			preview := target.RestoreArchived(RestoreRequest{ID: "aaaa0007", Preview: true})
			if !preview.OK() || preview.Plan.DestinationKind != testCase.kind || preview.Plan.Fallback != testCase.fallback {
				t.Fatalf("preview = %+v", preview.Plan)
			}
			done := target.RestoreArchived(RestoreRequest{ID: "aaaa0007", ExpectedRevision: preview.StoreRevision})
			if !done.OK() {
				t.Fatalf("restore = %+v", done)
			}
			line := lineOf(t, target, "aaaa0007")
			if !strings.Contains(line, `"parent":"`+testCase.parent+`"`) || !strings.Contains(line, `"role":"project"`) {
				t.Errorf("restored %s", line)
			}
			assertChecked(t, target)
		})
	}
}

// Review of area-projects, P1: with a Projects heading anywhere, no other
// top-level section may take the title, or it would become the heading and
// demote every project under the real one.
func TestRenameToProjectsIsRefusedWhileAHeadingExists(t *testing.T) {
	const tree = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Launch"}
{"type":"section","id":"aaaa0009","title":"Empty"}
`
	target, _ := writerFixture(t, tree)
	for _, id := range []string{"aaaa0005", "aaaa0009"} {
		if result := target.RenameSectionResult(id, "projects", ""); result.Status != MutationConflict {
			t.Errorf("rename %s = %+v", id, result)
		}
	}
	if readStore(t, target) != tree {
		t.Error("a refusal wrote bytes")
	}
}

// Review of area-projects, P2: rename keeps the one title namespace.
func TestRenameKeepsTheTitleNamespace(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	if result := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	for _, testCase := range []struct{ id, title string }{
		{"aaaa0007", "launch"}, // an area project to a project's title
		{"aaaa0003", "Garden"}, // a project to an area project's title
		{"aaaa0009", "HOME"},   // an area to another area's title
	} {
		if result := target.RenameSectionResult(testCase.id, testCase.title, ""); result.Status != MutationConflict ||
			!strings.Contains(result.FirstError(), "already exists") {
			t.Errorf("rename %s to %q = %+v", testCase.id, testCase.title, result)
		}
	}
	// A section may change its own title's case, and a plain list is outside
	// the namespace.
	if result := target.RenameSectionResult("aaaa0007", "GARDEN", ""); result.Status != MutationOK {
		t.Errorf("own title = %+v", result)
	}
}

// Review of area-projects, P2: archive Garden from Home, create another
// Garden, and restoring the first is refused rather than making two.
func TestRestoreKeepsTheTitleNamespace(t *testing.T) {
	target, _ := writerFixture(t, areasFixture)
	if result := target.PlaceProjectAt("aaaa0007", "aaaa0005", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	if result := target.ArchiveProjectResult("aaaa0007", "2026-12-14", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	if result := target.CreateProjectAt("Garden", ""); result.Status != MutationOK {
		t.Fatal(result)
	}
	preview := target.RestoreArchived(RestoreRequest{ID: "aaaa0007", Preview: true})
	if preview.Status != MutationConflict || !strings.Contains(strings.Join(preview.Errors, " "), "already exists") {
		t.Fatalf("preview = %+v", preview)
	}
}

// Review of area-projects, P1: a sync fast-forward adopts the remote bytes,
// but not a tree with a colliding title pair this device and the base never
// had; that is a conflict for review and nothing is written.
func TestSyncFastForwardRefusesANewTitleCollision(t *testing.T) {
	const head = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Launch"}
`
	target, _ := writerFixture(t, head)
	start := target.SyncLibrary(nil)
	base := start.Pair
	remote := syncTestPair(head + `{"type":"section","id":"aaaa0004","title":"launch"}
`)
	result := target.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: remote})
	if result.Status != MutationConflict || readStore(t, target) != head {
		t.Fatalf("sync = %+v", result)
	}
	// An ordinary fast-forward still lands.
	fine := syncTestPair(head + `{"type":"section","id":"aaaa0004","title":"Home"}
`)
	if result := target.SyncLibrary(&SyncMerge{ExpectedRevision: start.Pair.Revision, Base: &base, Remote: fine}); result.Status != MutationOK {
		t.Fatalf("fast-forward = %+v", result)
	}
}
