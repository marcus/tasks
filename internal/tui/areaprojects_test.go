package tui

import (
	"strings"
	"testing"
)

const areaProjectsTUIFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"NEXT","title":"Water plants"}
{"type":"task","id":"aaaa000a","parent":"aaaa0005","state":"DONE","title":"Old chore","closed":"2026-12-01"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden","role":"project"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"NEXT","title":"Plant bulbs"}
{"type":"task","id":"aaaa0009","parent":"aaaa0007","state":"DONE","title":"Dig beds","closed":"2026-12-01"}
{"type":"task","id":"aaaa000b","parent":"aaaa0007","state":"DONE","title":"Buy seeds","closed":"2026-12-01"}
`

// Review of area-projects, P2: review ownership is disjoint. On the Projects
// tab an area's body and its hidden-history count stop at its projects, so
// a project's task is shown and counted once, under the project.
func TestAnAreaDoesNotReviewItsProjectsTasks(t *testing.T) {
	harness := newModelHarness(t, harnessOptions{live: areaProjectsTUIFixture})
	harness.model.SwitchView(ViewProjects)
	rows := harness.model.Rows()
	text := rowTexts(harness)
	if strings.Count(text, "Plant bulbs") != 1 {
		t.Fatalf("the project's task is not shown exactly once:\n%s", text)
	}
	home := headingRowText(rows, "Home")
	if !strings.Contains(home, "· 1 closed") {
		t.Fatalf("Home heading %q should count only its own closed task", home)
	}
	garden := headingRowText(rows, "Garden")
	if !strings.Contains(garden, "· 2 closed") {
		t.Fatalf("Garden heading %q", garden)
	}
	// The project's row sits under the project, not under the area: the
	// first heading above it is Garden.
	above := ""
	for _, row := range rows {
		if row.Item == nil && strings.TrimSpace(row.Text) != "" {
			above = row.Text
		}
		if row.Item != nil && row.Item.Title == "Plant bulbs" {
			break
		}
	}
	if !strings.Contains(above, "Garden") {
		t.Fatalf("Plant bulbs sits under %q:\n%s", above, text)
	}
}
