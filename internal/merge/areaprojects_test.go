package merge

import (
	"strings"
	"testing"
)

func areaBase() doc {
	return doc{
		{"type": "meta", "version": 2},
		{"type": "section", "id": "20000001", "title": "Projects"},
		{"type": "section", "id": "20000002", "title": "Home"},
		{"type": "section", "id": "20000003", "parent": "20000002", "title": "Garden", "role": "project"},
		{"type": "section", "id": "20000004", "title": "Office"},
	}
}

// movedTo is base with Garden filed under parent, placed right after it so
// the side stays in DFS pre-order.
func movedTo(base doc, parent, stamp string) doc {
	garden := map[string]any{}
	for key, value := range base.find("20000003") {
		garden[key] = value
	}
	garden["parent"], garden["updated"] = parent, stamp
	out := doc{}
	for _, row := range base.without("20000003") {
		out = append(out, row)
		if row["id"] == parent {
			out = append(out, garden)
		}
	}
	return out
}

// Both sides moving one section to different places is a conflict for a
// person, never a pick: either pick would silently undo the other's choice.
func TestCompetingSectionMovesAreAConflict(t *testing.T) {
	base := areaBase()
	ours := movedTo(base, "20000004", homeStamp)
	theirs := movedTo(base, "20000001", workStamp)
	result := Merge(base.text(t), ours.text(t), theirs.text(t))
	if result.OK() || !strings.Contains(result.Error, "20000003") {
		t.Fatalf("result = %+v", result)
	}
	// One side moving while the other edits is still an ordinary merge.
	theirs = base.change("20000003", map[string]any{"title": "Yard", "updated": workStamp})
	merged, _ := mergeDocs(t, base, ours, theirs)
	if got := merged.find("20000003"); got["parent"] != "20000004" || got["title"] != "Yard" {
		t.Fatalf("merged %v", got)
	}
	// Both sides making the same move agree.
	theirs = movedTo(base, "20000004", workStamp)
	if result := Merge(base.text(t), ours.text(t), theirs.text(t)); !result.OK() {
		t.Fatalf("same move: %s", result.Error)
	}
}

// The project marker is sticky: a side deleting it loses to one keeping it.
func TestDeletingTheProjectMarkerLosesToKeepingIt(t *testing.T) {
	base := areaBase()
	dropped := base.copy()
	delete(dropped.find("20000003"), "role")
	dropped = dropped.change("20000003", map[string]any{"updated": homeStamp})
	kept := base.change("20000003", map[string]any{"title": "Yard", "updated": workStamp})
	for _, sides := range [][2]doc{{dropped, kept}, {kept, dropped}} {
		merged, _ := mergeDocs(t, base, sides[0], sides[1])
		if got := merged.find("20000003"); got["role"] != "project" || got["title"] != "Yard" {
			t.Fatalf("merged %v", got)
		}
	}
	// A marker one side adds survives the other side's unrelated edit.
	unmarked := base.copy()
	delete(unmarked.find("20000003"), "role")
	marked := unmarked.change("20000003", map[string]any{"role": "project", "updated": homeStamp})
	edited := unmarked.change("20000003", map[string]any{"title": "Yard", "updated": workStamp})
	merged, _ := mergeDocs(t, unmarked, marked, edited)
	if got := merged.find("20000003"); got["role"] != "project" || got["title"] != "Yard" {
		t.Fatalf("merged %v", got)
	}
}

// Review of area-projects, P1: each side is valid, but together one places a
// project into Home and the other renames Home to a saved list. The merge
// would leave a marked project under a saved list, so it stops for review.
func TestAMergeThatMisplacesAProjectNeedsReview(t *testing.T) {
	base := doc{
		{"type": "meta", "version": 2},
		{"type": "section", "id": "20000001", "title": "Projects"},
		{"type": "section", "id": "20000003", "parent": "20000001", "title": "Garden"},
		{"type": "section", "id": "20000002", "title": "Home"},
	}
	ours := doc{
		{"type": "meta", "version": 2},
		{"type": "section", "id": "20000001", "title": "Projects"},
		{"type": "section", "id": "20000002", "title": "Home"},
		{"type": "section", "id": "20000003", "parent": "20000002", "title": "Garden", "role": "project", "updated": homeStamp},
	}
	theirs := base.change("20000002", map[string]any{"title": "Next Actions", "updated": workStamp})
	result := Merge(base.text(t), ours.text(t), theirs.text(t))
	if result.OK() || !strings.Contains(result.Error, `"Garden" is no longer in an area or under Projects`) {
		t.Fatalf("result = %+v", result)
	}
}

// A merge may not add a colliding title pair: each side creates its own// "Garden" project.
func TestAMergeThatAddsATitleCollisionNeedsReview(t *testing.T) {
	base := areaBase()
	ours := append(base.copy(), map[string]any{"type": "section", "id": "20000005", "title": "Shed"})
	theirs := append(base.copy(), map[string]any{"type": "section", "id": "20000006", "title": "shed"})
	result := Merge(base.text(t), ours.text(t), theirs.text(t))
	if result.OK() || !strings.Contains(result.Error, "two projects or areas are named") {
		t.Fatalf("result = %+v", result)
	}
	// A duplicate both sides already had is left alone.
	both := append(base.copy(), map[string]any{"type": "section", "id": "20000005", "title": "Shed"},
		map[string]any{"type": "section", "id": "20000006", "title": "shed"})
	if result := Merge(base.text(t), both.text(t), both.copy().change("20000004", map[string]any{"title": "Desk"}).text(t)); !result.OK() {
		t.Fatalf("existing duplicate blocked the merge: %s", result.Error)
	}
}
