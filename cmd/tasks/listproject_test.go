package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/api"
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/determinism"
	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// `tasks list --project <ref>`: the tasks inside one project, one area, or a
// list inside either.
//
// The corpus is testdata/fixtures/valid/project-listing. Its "Website relaunch"
// project (e1000020) holds tasks directly, in a "Content" list, in a "Blog"
// list inside that, and as subtasks, in every lifecycle state. "Website
// analytics" shares a title word with it and "Office move" is a closed
// project. "Household" (e1000070) is an area holding a task of its own, a
// plain "Garden" list, and a marked project, "Kitchen refit" (e1000090), with
// a "Contractors" list in it. The archive holds roots swept from each of those
// places, a project archived whole out of the area, and one root that records
// no origin at all.

// listIDs is the ids `list <args> --json` answered with, in order.
func listIDs(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	result := runCLI(t, dir, append(append([]string{"list"}, args...), "--json")...)
	if result.status != 0 {
		t.Fatalf("list %v: exit %d, stderr %q", args, result.status, result.stderr)
	}
	var rows []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(result.stdout), &rows); err != nil {
		t.Fatalf("list %v: %v (%s)", args, err, result.stdout)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func assertIDs(t *testing.T, got, want []string, context string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("%s\n  got  %v\n  want %v", context, got, want)
	}
}

// The two questions the flag exists to answer, one call each, plus every other
// scope: none of them may quietly list the whole store instead.
func TestListProjectLimitsEveryScopeToTheProject(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	archived := []string{"e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000105"}
	live := []string{
		"e1000021", "e1000022", "e1000023", "e1000024", "e1000025", "e1000026", "e1000027",
		"e1000028", "e1000029", "e100002a", "e1000031", "e1000032", "e1000041",
	}
	for _, testCase := range []struct {
		args []string
		want []string
	}{
		// What can be worked on in the project: open and available now.
		{[]string{"--project", "Website relaunch"},
			[]string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}},
		// What the project finished.
		{[]string{"--project", "Website relaunch", "--done"},
			[]string{"e1000026", "e1000027", "e100002a", "e1000032"}},
		{[]string{"-d", "--project", "Website relaunch"},
			[]string{"e1000026", "e1000027", "e100002a", "e1000032"}},
		{[]string{"--project", "Website relaunch", "--proposed"}, []string{"e1000025"}},
		{[]string{"--project", "Website relaunch", "--archived"}, archived},
		{[]string{"--project", "Website relaunch", "--all"}, append(append([]string{}, live...), archived...)},
		{[]string{"--project", "Website relaunch", "--rejected"}, []string{"e1000027", "e1000105"}},
		{[]string{"--project", "Website relaunch", "--unavailable"}, []string{"e1000022", "e1000023"}},
		{[]string{"--project", "Website relaunch", "--someday"}, []string{"e1000023"}},
		{[]string{"--project", "Website relaunch", "--delegated"}, []string{"e1000024"}},
		// The one agent-ready task and the one recurring task are in the other
		// project: nothing here, and found there.
		{[]string{"--project", "Website relaunch", "--agent-ready"}, []string{}},
		{[]string{"--project", "Website relaunch", "--recurring"}, []string{}},
		{[]string{"--project", "Website analytics", "--agent-ready"}, []string{"e1000053"}},
		{[]string{"--project", "Website analytics", "--recurring"}, []string{"e1000054"}},
		{[]string{"--project", "Website analytics", "--delegated"}, []string{"e1000053"}},
		// Filters, alone and stacked, on either side of the flag.
		{[]string{"@computer", "--project", "Website relaunch"}, []string{"e1000021", "e1000029", "e1000031"}},
		{[]string{"--project", "Website relaunch", "+writing"}, []string{"e1000031"}},
		{[]string{"--project", "Website relaunch", "-A"}, []string{"e1000021"}},
		{[]string{"--project", "Website relaunch", "/post"}, []string{"e1000028", "e1000029", "e1000041"}},
		{[]string{"--project", "Website relaunch", "--body", "/announce"}, []string{"e1000041"}},
		{[]string{"--project", "Website relaunch", "--all", "-B"}, []string{"e1000025", "e1000031"}},
		// A closed project lists what it finished.
		{[]string{"--project", "Office move"}, []string{}},
		{[]string{"--project", "Office move", "--done"}, []string{"e1000061", "e1000062"}},
	} {
		assertIDs(t, listIDs(t, dir, testCase.args...), testCase.want, strings.Join(testCase.args, " "))
	}

	// Without the flag the same scope reaches the other projects and the area,
	// which is what a dropped limit would look like.
	assertIDs(t, listIDs(t, dir, "--done"), []string{
		"e1000026", "e1000027", "e100002a", "e1000032", "e1000052", "e1000061", "e1000062", "e1000082", "e1000093",
	}, "unlimited --done")
	assertIDs(t, listIDs(t, dir, "--agent-ready"), []string{"e1000053"}, "unlimited --agent-ready")
	assertIDs(t, listIDs(t, dir, "--recurring"), []string{"e1000054"}, "unlimited --recurring")
	assertIDs(t, listIDs(t, dir, "--delegated"), []string{"e1000024", "e1000053"}, "unlimited --delegated")
}

// The fixture's archive is written by hand, so this asks the real writers: a
// sweep moves the project's finished tasks out of the live file, and the
// listing follows them by the origin the sweep recorded. What the project
// holds under `--all` is the same before and after.
func TestListProjectFollowsWhatASweepMovedOut(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	before := listIDs(t, dir, "--project", "Website relaunch", "--all")
	wasArchived := listIDs(t, dir, "--project", "Website relaunch", "--archived")
	finished := []string{"e1000026", "e1000027", "e100002a", "e1000032"}
	assertIDs(t, listIDs(t, dir, "--project", "Website relaunch", "--done"), finished, "before the sweep")

	if swept := runCLI(t, dir, "archive"); swept.status != 0 {
		t.Fatalf("archive: exit %d %q", swept.status, swept.stderr)
	}
	// One was filed directly in the project, one in a list inside it and one
	// under a task that is still open: each is still the project's.
	assertIDs(t, listIDs(t, dir, "--project", "Website relaunch", "--done"), []string{}, "after the sweep")
	assertIDs(t, listIDs(t, dir, "--project", "Website relaunch", "--archived"),
		append(append([]string{}, wasArchived...), finished...), "archived after the sweep")
	after := map[string]bool{}
	for _, id := range listIDs(t, dir, "--project", "Website relaunch", "--all") {
		after[id] = true
	}
	if len(after) != len(before) {
		t.Errorf("--all holds %d tasks after the sweep, %d before", len(after), len(before))
	}
	for _, id := range before {
		if !after[id] {
			t.Errorf("%s left the project's --all listing in the sweep", id)
		}
	}
	// The other project's swept task did not come along.
	assertIDs(t, listIDs(t, dir, "--project", "Website analytics", "--archived"),
		[]string{"e1000106", "e1000052"}, "the other project after the sweep")

	// A project archived whole leaves the live file, so it can no longer be
	// named; its tasks are still found under the Projects heading it left.
	whole := copyFixtureStore(t, "project-listing")
	if archived := runCLI(t, whole, "project", "archive", "Office move"); archived.status != 0 {
		t.Fatalf("project archive: exit %d %q", archived.status, archived.stderr)
	}
	if gone := runCLI(t, whole, "list", "--project", "Office move", "--archived"); gone.status != 2 {
		t.Errorf("an archived project still resolves: exit %d %q", gone.status, gone.stdout)
	}
	assertIDs(t, listIDs(t, whole, "--project", "Projects", "--archived"), []string{
		"e1000111", "e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000106", "e1000105",
		"e1000061", "e1000062",
	}, "the Projects heading after a project was archived whole")
}

// An area holds projects: a section marked `"role":"project"` inside an area
// is a project, resolved and labelled as `projects` and `project show` resolve
// and label it. Naming the project lists only that project. Naming its area
// lists the area's whole subtree, the project's tasks included, which is more
// than the area's rollup counts: that one stops at its projects.
func TestListProjectReachesAProjectInsideAnArea(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")

	// The ref resolves as a project ref, to the section the project verbs name.
	open := []string{"e1000091", "e1000095"}
	for _, ref := range []string{"Kitchen refit", "kitchen", "refit", "L34", "e1000090"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), open, "ref "+ref)
		shown := decodeObject(t, runCLI(t, dir, "project", "show", ref, "--json").stdout)
		if shown["id"] != "e1000090" || shown["kind"] != "project" || shown["parent_id"] != "e1000070" {
			t.Errorf("project show %q = %v", ref, shown)
		}
	}
	listed := runCLI(t, dir, "list", "--project", "kitchen")
	want := "Kitchen refit  [project]\n" +
		"\n" +
		"TODO\n" +
		"  Compare the tile quotes\n" +
		"\n" +
		"NEXT\n" +
		"  Measure the worktops\n" +
		"\n" +
		"1 more open, not available now (--unavailable)\n"
	if listed.status != 0 || listed.stdout != want || listed.stderr != "" {
		t.Fatalf("list --project kitchen: exit %d, stderr %q\n%s", listed.status, listed.stderr, listed.stdout)
	}
	// The line `project show` opens with is the line the listing opens with.
	if shown := runCLI(t, dir, "project", "show", "kitchen"); !strings.HasPrefix(shown.stdout, "Kitchen refit  [project]\n") {
		t.Errorf("project show kitchen opens %q", shown.stdout)
	}

	for _, testCase := range []struct {
		args []string
		want []string
	}{
		{[]string{"--project", "Kitchen refit", "--unavailable"}, []string{"e1000092"}},
		{[]string{"--project", "Kitchen refit", "--done"}, []string{"e1000093"}},
		// Swept from the project and from the list inside it; not the task of
		// the project archived whole, which was the area's and never this one's.
		{[]string{"--project", "Kitchen refit", "--archived"}, []string{"e1000120", "e1000121"}},
		{[]string{"--project", "Kitchen refit", "--all"},
			[]string{"e1000091", "e1000092", "e1000093", "e1000095", "e1000120", "e1000121"}},
		// The area: its own task, its plain list, its project and the list in it.
		{[]string{"--project", "Household"}, []string{"e1000071", "e1000081", "e1000091", "e1000095"}},
		{[]string{"--project", "Household", "--unavailable"}, []string{"e1000092"}},
		{[]string{"--project", "Household", "--done"}, []string{"e1000082", "e1000093"}},
		{[]string{"--project", "Household", "--archived"}, []string{"e1000107", "e1000120", "e1000121", "e1000131"}},
		{[]string{"--project", "Household", "--all"},
			[]string{"e1000071", "e1000081", "e1000082", "e1000091", "e1000092", "e1000093", "e1000095",
				"e1000107", "e1000120", "e1000121", "e1000131"}},
		// The plain list beside the project holds none of the project's tasks,
		// and the Projects heading holds neither the area's project nor the area.
		{[]string{"--project", "Garden"}, []string{"e1000081"}},
		{[]string{"--project", "Projects", "/tile"}, []string{}},
		{[]string{"--project", "Projects", "--all", "/cupboards"}, []string{}},
	} {
		assertIDs(t, listIDs(t, dir, testCase.args...), testCase.want, strings.Join(testCase.args, " "))
	}
	area := runCLI(t, dir, "list", "--project", "Household")
	want = "Household  [area]\n" +
		"\n" +
		"TODO\n" +
		"  Order the seeds\n" +
		"  Compare the tile quotes\n" +
		"\n" +
		"NEXT\n" +
		"  Renew the car insurance  8/1\n" +
		"  Measure the worktops\n" +
		"\n" +
		"1 more open, not available now (--unavailable)\n"
	if area.status != 0 || area.stdout != want || area.stderr != "" {
		t.Fatalf("list --project Household: exit %d, stderr %q\n%s", area.status, area.stderr, area.stdout)
	}

	// Each row says which section it is filed in, so the area's listing tells
	// its own tasks from its project's.
	var rows []map[string]any
	if err := json.Unmarshal([]byte(runCLI(t, dir, "list", "--project", "Household", "--json").stdout), &rows); err != nil {
		t.Fatal(err)
	}
	filed := map[string]any{}
	for _, row := range rows {
		filed[row["id"].(string)] = row["project"]
	}
	for id, want := range map[string]any{
		"e1000071": "Household", "e1000081": "Garden", "e1000091": "Kitchen refit", "e1000095": "Contractors",
	} {
		if filed[id] != want {
			t.Errorf("%s: project = %v, want %v", id, filed[id], want)
		}
	}

	// The rollup answers a different question. `projects` counts the area's
	// own open tasks and leaves its project's to the project; the listing is
	// everything inside the area. Open and available plus `--unavailable` is
	// the two rollups together.
	household := decodeObject(t, runCLI(t, dir, "project", "show", "Household", "--json").stdout)
	kitchen := decodeObject(t, runCLI(t, dir, "project", "show", "Kitchen refit", "--json").stdout)
	inArea := len(listIDs(t, dir, "--project", "Household")) + len(listIDs(t, dir, "--project", "Household", "--unavailable"))
	if household["open_count"] != float64(2) || kitchen["open_count"] != float64(3) || inArea != 5 {
		t.Errorf("the area's rollup counts %v, its project's %v, and the area lists %d open tasks",
			household["open_count"], kitchen["open_count"], inArea)
	}
}

// The fixture's area project is written by hand, so this asks the real
// writers: a project created in an area, a plain list marked as a project, a
// project moved out of its area, and one archived whole. After each, the
// listing answers from where the sections are now.
func TestListProjectFollowsProjectsIntoAndOutOfAnArea(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")

	// Created in the area and filed into: listed by its title, and by its area.
	if created := runCLI(t, dir, "project", "create", "Pantry", "--in-area", "Household"); created.status != 0 {
		t.Fatalf("project create --in-area: exit %d %q", created.status, created.stderr)
	}
	if filed := runCLI(t, dir, "capture", "Buy shelf liner", "--project", "Pantry"); filed.status != 0 {
		t.Fatalf("capture --project Pantry: exit %d %q", filed.status, filed.stderr)
	}
	pantry := runCLI(t, dir, "list", "--project", "Pantry")
	if pantry.status != 0 || !strings.HasPrefix(pantry.stdout, "Pantry  [project]\n") || !strings.Contains(pantry.stdout, "Buy shelf liner") {
		t.Fatalf("list --project Pantry: exit %d\n%s", pantry.status, pantry.stdout)
	}
	if area := runCLI(t, dir, "list", "--project", "Household"); !strings.Contains(area.stdout, "Buy shelf liner") {
		t.Errorf("the area does not list the new project's task:\n%s", area.stdout)
	}

	// A plain list marked as a project keeps its tasks and changes its kind.
	if before := runCLI(t, dir, "list", "--project", "Garden"); !strings.HasPrefix(before.stdout, "Garden  [subsection]\n") {
		t.Fatalf("the plain list before it is placed: %q", before.stdout)
	}
	if placed := runCLI(t, dir, "project", "place", "Garden", "--area", "Household"); placed.status != 0 {
		t.Fatalf("project place --area: exit %d %q", placed.status, placed.stderr)
	}
	if after := runCLI(t, dir, "list", "--project", "Garden"); !strings.HasPrefix(after.stdout, "Garden  [project]\n") {
		t.Errorf("the list after it is placed: %q", after.stdout)
	}
	assertIDs(t, listIDs(t, dir, "--project", "Garden", "--all"), []string{"e1000081", "e1000082", "e1000107"}, "the placed list")

	// A sweep records the area project as the origin of what it finished.
	if swept := runCLI(t, dir, "archive"); swept.status != 0 {
		t.Fatalf("archive: exit %d %q", swept.status, swept.stderr)
	}
	assertIDs(t, listIDs(t, dir, "--project", "Kitchen refit", "--done"), []string{}, "after the sweep")
	assertIDs(t, listIDs(t, dir, "--project", "Kitchen refit", "--archived"),
		[]string{"e1000120", "e1000121", "e1000093"}, "archived after the sweep")

	// Moved back under Projects, the project takes its tasks with it, live and
	// archived: the area no longer lists them and the Projects heading does.
	moved := copyFixtureStore(t, "project-listing")
	if placed := runCLI(t, moved, "project", "place", "Kitchen refit", "--no-area"); placed.status != 0 {
		t.Fatalf("project place --no-area: exit %d %q", placed.status, placed.stderr)
	}
	assertIDs(t, listIDs(t, moved, "--project", "Household", "--all"),
		[]string{"e1000071", "e1000081", "e1000082", "e1000107", "e1000131"}, "the area the project left")
	assertIDs(t, listIDs(t, moved, "--project", "Kitchen refit", "--all"),
		[]string{"e1000091", "e1000092", "e1000093", "e1000095", "e1000120", "e1000121"}, "the project where it is now")
	assertIDs(t, listIDs(t, moved, "--project", "Projects", "/tile"), []string{"e1000095"}, "the Projects heading it joined")
	assertIDs(t, listIDs(t, moved, "--project", "Projects", "--archived", "/cupboards"), []string{"e1000120"},
		"the Projects heading's archive")
	if labelled := runCLI(t, moved, "list", "--project", "Kitchen refit"); !strings.HasPrefix(labelled.stdout, "Kitchen refit  [project]\n") {
		t.Errorf("the project under Projects: %q", labelled.stdout)
	}

	// Archived whole, the project is no longer a live section and cannot be
	// named; everything that was in it is still what was swept out of its area.
	whole := copyFixtureStore(t, "project-listing")
	if archived := runCLI(t, whole, "project", "archive", "Kitchen refit", "--force"); archived.status != 0 {
		t.Fatalf("project archive --force: exit %d %q", archived.status, archived.stderr)
	}
	if gone := runCLI(t, whole, "list", "--project", "Kitchen refit", "--archived"); gone.status != 2 {
		t.Errorf("an archived project still resolves: exit %d %q", gone.status, gone.stdout)
	}
	assertIDs(t, listIDs(t, whole, "--project", "Household", "--archived"),
		[]string{"e1000107", "e1000120", "e1000121", "e1000131", "e1000091", "e1000092", "e1000093", "e1000095"},
		"the area after its project was archived whole")
	assertIDs(t, listIDs(t, whole, "--project", "Household"), []string{"e1000071", "e1000081"}, "the area's live tasks")
}

// The human form opens with the section the ref resolved to, because a ref can
// be a fragment of a title, and is otherwise the ordinary state-grouped list.
func TestListProjectPrintsTheSectionThenTheUsualGroups(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	open := runCLI(t, dir, "list", "--project", "relaunch")
	want := "Website relaunch  [project]\n" +
		"\n" +
		"TODO\n" +
		"  [B] Draft the about page  @computer\n" +
		"  Migrate the old posts\n" +
		"  Write the first post\n" +
		"\n" +
		"NEXT\n" +
		"  [A] Choose the hosting plan  @computer\n" +
		"  Export the old posts  @computer\n" +
		"\n" +
		"WAITING\n" +
		"  Logo files from the designer  @email\n" +
		"\n" +
		"2 more open, not available now (--unavailable)\n"
	if open.status != 0 || open.stdout != want || open.stderr != "" {
		t.Fatalf("list --project relaunch: exit %d, stderr %q\n%s", open.status, open.stderr, open.stdout)
	}

	done := runCLI(t, dir, "list", "--project", "relaunch", "--done")
	want = "Website relaunch  [project]\n" +
		"\n" +
		"DONE\n" +
		"  Register the domain\n" +
		"  List the posts worth keeping\n" +
		"  Outline the home page\n" +
		"\n" +
		"CANCELLED\n" +
		"  Add a guestbook\n" +
		"\n"
	if done.status != 0 || done.stdout != want {
		t.Fatalf("list --project relaunch --done: exit %d\n%s", done.status, done.stdout)
	}

	// Swept work is labelled where it sits beside live work.
	all := runCLI(t, dir, "list", "--project", "Household", "--all")
	if !strings.Contains(all.stdout, "Household  [area]\n") ||
		!strings.Contains(all.stdout, "  Fix the fence latch  (archived)\n") {
		t.Fatalf("list --project Household --all:\n%s", all.stdout)
	}

	// The flat scopes keep their own layout under the same first line.
	rejected := runCLI(t, dir, "list", "--project", "relaunch", "--rejected")
	want = "Website relaunch  [project]\n" +
		"\n" +
		"  2026-07-10  Add a guestbook\n" +
		"  2026-07-09  Add a visitor counter  (archived)\n" +
		"\n" +
		"restore one with: tasks unreject \"<ref>\"\n"
	if rejected.stdout != want {
		t.Fatalf("list --project relaunch --rejected:\n%s", rejected.stdout)
	}

	// A project that resolved but holds nothing in the scope says so by name:
	// "nothing here" and "no such project" are different answers.
	empty := runCLI(t, dir, "list", "--project", "Office move")
	if empty.status != 0 || empty.stdout != "No matching tasks in \"Office move\".\n" {
		t.Fatalf("empty project listing: exit %d %q", empty.status, empty.stdout)
	}
	if plain := runCLI(t, dir, "list", "/nothing-matches-this"); plain.stdout != "No matching tasks.\n" {
		t.Fatalf("unlimited empty listing = %q", plain.stdout)
	}
}

// The ref is a project ref: the forms `project show <ref>` takes, resolving to
// the same section.
func TestListProjectResolvesTheRefLikeAProjectVerb(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	open := []string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}
	for _, ref := range []string{
		"e1000020", "E1000020", "L5", "l5", "Website relaunch", "website RELAUNCH", "relaunch", " relaunch ",
	} {
		assertIDs(t, listIDs(t, dir, "--project", ref), open, "ref "+ref)
		shown := runCLI(t, dir, "project", "show", ref, "--json")
		if shown.status != 0 || !strings.Contains(shown.stdout, `"id":"e1000020"`) {
			t.Errorf("project show %q resolved elsewhere: %d %s", ref, shown.status, shown.stdout)
		}
	}

	// The Inbox and the Projects heading are sections too, and a read can name
	// them: "Projects" is the work of every project filed under the heading,
	// not a longer title that happens to contain the word. A project inside an
	// area is under its area, so it is not here.
	assertIDs(t, listIDs(t, dir, "--project", "Projects"),
		[]string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041", "e1000051", "e1000053", "e1000054"}, "Projects")
	assertIDs(t, listIDs(t, dir, "--project", "Inbox"), []string{"e1000002"}, "Inbox")
	if labelled := runCLI(t, dir, "list", "--project", "Projects"); !strings.HasPrefix(labelled.stdout, "Projects  [projects_root]\n") {
		t.Errorf("Projects heading label: %q", labelled.stdout)
	}

	// A reserved GTD list is a top-level section too, and the listing says
	// which kind of section it resolved to.
	gtd := copyFixtureStore(t, "small-gtd")
	assertIDs(t, listIDs(t, gtd, "--project", "Next Actions"), []string{"1a2b3c04", "1a2b3c05", "1a2b3c06"}, "a GTD list")
	if labelled := runCLI(t, gtd, "list", "--project", "next"); !strings.HasPrefix(labelled.stdout, "Next Actions  [list]\n") {
		t.Errorf("GTD list label: %q", labelled.stdout)
	}
	if labelled := runCLI(t, dir, "list", "--project", "Household"); !strings.HasPrefix(labelled.stdout, "Household  [area]\n") {
		t.Errorf("area label: %q", labelled.stdout)
	}
	if labelled := runCLI(t, dir, "list", "--project", "Inbox"); !strings.HasPrefix(labelled.stdout, "Inbox  [inbox]\n") {
		t.Errorf("Inbox label: %q", labelled.stdout)
	}

	// The headings answer to their line or their whole title only, so a
	// fragment names the same project here as it does for `project show`.
	boxed := copyFixtureStore(t, "project-listing")
	if created := runCLI(t, boxed, "project", "create", "Box redesign"); created.status != 0 {
		t.Fatalf("project create = %d %q", created.status, created.stderr)
	}
	shownBox := runCLI(t, boxed, "project", "show", "box", "--json")
	listedBox := runCLI(t, boxed, "list", "--project", "box")
	if shownBox.status != 0 || listedBox.status != 0 || listedBox.stdout != "No matching tasks in \"Box redesign\".\n" {
		t.Errorf("ref box: project show %d, list %d %q %q", shownBox.status, listedBox.status, listedBox.stdout, listedBox.stderr)
	}
	for _, ref := range []string{"Inbox", "inbox", "L2"} {
		if listed := runCLI(t, boxed, "list", "--project", ref); !strings.HasPrefix(listed.stdout, "Inbox  [inbox]\n") {
			t.Errorf("ref %s: %d %q %q", ref, listed.status, listed.stdout, listed.stderr)
		}
	}
	// A list inside a project is reachable by its exact id, the id the HTTP
	// `project` parameter takes, and lists its own subtree.
	assertIDs(t, listIDs(t, dir, "--project", "e1000030"), []string{"e1000031", "e1000041"}, "subsection id")
	assertIDs(t, listIDs(t, dir, "--project", "E1000030", "--all"),
		[]string{"e1000031", "e1000032", "e1000041", "e1000112", "e1000103", "e1000113"}, "subsection id --all")
	if labelled := runCLI(t, dir, "list", "--project", "e1000030"); !strings.HasPrefix(labelled.stdout, "Content  [subsection]\n") {
		t.Errorf("subsection label: %q", labelled.stdout)
	}
}

// A subsection (a plain list inside an area, or a list nested inside a project
// or another list) has no project verb, so its title is the only name most
// readers have for it: it is what a row's `project` member carries and what
// `capture --project` files under. When no project matches the ref, a
// subsection is found by its line, its exact title, then a fragment of it.
func TestListProjectFallsBackToASubsection(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	content := []string{"e1000031", "e1000041"}
	for _, ref := range []string{"Content", "content", " CONTENT ", "conten", "L16", "l16"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), content, "subsection ref "+ref)
		if labelled := runCLI(t, dir, "list", "--project", ref); !strings.HasPrefix(labelled.stdout, "Content  [subsection]\n") {
			t.Errorf("subsection ref %q label: %q", ref, labelled.stdout)
		}
		// No project verb takes a subsection, before or after.
		if shown := runCLI(t, dir, "project", "show", ref); shown.status != 2 {
			t.Errorf("project show %q: exit %d", ref, shown.status)
		}
	}
	// A list inside a list, a plain list inside an area, and a list inside a
	// project that itself sits in an area.
	assertIDs(t, listIDs(t, dir, "--project", "blo"), []string{"e1000041"}, "nested list by fragment")
	assertIDs(t, listIDs(t, dir, "--project", "Garden", "--all"), []string{"e1000081", "e1000082", "e1000107"}, "a plain list in an area")
	assertIDs(t, listIDs(t, dir, "--project", "Contractors", "--all"), []string{"e1000095", "e1000121"}, "a list in an area's project")
	if labelled := runCLI(t, dir, "list", "--project", "Garden"); !strings.HasPrefix(labelled.stdout, "Garden  [subsection]\n") {
		t.Errorf("a plain list in an area is labelled %q", labelled.stdout)
	}

	// And the title a row reports as its `project` lists the row.
	var rows []map[string]any
	if err := json.Unmarshal([]byte(runCLI(t, dir, "list", "--project", "relaunch", "@computer", "-B", "--json").stdout), &rows); err != nil ||
		len(rows) != 1 || rows[0]["project"] != "Content" {
		t.Fatalf("the row in the list: %v %v", rows, err)
	}
	assertIDs(t, listIDs(t, dir, "--project", rows[0]["project"].(string), "@computer", "-B"), []string{"e1000031"},
		"listing by a row's project member")

	// A fragment two subsections share, and no project has, refuses, saying
	// where each one sits.
	ambiguous := runCLI(t, dir, "list", "--project", "cont")
	wantStderr := "ambiguous: cont — matches 2 subsections:\n" +
		"  L16: Content (in Website relaunch)\n" +
		"  L38: Contractors (in Kitchen refit)\n"
	if ambiguous.status != 2 || ambiguous.stdout != "" || ambiguous.stderr != wantStderr {
		t.Fatalf("ambiguous subsection: exit %d, stdout %q, stderr %q", ambiguous.status, ambiguous.stdout, ambiguous.stderr)
	}
	document := decodeObject(t, runCLI(t, dir, "list", "--project", "cont", "--done", "--json").stdout)
	candidates, _ := document["candidates"].([]any)
	if document["error"] != "ambiguous" || document["action"] != "list" || len(candidates) != 2 {
		t.Fatalf("ambiguous subsection --json = %v", document)
	}
	for index, want := range []string{"e1000030", "e1000094"} {
		candidate := candidates[index].(map[string]any)
		if candidate["id"] != want || candidate["kind"] != "subsection" {
			t.Errorf("candidate %d = %v", index, candidate)
		}
	}
	// A fragment a project has too goes to the project: "en" is in "Content"
	// and "Garden", and it is in "Kitchen refit", the only project with it.
	if labelled := runCLI(t, dir, "list", "--project", "en"); !strings.HasPrefix(labelled.stdout, "Kitchen refit  [project]\n") {
		t.Errorf("a fragment one project and two subsections share: %q", labelled.stdout)
	}
	// A line that holds a task, or nothing, names no section.
	for _, ref := range []string{"L3", "L999"} {
		missing := runCLI(t, dir, "list", "--project", ref)
		if missing.status != 2 || missing.stderr != "no section on line "+ref[1:]+"\n" {
			t.Errorf("line ref %q: exit %d, stderr %q", ref, missing.status, missing.stderr)
		}
	}

	// The title `capture --project` files under is the title that lists it.
	if filed := runCLI(t, dir, "capture", "Water the tomatoes", "--project", "Garden"); filed.status != 0 {
		t.Fatalf("capture --project Garden: exit %d %q", filed.status, filed.stderr)
	}
	listed := runCLI(t, dir, "list", "--project", "Garden")
	if listed.status != 0 || !strings.Contains(listed.stdout, "Water the tomatoes") {
		t.Errorf("list --project Garden after the capture: exit %d\n%s", listed.status, listed.stdout)
	}
}

// Projects are matched ahead of subsections, always: a ref that resolves for
// `project show` names the same section here, whatever lists exist inside
// projects and areas.
func TestListProjectPrefersAProjectToASubsection(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Garden shed"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"NEXT","title":"Measure the slab"}
{"type":"section","id":"aaaa0004","parent":"aaaa0002","title":"Notes"}
{"type":"task","id":"aaaa0005","parent":"aaaa0004","state":"TODO","title":"Photograph the old roof"}
{"type":"section","id":"aaaa0006","parent":"aaaa0001","title":"Spring planting"}
{"type":"section","id":"aaaa0007","parent":"aaaa0006","title":"Notes"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"TODO","title":"Sketch the beds"}
{"type":"section","id":"aaaa0009","title":"Home"}
{"type":"section","id":"aaaa000a","parent":"aaaa0009","title":"Garden"}
{"type":"task","id":"aaaa000b","parent":"aaaa000a","state":"NEXT","title":"Order the seeds"}
`)
	// "garden" is the whole title of a plain list inside an area and only a
	// fragment of a project's. The project wins, as it does for the project
	// verbs.
	for _, ref := range []string{"garden", "Garden", "gard"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), []string{"aaaa0003", "aaaa0005"}, "ref "+ref)
		if labelled := runCLI(t, dir, "list", "--project", ref); !strings.HasPrefix(labelled.stdout, "Garden shed  [project]\n") {
			t.Errorf("ref %q label: %q", ref, labelled.stdout)
		}
		if shown := runCLI(t, dir, "project", "show", ref, "--json"); !strings.Contains(shown.stdout, `"id":"aaaa0002"`) {
			t.Errorf("project show %q resolved elsewhere: %s", ref, shown.stdout)
		}
	}
	// The plain list keeps its id and its line.
	for _, ref := range []string{"aaaa000a", "L11"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), []string{"aaaa000b"}, "subsection ref "+ref)
	}

	// Two lists with one title, which the title namespace allows because
	// neither is a project: the refusal tells them apart by where they sit,
	// and either is still reachable by its line.
	same := runCLI(t, dir, "list", "--project", "Notes")
	wantStderr := "ambiguous: Notes — matches 2 subsections:\n" +
		"  L5: Notes (in Garden shed)\n" +
		"  L8: Notes (in Spring planting)\n"
	if same.status != 2 || same.stdout != "" || same.stderr != wantStderr {
		t.Fatalf("two lists with one title: exit %d, stdout %q, stderr %q", same.status, same.stdout, same.stderr)
	}
	assertIDs(t, listIDs(t, dir, "--project", "L8"), []string{"aaaa0008"}, "the second Notes by line")

	// An ambiguous PROJECT fragment refuses among the projects; it does not
	// fall through to a subsection that happens to match.
	among := runCLI(t, dir, "list", "--project", "n")
	if among.status != 2 || !strings.HasPrefix(among.stderr, "ambiguous: n — matches ") ||
		!strings.Contains(among.stderr, " projects:\n") || strings.Contains(among.stderr, "Notes") {
		t.Fatalf("ambiguous project fragment: exit %d, stderr %q", among.status, among.stderr)
	}

	// Marking the plain list as a project moves it into the set that answers
	// first. "Garden" is then the exact title of a project, which beats the
	// fragment of "Garden shed" here and for the project verbs alike, and the
	// shorter fragment both projects share is ambiguous among projects.
	if placed := runCLI(t, dir, "project", "place", "aaaa000a", "--area", "Home"); placed.status != 0 {
		t.Fatalf("project place: exit %d %q", placed.status, placed.stderr)
	}
	for _, ref := range []string{"garden", "Garden", "aaaa000a"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), []string{"aaaa000b"}, "after the list became a project, ref "+ref)
		if labelled := runCLI(t, dir, "list", "--project", ref); !strings.HasPrefix(labelled.stdout, "Garden  [project]\n") {
			t.Errorf("after the list became a project, ref %q label: %q", ref, labelled.stdout)
		}
		if shown := runCLI(t, dir, "project", "show", ref, "--json"); !strings.Contains(shown.stdout, `"id":"aaaa000a"`) {
			t.Errorf("project show %q resolved elsewhere: %s", ref, shown.stdout)
		}
	}
	assertIDs(t, listIDs(t, dir, "--project", "Garden shed"), []string{"aaaa0003", "aaaa0005"}, "the project under Projects")
	shared := runCLI(t, dir, "list", "--project", "gard")
	verb := runCLI(t, dir, "project", "show", "gard")
	if shared.status != 2 || !strings.HasPrefix(shared.stderr, "ambiguous: gard — matches 2 projects:\n") ||
		!strings.Contains(shared.stderr, ": Garden\n") || !strings.Contains(shared.stderr, ": Garden shed\n") ||
		verb.status != shared.status || verb.stderr != shared.stderr {
		t.Fatalf("a fragment two projects share: exit %d, stderr %q; project show: exit %d, stderr %q",
			shared.status, shared.stderr, verb.status, verb.stderr)
	}
}

// Projects, wherever they live, and areas share one title namespace, so the
// tools refuse to make two of one name. A file written before that rule, or by
// hand, can still hold them. A ref that is their title is then ambiguous here
// exactly as it is for a project verb: both are candidates, each a project,
// and either is reachable by its line or its id.
func TestListProjectNamesOneOfTwoProjectsThatShareATitle(t *testing.T) {
	const store = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Garden"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"NEXT","title":"Measure the slab"}
{"type":"section","id":"aaaa0004","title":"Home"}
`
	// The writers keep the namespace: a second "Garden" is refused wherever
	// it would live, and so is a project named like the area.
	clean := seedStore(t, store)
	for _, args := range [][]string{
		{"project", "create", "Garden", "--in-area", "Home"},
		{"project", "create", "garden"},
		{"project", "create", "Home", "--in-area", "Home"},
	} {
		if refused := runCLI(t, clean, args...); refused.status == 0 {
			t.Errorf("%v made a second section of one title: %q", args, refused.stdout)
		}
	}
	assertIDs(t, listIDs(t, clean, "--project", "Garden"), []string{"aaaa0003"}, "one project of the title")

	dir := seedStore(t, store+`{"type":"section","id":"aaaa0005","parent":"aaaa0004","role":"project","title":"Garden"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"NEXT","title":"Order the seeds"}
`)
	if checked := runCLI(t, dir, "check"); checked.status != 0 {
		t.Fatalf("two projects of one title are still a readable store: exit %d %q", checked.status, checked.stdout)
	}
	same := runCLI(t, dir, "list", "--project", "Garden")
	wantStderr := "ambiguous: Garden — matches 2 projects:\n  L3: Garden\n  L6: Garden\n"
	if same.status != 2 || same.stdout != "" || same.stderr != wantStderr {
		t.Fatalf("two projects with one title: exit %d, stdout %q, stderr %q", same.status, same.stdout, same.stderr)
	}
	if verb := runCLI(t, dir, "project", "show", "Garden"); verb.status != 2 || verb.stderr != wantStderr {
		t.Fatalf("project show refuses differently: exit %d, stderr %q", verb.status, verb.stderr)
	}
	document := decodeObject(t, runCLI(t, dir, "list", "--project", "Garden", "--json").stdout)
	candidates, _ := document["candidates"].([]any)
	if document["error"] != "ambiguous" || len(candidates) != 2 {
		t.Fatalf("two projects with one title --json = %v", document)
	}
	for index, want := range []string{"aaaa0002", "aaaa0005"} {
		candidate := candidates[index].(map[string]any)
		if candidate["id"] != want || candidate["kind"] != "project" {
			t.Errorf("candidate %d = %v", index, candidate)
		}
	}
	for ref, want := range map[string]string{"L3": "aaaa0003", "aaaa0002": "aaaa0003", "L6": "aaaa0006", "aaaa0005": "aaaa0006"} {
		assertIDs(t, listIDs(t, dir, "--project", ref), []string{want}, "ref "+ref)
	}
	// The area holds the project that shares the title, and lists its task.
	assertIDs(t, listIDs(t, dir, "--project", "Home"), []string{"aaaa0006"}, "the area")
}

// The refusal's candidates use the words the listing prints, so the kind a
// caller reads there is the kind it will see after narrowing the ref. They are
// the classifier's words, the ones `GET /sections` publishes: a project inside
// an area is a `project` like one under the Projects heading, and a plain list
// is a `subsection` wherever it sits.
func TestListProjectRefusalKindsMatchTheListing(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	kinds := map[string]string{}
	// Three fragments, which between them match every kind a fragment can
	// reach. The Inbox and the Projects heading answer to their exact title
	// only, so a fragment never offers them; their listings are checked below.
	for _, ref := range []string{"o", "i", "cont"} {
		document := decodeObject(t, runCLI(t, dir, "list", "--project", ref, "--json").stdout)
		if document["error"] != "ambiguous" {
			t.Fatalf("--project %s --json = %v", ref, document)
		}
		for _, entry := range document["candidates"].([]any) {
			candidate := entry.(map[string]any)
			kinds[candidate["title"].(string)], _ = candidate["kind"].(string)
		}
	}
	for title, want := range map[string]string{
		"Office move": "project", "Kitchen refit": "project", "Household": "area", "Inbox": "inbox",
		"Projects": "projects_root", "Content": "subsection", "Contractors": "subsection",
	} {
		if _, offered := kinds[title]; want == "inbox" || want == "projects_root" {
			if offered {
				t.Errorf("a fragment offered the heading %q", title)
			}
		} else if kinds[title] != want {
			t.Errorf("candidate %q kind = %q, want %q", title, kinds[title], want)
		}
		listed := runCLI(t, dir, "list", "--project", title, "--all")
		if !strings.HasPrefix(listed.stdout, title+"  ["+want+"]\n") {
			t.Errorf("listing %q opens %q", title, strings.SplitN(listed.stdout, "\n", 2)[0])
		}
	}
}

// The default scope is open AND available now, so the default listing of a
// project is not all of its open work. The listing says how many it left out
// and which flag lists them; under --json that sentence goes to stderr.
func TestListProjectSaysWhatAvailabilityHid(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	const note = "2 more open, not available now (--unavailable)\n"

	available := listIDs(t, dir, "--project", "Website relaunch")
	unavailable := listIDs(t, dir, "--project", "Website relaunch", "--unavailable")
	assertIDs(t, unavailable, []string{"e1000022", "e1000023"}, "--unavailable")
	// Together they are every open task in the project: one more than the
	// rollup counts, which leaves out the held task but keeps the future one.
	shown := decodeObject(t, runCLI(t, dir, "project", "show", "Website relaunch", "--json").stdout)
	if len(available)+len(unavailable) != 8 || shown["open_count"] != float64(7) || shown["held_count"] != float64(1) {
		t.Fatalf("%d available + %d unavailable, rollup %v open %v held",
			len(available), len(unavailable), shown["open_count"], shown["held_count"])
	}

	human := runCLI(t, dir, "list", "--project", "Website relaunch")
	if !strings.HasSuffix(human.stdout, "\n\n"+note) || human.stderr != "" {
		t.Errorf("human listing: stderr %q\n%s", human.stderr, human.stdout)
	}
	structured := runCLI(t, dir, "list", "--project", "Website relaunch", "--json")
	if structured.stderr != note || strings.Contains(structured.stdout, "not available") {
		t.Errorf("--json: stderr %q", structured.stderr)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(structured.stdout), &rows); err != nil || len(rows) != 6 {
		t.Errorf("--json stdout is not the six rows: %v\n%s", err, structured.stdout)
	}

	// The count follows the other filters, and a flat listing keeps a blank
	// line between its rows and the note.
	if filtered := runCLI(t, dir, "list", "--project", "Website relaunch", "/theme"); filtered.stdout !=
		"No matching tasks in \"Website relaunch\".\n1 open, not available now (--unavailable)\n" {
		t.Errorf("filtered to a held task:\n%s", filtered.stdout)
	}
	if computer := runCLI(t, dir, "list", "--project", "Website relaunch", "@computer"); strings.Contains(computer.stdout, "not available") {
		t.Errorf("nothing @computer is hidden:\n%s", computer.stdout)
	}

	// Nothing is said where nothing is hidden: the scopes that do not filter
	// by availability, the flag that lists the hidden ones, a project with
	// none, and the unlimited listing, whose output this feature leaves alone.
	for _, args := range [][]string{
		{"--project", "Website relaunch", "--unavailable"},
		{"--project", "Website relaunch", "--someday"},
		{"--project", "Website relaunch", "--done"},
		{"--project", "Website relaunch", "--all"},
		{"--project", "Website relaunch", "--proposed"},
		{"--project", "Website analytics"},
		{"--project", "Office move"},
		{},
	} {
		for _, form := range [][]string{nil, {"--json"}} {
			result := runCLI(t, dir, append(append([]string{"list"}, args...), form...)...)
			if result.status != 0 || strings.Contains(result.stdout+result.stderr, "not available now") {
				t.Errorf("list %v %v: exit %d, stdout %q, stderr %q", args, form, result.status, result.stdout, result.stderr)
			}
		}
	}

	// An area lists the tasks of the projects inside it, so its count covers
	// them. The one task behind a start date is the area project's, and it is
	// the same task whether the project or its area is named; the plain list
	// beside the project holds none.
	for _, ref := range []string{"Kitchen refit", "Household"} {
		listed := runCLI(t, dir, "list", "--project", ref)
		if !strings.HasSuffix(listed.stdout, "\n\n1 more open, not available now (--unavailable)\n") {
			t.Errorf("list --project %s:\n%s", ref, listed.stdout)
		}
		assertIDs(t, listIDs(t, dir, "--project", ref, "--unavailable"), []string{"e1000092"}, ref+" --unavailable")
	}
	if garden := runCLI(t, dir, "list", "--project", "Garden"); strings.Contains(garden.stdout, "not available") {
		t.Errorf("nothing in the plain list is hidden:\n%s", garden.stdout)
	}

	// A delegated task behind a start date is hidden from `--delegated` too.
	held := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Site"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"WAITING","title":"Copy from the writer","delegation":{"kind":"human","status":"delegated","assignee":"sam.rivera@example.com","at":"2026-07-06T09:30:00Z"}}
{"type":"task","id":"aaaa0004","parent":"aaaa0002","state":"WAITING","title":"Photos from the studio","scheduled":"2099-01-01","delegation":{"kind":"human","status":"delegated","assignee":"sam.rivera@example.com","at":"2026-07-06T09:30:00Z"}}
`)
	flat := runCLI(t, held, "list", "--project", "Site", "--delegated")
	if !strings.HasPrefix(flat.stdout, "Site  [project]\n\n") ||
		!strings.HasSuffix(flat.stdout, "Copy from the writer\n\n1 more open, not available now (--unavailable)\n") {
		t.Errorf("flat delegated listing:\n%s", flat.stdout)
	}
}

// stripArchiveOrigins rewrites a copied archive into the shape every sweep
// before v1.20.0 wrote: detached roots that carry `archived` and nothing about
// where they came from.
func stripArchiveOrigins(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "archive.jsonl")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stripped := regexp.MustCompile(`,"archived_parent":"[^"]*"`).ReplaceAll(content, nil)
	if string(stripped) == string(content) {
		t.Fatal("the archive had no origins to strip")
	}
	if err := os.WriteFile(path, stripped, 0o644); err != nil {
		t.Fatal(err)
	}
}

// An archive written before v1.20.0 records no origin, so none of its tasks
// can be placed in a project, an area or a list. That must not look like a
// section that archived nothing: both forms say how many archived tasks they
// could not place.
func TestListProjectCountsArchivedTasksItCannotPlace(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	stripArchiveOrigins(t, dir)
	if checked := runCLI(t, dir, "check", "--all-files"); checked.status != 0 {
		t.Fatalf("the stripped archive is still a valid store: exit %d %q", checked.status, checked.stdout)
	}
	const all = "note: 15 archived tasks cannot be placed and are not listed here: they were archived before v1.20.0, or what they were filed under was deleted\n"
	const one = "note: 1 archived task cannot be placed and is not listed here: it was archived before v1.20.0, or what it was filed under was deleted\n"

	human := runCLI(t, dir, "list", "--project", "Website relaunch", "--archived")
	if human.status != 0 || human.stdout != "No matching tasks in \"Website relaunch\".\n" || human.stderr != all {
		t.Errorf("--archived: exit %d, stdout %q, stderr %q", human.status, human.stdout, human.stderr)
	}
	structured := runCLI(t, dir, "list", "--project", "Website relaunch", "--archived", "--json")
	if structured.status != 0 || strings.TrimSpace(structured.stdout) != "[]" || structured.stderr != all {
		t.Errorf("--archived --json: exit %d, stdout %q, stderr %q", structured.status, structured.stdout, structured.stderr)
	}
	// `--all` still lists the live half, and says the archive half is missing.
	everything := runCLI(t, dir, "list", "--project", "Website relaunch", "--all", "--json")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(everything.stdout), &rows); err != nil || len(rows) != 13 || everything.stderr != all {
		t.Errorf("--all --json: %d rows (%v), stderr %q", len(rows), err, everything.stderr)
	}
	// Nothing says a task came from the area, or from the project inside it,
	// so naming either reports the same tasks as unplaced.
	if area := runCLI(t, dir, "list", "--project", "Household", "--archived"); area.status != 0 ||
		area.stdout != "No matching tasks in \"Household\".\n" || area.stderr != all {
		t.Errorf("an area --archived: exit %d, stdout %q, stderr %q", area.status, area.stdout, area.stderr)
	}
	inArea := runCLI(t, dir, "list", "--project", "Kitchen refit", "--all", "--json")
	if err := json.Unmarshal([]byte(inArea.stdout), &rows); err != nil || len(rows) != 4 || inArea.stderr != all {
		t.Errorf("a project inside an area --all --json: %d rows (%v), stderr %q", len(rows), err, inArea.stderr)
	}
	// The count is of tasks the rest of the request selects.
	if narrowed := runCLI(t, dir, "list", "--project", "Website relaunch", "--archived", "/registrars"); narrowed.stderr != one {
		t.Errorf("--archived /registrars: stderr %q", narrowed.stderr)
	}
	if declined := runCLI(t, dir, "list", "--project", "Website relaunch", "--rejected"); declined.stderr != one ||
		!strings.Contains(declined.stdout, "Add a guestbook") {
		t.Errorf("--rejected: stderr %q\n%s", declined.stderr, declined.stdout)
	}
	// Scopes that do not read the archive have nothing to place, and the
	// unlimited listing places nothing.
	for _, args := range [][]string{
		{"--project", "Website relaunch"},
		{"--project", "Website relaunch", "--done"},
		{"--project", "Website relaunch", "--proposed"},
		{"--archived"},
		{"--all"},
	} {
		if result := runCLI(t, dir, append([]string{"list"}, args...)...); result.status != 0 || strings.Contains(result.stderr, "archived task") {
			t.Errorf("list %v: exit %d, stderr %q", args, result.status, result.stderr)
		}
	}

	// The older layout, where swept tasks sit under an archive section that
	// itself records nothing, counts the same way.
	sectioned := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Site"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"NEXT","title":"Draft the page"}
`)
	archive := `{"type":"meta","version":2}
{"type":"section","id":"bbbb0001","title":"Archive"}
{"type":"task","id":"bbbb0002","parent":"bbbb0001","state":"DONE","title":"Choose the fonts","closed":"2026-05-01"}
{"type":"task","id":"bbbb0003","parent":"bbbb0001","state":"DONE","title":"Pick the colours","closed":"2026-05-02"}
`
	if err := os.WriteFile(filepath.Join(sectioned, "archive.jsonl"), []byte(archive), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := runCLI(t, sectioned, "list", "--project", "Site", "--all"); !strings.Contains(result.stdout, "Draft the page") ||
		result.stderr != "note: 2 archived tasks cannot be placed and are not listed here: they were archived before v1.20.0, or what they were filed under was deleted\n" {
		t.Errorf("an archive section with no origin: stderr %q\n%s", result.stderr, result.stdout)
	}

	// The fixture as shipped has exactly one such root beside the ones that
	// record where they came from, and a root swept from the top level is
	// not one of them: it is known to belong to no section. The area and the
	// project inside it list what was swept out of them and report that one.
	shipped := copyFixtureStore(t, "project-listing")
	if result := runCLI(t, shipped, "list", "--project", "Website relaunch", "--archived"); result.stderr != one ||
		!strings.Contains(result.stdout, "Sketch the sitemap  (archived)") {
		t.Errorf("the shipped fixture: stderr %q\n%s", result.stderr, result.stdout)
	}
	for ref, swept := range map[string]string{
		"Household": "Buy the paint  (archived)", "Kitchen refit": "Clear out the old cupboards  (archived)",
	} {
		if result := runCLI(t, shipped, "list", "--project", ref, "--archived"); result.stderr != one ||
			!strings.Contains(result.stdout, swept) {
			t.Errorf("the shipped fixture, --project %s: stderr %q\n%s", ref, result.stderr, result.stdout)
		}
	}
}

// An archived task whose former parent was deleted after the sweep records an
// origin that no longer names anything, so it is as unplaceable as a task
// archived before origins were recorded, and the listing says so instead of
// dropping it.
func TestListProjectCountsArchivedTasksWhoseParentWasDeleted(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	before := runCLI(t, dir, "list", "--project", "relaunch", "--archived", "/broken links")
	if before.status != 0 || !strings.Contains(before.stdout, "Count the broken links  (archived)") || before.stderr != "" {
		t.Fatalf("before the delete: exit %d, stderr %q\n%s", before.status, before.stderr, before.stdout)
	}
	if deleted := runCLI(t, dir, "delete", "e1000028", "--cascade", "--include-done"); deleted.status != 0 {
		t.Fatalf("delete = %d %q", deleted.status, deleted.stderr)
	}
	const one = "note: 1 archived task cannot be placed and is not listed here: it was archived before v1.20.0, or what it was filed under was deleted\n"
	after := runCLI(t, dir, "list", "--project", "relaunch", "--archived", "/broken links")
	if after.status != 0 || strings.Contains(after.stdout, "Count the broken links") || after.stderr != one {
		t.Errorf("after the delete: exit %d, stderr %q\n%s", after.status, after.stderr, after.stdout)
	}
	if structured := runCLI(t, dir, "list", "--project", "relaunch", "--archived", "/broken links", "--json"); structured.stderr != one {
		t.Errorf("after the delete, --json: stderr %q", structured.stderr)
	}
}

// An archived task is placed by the parent it was swept from, wherever that
// parent is now: moving the parent to another project moves its archived
// children with it.
func TestListProjectPlacesArchivedTasksByWhereTheirParentIsNow(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	// e1000104 was swept from under e1000028, a task still open in the project.
	assertIDs(t, listIDs(t, dir, "--project", "Website analytics", "--archived"), []string{"e1000106"}, "before the move")
	if moved := runCLI(t, dir, "move", "e1000028", "Website analytics"); moved.status != 0 {
		t.Fatalf("move: exit %d %q", moved.status, moved.stderr)
	}
	assertIDs(t, listIDs(t, dir, "--project", "Website analytics", "--archived"), []string{"e1000104", "e1000106"}, "after the move")
	assertIDs(t, listIDs(t, dir, "--project", "Website relaunch", "--archived"),
		[]string{"e1000112", "e1000101", "e1000102", "e1000103", "e1000113", "e1000105"}, "the project it left")
}

// An unknown or ambiguous project refuses exactly as a project verb does: exit
// 2, the candidates on stderr, and under --json the same error object.
func TestListProjectRefusesAnUnknownOrAmbiguousRef(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")

	// The candidates come in the order `projects` lists them, soonest date
	// first, which puts the project with a task scheduled this month ahead.
	ambiguous := runCLI(t, dir, "list", "--project", "website")
	wantStderr := "ambiguous: website — matches 2 projects:\n  L21: Website analytics\n  L5: Website relaunch\n"
	if ambiguous.status != 2 || ambiguous.stdout != "" || ambiguous.stderr != wantStderr {
		t.Fatalf("ambiguous: exit %d, stdout %q, stderr %q", ambiguous.status, ambiguous.stdout, ambiguous.stderr)
	}
	verb := runCLI(t, dir, "project", "show", "website")
	if verb.status != ambiguous.status || verb.stderr != ambiguous.stderr {
		t.Fatalf("project show refuses differently: exit %d, stderr %q", verb.status, verb.stderr)
	}

	structured := runCLI(t, dir, "list", "--project", "website", "--done", "--json")
	document := decodeObject(t, structured.stdout)
	candidates, _ := document["candidates"].([]any)
	named := map[any]bool{}
	for _, candidate := range candidates {
		named[candidate.(map[string]any)["id"]] = true
	}
	if structured.status != 2 || document["error"] != "ambiguous" || document["action"] != "list" ||
		len(candidates) != 2 || !named["e1000020"] || !named["e1000050"] {
		t.Fatalf("ambiguous --json: exit %d %v", structured.status, document)
	}

	for _, ref := range []string{"no such project", "deadbeef", "L3", "L999"} {
		missing := runCLI(t, dir, "list", "--project", ref)
		if missing.status != 2 || missing.stdout != "" || missing.stderr == "" {
			t.Errorf("unknown ref %q: exit %d, stdout %q, stderr %q", ref, missing.status, missing.stdout, missing.stderr)
		}
	}
	missing := decodeObject(t, runCLI(t, dir, "list", "--project", "no such project", "--json").stdout)
	if missing["error"] != "not_found" || missing["action"] != "list" || missing["message"] != "no match: no such project" {
		t.Fatalf("unknown --json = %v", missing)
	}

	// A project that was archived whole is no longer a live section, so its id
	// names nothing here.
	if gone := runCLI(t, dir, "list", "--project", "e1000110", "--archived"); gone.status != 2 {
		t.Errorf("archived project id: exit %d, stdout %q", gone.status, gone.stdout)
	}
}

// A flag the parser cannot read is a usage error (exit 1), never a listing of
// the whole store.
func TestListProjectRefusesAFlagItCannotRead(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	for _, testCase := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "--project"}, "missing value for --project\n"},
		{[]string{"list", "--project", "--done"}, "missing value for --project\n"},
		{[]string{"list", "--done", "--project", ""}, "missing value for --project\n"},
		{[]string{"list", "--project", "relaunch", "--project", "analytics"},
			"--project names one project or area; give it once\n"},
		// The scope rules are unchanged by the flag.
		{[]string{"list", "--project", "relaunch", "--done", "--all"},
			"task lifecycle scopes are mutually exclusive\n"},
		{[]string{"list", "--project", "relaunch", "--done", "--unavailable"},
			"--unavailable is only valid with --open\n"},
		{[]string{"list", "--project", "relaunch", "--bogus"}, "unknown flag: --bogus\n"},
	} {
		result := runCLI(t, dir, testCase.args...)
		if result.status != 1 || result.stdout != "" || result.stderr != testCase.want {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", testCase.args, result.status, result.stdout, result.stderr)
		}
	}
}

// The rows keep the standard shape. `project` is still the nearest section or
// open parent task, so inside a project it tells a task in a list from one
// filed directly; an archived row has none, as on every other listing.
func TestListProjectRowsKeepTheStandardShape(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	result := runCLI(t, dir, "list", "--project", "relaunch", "--all", "--json")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(result.stdout), &rows); err != nil {
		t.Fatalf("parse: %v (%s)", err, result.stdout)
	}
	var plain []map[string]any
	if err := json.Unmarshal([]byte(runCLI(t, dir, "list", "--all", "--json").stdout), &plain); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, row := range plain {
		byID[row["id"].(string)] = row
	}
	projects := map[string]any{}
	for _, row := range rows {
		id := row["id"].(string)
		projects[id] = row["project"]
		// Row for row, the limited listing is a subset of the unlimited one.
		want, _ := json.Marshal(byID[id])
		got, _ := json.Marshal(row)
		if string(got) != string(want) {
			t.Errorf("%s differs from its unlimited row:\n  %s\n  %s", id, got, want)
		}
	}
	for id, want := range map[string]any{
		"e1000021": "Website relaunch",      // filed directly in the project
		"e1000029": "Migrate the old posts", // a subtask names its parent task
		"e1000031": "Content",               // in a list inside the project
		"e1000041": "Blog",                  // in the list inside that one
		"e1000101": nil,                     // archived
	} {
		if projects[id] != want {
			t.Errorf("%s: project = %v, want %v", id, projects[id], want)
		}
	}
}

// A subtree read from a file that fails its check would be computed from
// whatever survived parsing, so the limited listing refuses as `projects` and
// every project verb do. The unlimited listing keeps its forgiving read.
func TestListProjectRefusesAnInvalidStore(t *testing.T) {
	dir := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Site"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Copy"}
{"type":"task","id":"aaaa0004","parent":"aaaa0002","state":"TODO","title":"Still readable"}
{not json}
`)
	for _, ref := range []string{"Site", "aaaa0002", "aaaa0003"} {
		result := runCLI(t, dir, "list", "--project", ref)
		if result.status != 1 || result.stdout != "" || !strings.Contains(result.stderr, "task file is invalid") {
			t.Errorf("ref %q: exit %d, stdout %q, stderr %q", ref, result.status, result.stdout, result.stderr)
		}
	}
	if plain := runCLI(t, dir, "list"); plain.status != 0 || !strings.Contains(plain.stdout, "Still readable") {
		t.Fatalf("unlimited list on the same file: exit %d %q", plain.status, plain.stdout)
	}

	// When the archive is the only file at fault, the refusal names the check
	// that shows it: plain `check` reads the live file alone and says ok.
	archiveOnly := seedStore(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Site"}
{"type":"task","id":"aaaa0004","parent":"aaaa0002","state":"TODO","title":"Still readable"}
`)
	if err := os.WriteFile(filepath.Join(archiveOnly, "archive.jsonl"),
		[]byte("{\"type\":\"meta\",\"version\":2}\n{not json}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if live := runCLI(t, archiveOnly, "check"); live.status != 0 {
		t.Fatalf("check without --all-files: exit %d %q", live.status, live.stdout)
	}
	if both := runCLI(t, archiveOnly, "check", "--all-files"); both.status != 1 {
		t.Fatalf("check --all-files: exit %d %q", both.status, both.stdout)
	}
	for _, form := range [][]string{nil, {"--json"}, {"--done"}} {
		result := runCLI(t, archiveOnly, append([]string{"list", "--project", "Site"}, form...)...)
		if result.status != 1 || result.stdout != "" ||
			result.stderr != "archive file is invalid — run `tasks check --all-files`\n" {
			t.Errorf("list --project Site %v: exit %d, stdout %q, stderr %q", form, result.status, result.stdout, result.stderr)
		}
	}
}

func TestListProjectRefusesAnUnsupportedSchema(t *testing.T) {
	dir := seedStore(t, "{\"type\":\"meta\",\"version\":1}\n"+
		"{\"type\":\"section\",\"id\":\"aaaa0001\",\"title\":\"Site\"}\n")
	result := runCLI(t, dir, "list", "--project", "Site", "--json")
	document := decodeObject(t, result.stdout)
	if result.status != 1 || document["error"] != "unsupported_schema_version" || document["action"] != "list" {
		t.Fatalf("exit %d %v", result.status, document)
	}
}

func TestHelpPublishesListProject(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	human := runCLI(t, dir, "help").stdout
	for _, want := range []string{
		"--project <ref> only the tasks inside one project", "list --project <ref>",
		// The two limits a reader would otherwise find out by being wrong.
		"that are available now (--unavailable", "(archived before v1.20.0, or their parent was",
		"by title or L<line>",
		// An area holds projects, and its listing says so in both places.
		"an area includes the", "An area lists its projects' tasks too",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("human help missing %q", want)
		}
	}
	registry := decodeObject(t, runCLI(t, dir, "help", "--json").stdout)
	usage := ""
	for _, entry := range registry["commands"].([]any) {
		if command := entry.(map[string]any); command["name"] == "list" {
			usage, _ = command["usage"].(string)
		}
	}
	for _, flag := range []string{"--project <ref>", "--done", "--all", "--json", "[--unavailable] [--someday]"} {
		if !strings.Contains(usage, flag) {
			t.Errorf("list usage %q is missing %s", usage, flag)
		}
	}
	// The usage is written as the command behaves: the two availability
	// refinements go together, the two delegation ones do not.
	if both := runCLI(t, dir, "list", "--unavailable", "--someday", "--json"); both.status != 0 {
		t.Errorf("--unavailable --someday: exit %d %q", both.status, both.stderr)
	}
	if neither := runCLI(t, dir, "list", "--delegated", "--agent-ready"); neither.status != 1 {
		t.Errorf("--delegated --agent-ready: exit %d", neither.status)
	}
}

// PARITY. `tasks list --project <ref> <scope>` and
// `GET /api/v1/tasks?project=<id>&scope=<scope>` answer with the same tasks in
// the same order over the same files and the same day. The row shapes differ by
// design (the CLI row carries `line` and `headline`, the HTTP resource carries
// `revision` and `section_id`), so what is compared is what both say: which
// tasks, in which order, what each calls the task's project, and how many
// archived tasks neither could place.
func TestListProjectMatchesTheHTTPRoute(t *testing.T) {
	dir := copyFixtureStore(t, "project-listing")
	org, archive := filepath.Join(dir, "tasks.jsonl"), filepath.Join(dir, "archive.jsonl")
	journalDir := journal.DirFor(org, determinism.Env{"XDG_STATE_HOME": filepath.Join(dir, "state")})
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	newStore := func() *store.Store {
		return store.NewWriter(org, archive, store.Options{JournalDir: journalDir, Now: func() time.Time { return now }})
	}
	context := func() temporal.Context {
		built, err := temporal.NewContext(now, "Etc/UTC", 12)
		if err != nil {
			t.Fatal(err)
		}
		return built
	}
	app, err := application.NewWithStore(newStore, context)
	if err != nil {
		t.Fatal(err)
	}
	server, err := api.New(api.Options{App: app, Read: api.NewStoreReader(newStore, context), TemporalContext: context})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID      string  `json:"id"`
		Source  string  `json:"source"`
		Project *string `json:"project"`
	}
	// Each surface answers with its rows and the number of archived tasks it
	// could not place: `meta.archived_without_origin` over HTTP, the note on
	// stderr from the CLI.
	httpRows := func(query string) ([]row, int) {
		request := httptest.NewRequest("GET", "/api/v1/tasks?"+query, nil)
		request.Host = "127.0.0.1:4747"
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		if recorder.Code != 200 {
			t.Fatalf("GET /tasks?%s = %d %s", query, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Data []row `json:"data"`
			Meta struct {
				Unplaced int `json:"archived_without_origin"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data, envelope.Meta.Unplaced
	}
	unplacedNote := regexp.MustCompile(`(?m)^note: (\d+) archived tasks? cannot be placed`)
	cliRows := func(args ...string) ([]row, int) {
		result := runCLI(t, dir, append(append([]string{"list"}, args...), "--json")...)
		if result.status != 0 {
			t.Fatalf("list %v: exit %d %q", args, result.status, result.stderr)
		}
		var rows []row
		if err := json.Unmarshal([]byte(result.stdout), &rows); err != nil {
			t.Fatal(err)
		}
		unplaced := 0
		if match := unplacedNote.FindStringSubmatch(result.stderr); match != nil {
			unplaced, _ = strconv.Atoi(match[1])
		}
		return rows, unplaced
	}

	for _, pair := range []struct {
		args  []string
		query string
	}{
		{[]string{"--project", "Website relaunch"}, "project=e1000020"},
		{[]string{"--project", "Website relaunch", "--open"}, "project=e1000020&scope=open"},
		{[]string{"--project", "Website relaunch", "--done"}, "project=e1000020&scope=done"},
		{[]string{"--project", "Website relaunch", "--proposed"}, "project=e1000020&scope=proposed"},
		{[]string{"--project", "Website relaunch", "--archived"}, "project=e1000020&scope=archived"},
		{[]string{"--project", "Website relaunch", "--all"}, "project=e1000020&scope=all"},
		{[]string{"--project", "Website relaunch", "--rejected"}, "project=e1000020&scope=rejected"},
		{[]string{"--project", "Website relaunch", "--delegated"}, "project=e1000020&scope=delegated"},
		{[]string{"--project", "Website relaunch", "--all", "--delegated"}, "project=e1000020&scope=all&delegated=true"},
		{[]string{"--project", "Website relaunch", "--agent-ready"}, "project=e1000020&scope=agent_ready"},
		{[]string{"--project", "Website relaunch", "--unavailable"}, "project=e1000020&available=false"},
		{[]string{"--project", "Website relaunch", "--someday"}, "project=e1000020&deferred=true"},
		{[]string{"--project", "Website relaunch", "--recurring"}, "project=e1000020&recurring=true"},
		{[]string{"--project", "Website relaunch", "@computer"}, "project=e1000020&context=computer"},
		{[]string{"--project", "Website relaunch", "+writing"}, "project=e1000020&tag=writing"},
		{[]string{"--project", "Website relaunch", "-B", "--all"}, "project=e1000020&priority=B&scope=all"},
		{[]string{"--project", "Website relaunch", "/post"}, "project=e1000020&text=post"},
		{[]string{"--project", "Website relaunch", "--body", "/announce"}, "project=e1000020&text=announce&body=true"},
		{[]string{"--project", "Website analytics", "--agent-ready"}, "project=e1000050&scope=agent_ready"},
		{[]string{"--project", "Website analytics", "--delegated"}, "project=e1000050&scope=delegated"},
		{[]string{"--project", "Website analytics", "--recurring"}, "project=e1000050&recurring=true"},
		{[]string{"--project", "e1000030", "--all"}, "project=e1000030&scope=all"},
		{[]string{"--project", "Household", "--all"}, "project=e1000070&scope=all"},
		{[]string{"--project", "Office move", "--done"}, "project=e1000060&scope=done"},
		{[]string{"--project", "Projects", "--archived"}, "project=e1000010&scope=archived"},
		{[]string{"--project", "Inbox"}, "project=e1000001"},
		// A subsection named by its title is the section HTTP names by id.
		{[]string{"--project", "Content", "--all"}, "project=e1000030&scope=all"},
		{[]string{"--project", "Garden", "--archived"}, "project=e1000080&scope=archived"},
		{[]string{"--project", "Contractors", "--all"}, "project=e1000094&scope=all"},
		// A project inside an area, named by its title, and the area that
		// holds it: the id `GET /projects` lists is the one the route takes.
		{[]string{"--project", "Kitchen refit"}, "project=e1000090"},
		{[]string{"--project", "kitchen", "--unavailable"}, "project=e1000090&available=false"},
		{[]string{"--project", "Kitchen refit", "--done"}, "project=e1000090&scope=done"},
		{[]string{"--project", "Kitchen refit", "--archived"}, "project=e1000090&scope=archived"},
		{[]string{"--project", "Kitchen refit", "--all"}, "project=e1000090&scope=all"},
		{[]string{"--project", "Household"}, "project=e1000070"},
		{[]string{"--project", "Household", "--unavailable"}, "project=e1000070&available=false"},
		{[]string{"--project", "Household", "--done"}, "project=e1000070&scope=done"},
		{[]string{"--project", "Household", "--archived"}, "project=e1000070&scope=archived"},
		{[]string{"--project", "Website relaunch", "--archived", "/swept"}, "project=e1000020&scope=archived&text=swept"},
	} {
		cli, cliUnplaced := cliRows(pair.args...)
		http, httpUnplaced := httpRows(pair.query)
		if cliUnplaced != httpUnplaced {
			t.Errorf("%v: the CLI could not place %d archived tasks, HTTP %d", pair.args, cliUnplaced, httpUnplaced)
		}
		if len(cli) != len(http) {
			t.Errorf("%v: %d CLI rows, %d HTTP rows", pair.args, len(cli), len(http))
			continue
		}
		for index := range cli {
			if cli[index].ID != http[index].ID || cli[index].Source != http[index].Source {
				t.Errorf("%v row %d: cli %s (%s), http %s (%s)", pair.args, index,
					cli[index].ID, cli[index].Source, http[index].ID, http[index].Source)
				continue
			}
			// Both name a live task's project from the same read-model answer.
			if cli[index].Source == "live" && (cli[index].Project == nil || http[index].Project == nil ||
				*cli[index].Project != *http[index].Project) {
				t.Errorf("%v %s: project differs between the surfaces", pair.args, cli[index].ID)
			}
		}
	}

	// The word the listing opens with is the kind `GET /sections` publishes for
	// the section, for every live section of the fixture: one classifier, read
	// by both surfaces.
	request := httptest.NewRequest("GET", "/api/v1/sections", nil)
	request.Host = "127.0.0.1:4747"
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	var sections struct {
		Data []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Kind  string `json:"kind"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &sections); err != nil || len(sections.Data) != 11 {
		t.Fatalf("GET /sections: %v, %d sections (%s)", err, len(sections.Data), recorder.Body.String())
	}
	labels := map[string]bool{}
	for _, section := range sections.Data {
		listed := runCLI(t, dir, "list", "--project", section.ID, "--all")
		if first := strings.SplitN(listed.stdout, "\n", 2)[0]; first != section.Title+"  ["+section.Kind+"]" {
			t.Errorf("section %s: the listing opens %q, /sections says %s", section.ID, first, section.Kind)
		}
		labels[section.Kind] = true
	}
	for _, kind := range []string{"inbox", "projects_root", "project", "area", "subsection"} {
		if !labels[kind] {
			t.Errorf("the fixture has no %s to compare", kind)
		}
	}

	// The count is not zero on both sides by accident: the fixture's archive
	// holds one root that records no origin, and a text filter that misses it
	// brings the count to nothing on both.
	if _, unplaced := cliRows("--project", "Website relaunch", "--archived"); unplaced != 1 {
		t.Errorf("CLI could not place %d archived tasks, want 1", unplaced)
	}
	if _, unplaced := httpRows("project=e1000020&scope=archived"); unplaced != 1 {
		t.Errorf("HTTP could not place %d archived tasks, want 1", unplaced)
	}
	if _, unplaced := httpRows("project=e1000020&scope=archived&text=sitemap"); unplaced != 0 {
		t.Errorf("HTTP could not place %d archived tasks matching a text none of them has", unplaced)
	}

	// The refusals agree too: what the CLI cannot resolve, the route does not
	// find, and neither answers with an empty list.
	if missing := runCLI(t, dir, "list", "--project", "deadbeef", "--json"); missing.status != 2 {
		t.Errorf("CLI unknown project: exit %d", missing.status)
	}
	request = httptest.NewRequest("GET", "/api/v1/tasks?project=deadbeef", nil)
	request.Host = "127.0.0.1:4747"
	recorder = httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	if recorder.Code != 404 {
		t.Errorf("HTTP unknown project = %d %s", recorder.Code, recorder.Body.String())
	}
}
