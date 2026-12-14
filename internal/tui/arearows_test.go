package tui

import (
	"strings"
	"testing"
)

// The store the GH #48 report builds with the CLI: a project under the
// Projects heading, an area (Home) whose only work is inside a project filed
// in it (Garden), and an area with a task of its own (Studio).
const areaRowsFixture = `{"type":"meta","version":2}
{"type":"section","id":"dddd0001","title":"Inbox"}
{"type":"section","id":"dddd0002","title":"Projects"}
{"type":"section","id":"dddd0003","parent":"dddd0002","title":"Launch the site"}
{"type":"task","id":"dddd0004","parent":"dddd0003","state":"NEXT","title":"pick a generator"}
{"type":"section","id":"dddd0005","title":"Home"}
{"type":"section","id":"dddd0006","parent":"dddd0005","title":"Garden","role":"project"}
{"type":"task","id":"dddd0007","parent":"dddd0006","state":"NEXT","title":"Plant the beans"}
{"type":"section","id":"dddd0008","title":"Studio"}
{"type":"task","id":"dddd0009","parent":"dddd0008","state":"TODO","title":"Sweep the floor"}
`

func projectRowFor(rows []Row, title string) (Row, bool) {
	for _, row := range rows {
		if row.Project != nil && row.Project.Title == title {
			return row, true
		}
	}
	return Row{}, false
}

// tasks GH #48: an area whose work is all inside its projects is live. It
// keeps a selectable row that says how many projects it holds, a project in
// an area names it, and the AREAS badge counts it as open.
func TestAnAreaWithAnOpenProjectKeepsASelectableRow(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: areaRowsFixture})
	harness.model.SwitchView(ViewProjects)
	rows := harness.model.Rows()
	text := strings.Join(rowTextsOf(rows), "\n")

	home, found := projectRowFor(rows, "Home")
	if !found || !home.Selectable() {
		t.Fatalf("Home has no selectable row:\n%s", text)
	}
	if !strings.Contains(home.Text, "1 project") {
		t.Errorf("Home's row does not say what it holds: %q", home.Text)
	}
	if strings.Contains(home.Text, "0/0") {
		t.Errorf("Home's row shows a task ratio it has no tasks for: %q", home.Text)
	}

	garden, found := projectRowFor(rows, "Garden")
	if !found || !strings.Contains(garden.Text, "in Home") {
		t.Errorf("Garden's row does not name its area: %q", garden.Text)
	}
	if launch, found := projectRowFor(rows, "Launch the site"); !found || strings.Contains(launch.Text, " in ") {
		t.Errorf("a project under the Projects heading names an area: %q", launch.Text)
	}

	// Studio has tasks of its own and keeps its ratio.
	if studio, found := projectRowFor(rows, "Studio"); !found || !strings.Contains(studio.Text, "0/1") {
		t.Errorf("Studio's row: %q", studio.Text)
	}
	if areas := headingRowText(rows, "AREAS"); strings.Contains(areas, "/") {
		t.Errorf("AREAS badge = %q, want both areas counted as open", areas)
	}
	for _, row := range rows {
		if row.Project == nil && row.Item == nil && strings.Contains(row.Text, "Home") {
			t.Errorf("Home is still on the dormant tail: %q", row.Text)
		}
	}
}

// When the only task in its project is done, the area has nothing live and
// does not keep a row of its own.
func TestAnAreaFollowsItsProjectsLiveness(t *testing.T) {
	closed := strings.Replace(areaRowsFixture,
		`"state":"NEXT","title":"Plant the beans"}`,
		`"state":"DONE","title":"Plant the beans","closed":"2026-07-01"}`, 1)
	harness := newModelHarness(t, harnessOptions{live: closed})
	harness.model.SwitchView(ViewProjects)
	if _, found := projectRowFor(harness.model.Rows(), "Home"); found {
		t.Errorf("Home kept a row with nothing open under it:\n%s", strings.Join(rowTextsOf(harness.model.Rows()), "\n"))
	}
}

// An area's row is a leaf: its projects live in PROJECTS, so there is nothing
// under it to fold. Complete and drop are never offered on an area, which the
// shared core refuses; a project still offers them.
func TestAnAreaRowIsALeafAndCannotBeCompleted(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: areaRowsFixture})
	harness.model.SwitchView(ViewProjects)
	if home, _ := projectRowFor(harness.model.Rows(), "Home"); home.HasMarker() {
		t.Errorf("Home's row offers a fold with nothing under it: %q", home.Text)
	}
	for id, want := range map[string]bool{"dddd0005": false, "dddd0008": false, "dddd0006": true} {
		harness.selectRowByID(id)
		if got := harness.model.availability("project_open_selected?"); got != want {
			t.Errorf("complete/drop offered on %s = %v, want %v", id, got, want)
		}
	}
}
