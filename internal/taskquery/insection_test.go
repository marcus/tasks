package taskquery

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/query"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/temporal"
)

// The section-limited listing: `tasks list --project` and the HTTP `project`
// parameter both come down to Filter.InProject over Queries.List, so what is
// asserted here is what both surfaces answer.
//
// The corpus is testdata/fixtures/valid/project-listing: a project with tasks
// filed directly in it, in a list inside it, in a list inside that one and as
// subtasks, in every lifecycle state; a second project whose title shares a
// word with the first; a closed project; an area holding a task of its own, a
// plain list and a marked project with a list of its own; and an archive whose
// roots were swept from all of them, plus a project archived whole out of the
// area, one root that records no origin and one swept from the top level.
const (
	plInbox       = "e1000001"
	plProjects    = "e1000010"
	plRelaunch    = "e1000020"
	plContent     = "e1000030"
	plBlog        = "e1000040"
	plAnalytics   = "e1000050"
	plOffice      = "e1000060"
	plHousehold   = "e1000070"
	plGarden      = "e1000080"
	plKitchen     = "e1000090"
	plContractors = "e1000094"
)

// projectListingQueries reads the fixture at the day the CLI tests pin, which
// keeps the two declines inside the `--rejected` window.
func projectListingQueries(t *testing.T) *Queries {
	t.Helper()
	root := copyFixture(t, filepath.Join("..", "..", "testdata", "fixtures", "valid", "project-listing", "store"))
	snapshot, err := store.New(filepath.Join(root, "tasks.jsonl"), filepath.Join(root, "archive.jsonl")).
		ReadSnapshot(true)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	now, err := time.Parse(time.RFC3339, "2026-07-20T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	context, err := temporal.NewContext(now, "UTC", 12)
	if err != nil {
		t.Fatal(err)
	}
	return New(snapshot, context)
}

func listIn(t *testing.T, queries *Queries, section string, args ...string) []string {
	t.Helper()
	parsed, err := query.ParseCLI(args)
	if err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	return idsOf(queries.List(parsed.Filter().InProject(section)))
}

// Every scope, limited to one project. The project's tasks sit at four depths —
// directly in it, in a list inside it, in a list inside that list, and under a
// parent task — and each scope must reach all four.
func TestListInProjectComposesWithEveryScope(t *testing.T) {
	queries := projectListingQueries(t)
	archived := []string{"e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000105"}
	live := []string{
		"e1000021", "e1000022", "e1000023", "e1000024", "e1000025", "e1000026", "e1000027",
		"e1000028", "e1000029", "e100002a", "e1000031", "e1000032", "e1000041",
	}
	cases := []struct {
		args []string
		want []string
	}{
		// The default: open AND available, so the future-dated task and the
		// held one stay out exactly as they do without the limit.
		{nil, []string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}},
		{[]string{"--open"}, []string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}},
		// "What did the project finish": closed work still in the live file.
		{[]string{"--done"}, []string{"e1000026", "e1000027", "e100002a", "e1000032"}},
		{[]string{"--proposed"}, []string{"e1000025"}},
		// What was swept OUT of the project, at any depth, in archive order.
		{[]string{"--archived"}, archived},
		{[]string{"--all"}, append(append([]string{}, live...), archived...)},
		// Newest decline first, the live row and the archived one alike.
		{[]string{"--rejected"}, []string{"e1000027", "e1000105"}},
	}
	for _, testCase := range cases {
		if got := listIn(t, queries, plRelaunch, testCase.args...); !sameIDs(got, testCase.want...) {
			t.Errorf("list %v in the project = %v, want %v", testCase.args, got, testCase.want)
		}
	}
}

// The limit is one more predicate, so every other filter still applies inside
// it — and none of them reaches outside it. The other project also has an
// @computer NEXT action, which is what would leak if the limit were dropped.
func TestListInProjectComposesWithEveryFilter(t *testing.T) {
	queries := projectListingQueries(t)
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"@computer"}, []string{"e1000021", "e1000029", "e1000031"}},
		{[]string{"+writing"}, []string{"e1000031"}},
		{[]string{"-B"}, []string{"e1000031"}},
		{[]string{"-A", "@computer"}, []string{"e1000021"}},
		{[]string{"/post"}, []string{"e1000028", "e1000029", "e1000041"}},
		{[]string{"posts"}, []string{"e1000028", "e1000029"}},
		{[]string{"--body", "/announce"}, []string{"e1000041"}},
		{[]string{"/announce"}, []string{}},
		{[]string{"--unavailable"}, []string{"e1000022", "e1000023"}},
		{[]string{"--deferred"}, []string{"e1000022", "e1000023"}},
		{[]string{"--someday"}, []string{"e1000023"}},
		{[]string{"--delegated"}, []string{"e1000024"}},
		{[]string{"--all", "--delegated"}, []string{"e1000024"}},
		{[]string{"--agent-ready"}, []string{}},
		{[]string{"--recurring"}, []string{}},
		{[]string{"--all", "-B"}, []string{"e1000025", "e1000031"}},
		{[]string{"--done", "/posts"}, []string{"e100002a"}},
		{[]string{"--archived", "/registrars"}, []string{"e1000102"}},
	}
	for _, testCase := range cases {
		if got := listIn(t, queries, plRelaunch, testCase.args...); !sameIDs(got, testCase.want...) {
			t.Errorf("list %v in the project = %v, want %v", testCase.args, got, testCase.want)
		}
	}
	// The same filters without the limit reach the other project too, and
	// limited to THAT project they find what the first one must not show: the
	// agent-ready task and the recurring one live only there, so an empty
	// answer above is the limit working and not an empty corpus.
	for _, testCase := range []struct {
		args      []string
		unlimited []string
		other     []string
	}{
		{[]string{"@computer"}, []string{"e1000021", "e1000029", "e1000031", "e1000051"}, []string{"e1000051"}},
		{[]string{"--agent-ready"}, []string{"e1000053"}, []string{"e1000053"}},
		{[]string{"--recurring"}, []string{"e1000054"}, []string{"e1000054"}},
		{[]string{"--delegated"}, []string{"e1000024", "e1000053"}, []string{"e1000053"}},
	} {
		parsed, err := query.ParseCLI(testCase.args)
		if err != nil {
			t.Fatal(err)
		}
		if got := idsOf(queries.List(parsed.Filter())); !sameIDs(got, testCase.unlimited...) {
			t.Errorf("unlimited %v = %v, want %v", testCase.args, got, testCase.unlimited)
		}
		if got := listIn(t, queries, plAnalytics, testCase.args...); !sameIDs(got, testCase.other...) {
			t.Errorf("list %v in the other project = %v, want %v", testCase.args, got, testCase.other)
		}
	}
}

// "Inside" is the whole subtree of whichever section is named: a list inside
// a project, an area with a plain list and a project in it, the Projects
// heading over the projects filed under it, and the Inbox.
func TestListInSectionFollowsTheWholeSubtree(t *testing.T) {
	queries := projectListingQueries(t)
	cases := []struct {
		name    string
		section string
		args    []string
		want    []string
	}{
		{"a list in a project holds its own tasks and its nested list's", plContent, nil, []string{"e1000031", "e1000041"}},
		{"that list's finished and swept work", plContent, []string{"--all"},
			[]string{"e1000031", "e1000032", "e1000041", "e1000112", "e1000103", "e1000113"}},
		{"the innermost list", plBlog, nil, []string{"e1000041"}},
		{"the other project is not the first", plAnalytics, []string{"--all"},
			[]string{"e1000051", "e1000052", "e1000053", "e1000054", "e1000106"}},
		{"a closed project has no open work", plOffice, nil, []string{}},
		{"a closed project still says what it finished", plOffice, []string{"--done"}, []string{"e1000061", "e1000062"}},
		{"the plain list inside the area", plGarden, []string{"--all"}, []string{"e1000081", "e1000082", "e1000107"}},
		// A project inside an area is under the area, not under the Projects
		// heading, so the heading's listing is the projects filed under it.
		{"the Projects heading is the projects filed under it", plProjects, nil,
			[]string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041", "e1000051", "e1000053", "e1000054"}},
		// A project archived whole hangs off the Projects heading it left.
		{"the Projects heading reaches a project that was archived whole", plProjects, []string{"--archived"},
			[]string{"e1000111", "e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000106", "e1000105"}},
		{"the Inbox", plInbox, nil, []string{"e1000002"}},
		{"an id that names nothing holds nothing", "ffffffff", []string{"--all"}, []string{}},
	}
	for _, testCase := range cases {
		if got := listIn(t, queries, testCase.section, testCase.args...); !sameIDs(got, testCase.want...) {
			t.Errorf("%s: %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

// An area holds projects as well as tasks and plain lists, and "inside" means
// the same for it as for any section: its whole subtree. So an area's listing
// includes the tasks of the projects in it, a project inside an area lists
// only itself, and neither is what the `projects` rollup counts for the area,
// which stops at its projects because review ownership is disjoint.
func TestListInAnAreaIncludesTheProjectsInsideIt(t *testing.T) {
	queries := projectListingQueries(t)
	cases := []struct {
		name    string
		section string
		args    []string
		want    []string
	}{
		{"the area: its own task, its plain list, its project and the list in that", plHousehold, nil,
			[]string{"e1000071", "e1000081", "e1000091", "e1000095"}},
		{"the area's open tasks that cannot be worked yet are its project's", plHousehold, []string{"--unavailable"},
			[]string{"e1000092"}},
		{"what the area finished, its project included", plHousehold, []string{"--done"}, []string{"e1000082", "e1000093"}},
		// Swept from the plain list, from the project, from the list inside
		// the project, and a project archived whole: all were in the area.
		{"what was swept out of the area", plHousehold, []string{"--archived"},
			[]string{"e1000107", "e1000120", "e1000121", "e1000131"}},
		{"everything in the area", plHousehold, []string{"--all"},
			[]string{"e1000071", "e1000081", "e1000082", "e1000091", "e1000092", "e1000093", "e1000095",
				"e1000107", "e1000120", "e1000121", "e1000131"}},
		{"the project inside the area is only that project", plKitchen, nil, []string{"e1000091", "e1000095"}},
		{"its open task behind a start date", plKitchen, []string{"--unavailable"}, []string{"e1000092"}},
		{"what it finished", plKitchen, []string{"--done"}, []string{"e1000093"}},
		// Not the task of the project archived whole: that one was the
		// area's, never this project's.
		{"what was swept out of it", plKitchen, []string{"--archived"}, []string{"e1000120", "e1000121"}},
		{"everything in it", plKitchen, []string{"--all"},
			[]string{"e1000091", "e1000092", "e1000093", "e1000095", "e1000120", "e1000121"}},
		{"the list inside the project", plContractors, []string{"--all"}, []string{"e1000095", "e1000121"}},
		{"the plain list beside the project holds none of it", plGarden, nil, []string{"e1000081"}},
	}
	for _, testCase := range cases {
		if got := listIn(t, queries, testCase.section, testCase.args...); !sameIDs(got, testCase.want...) {
			t.Errorf("%s: %v, want %v", testCase.name, got, testCase.want)
		}
	}

	// The classifier is what makes the marked section a project and leaves the
	// unmarked one a list; the listing reads the tree and needs neither.
	for id, want := range map[string]string{
		plHousehold: SectionArea, plKitchen: SectionProject, plGarden: SectionSubsection, plContractors: SectionSubsection,
	} {
		if kind, found := queries.SectionKind(id); !found || kind != want {
			t.Errorf("SectionKind(%s) = %q %v, want %q", id, kind, found, want)
		}
	}

	// The rollup and the listing answer different questions about an area.
	area, found := queries.ProjectView(plHousehold)
	if !found || !sameIDs(area.TaskIDs, "e1000071", "e1000081") {
		t.Errorf("the area's rollup = %v %v, want its own two tasks", area.TaskIDs, found)
	}
	project, found := queries.ProjectView(plKitchen)
	if !found || project.Kind != "project" || !sameIDs(project.TaskIDs, "e1000091", "e1000092", "e1000095") {
		t.Errorf("the project's rollup = %+v %v", project, found)
	}
	listed := append(listIn(t, queries, plHousehold), listIn(t, queries, plHousehold, "--unavailable")...)
	if len(listed) != len(area.TaskIDs)+len(project.TaskIDs) {
		t.Errorf("the area lists %d open tasks; its rollup and its project's count %d and %d",
			len(listed), len(area.TaskIDs), len(project.TaskIDs))
	}
}

func archivedItem(t *testing.T, queries *Queries, id string) store.Item {
	t.Helper()
	for _, item := range queries.ArchiveItems() {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("no archived item %q", id)
	return store.Item{}
}

// An archived task is placed by the parent it was swept from. Each row here is
// one way the archive can remember — or fail to remember — which that was.
func TestInSectionFollowsAnArchivedTaskBackToWhereItCameFrom(t *testing.T) {
	queries := projectListingQueries(t)
	cases := []struct {
		name    string
		id      string
		section string
		want    bool
	}{
		{"a root swept straight out of the project", "e1000101", plRelaunch, true},
		{"its subtask, which only names its archived parent", "e1000102", plRelaunch, true},
		{"a root swept from a list in the project is in that list", "e1000103", plContent, true},
		{"and so in the project the list belongs to", "e1000103", plRelaunch, true},
		{"but not in the list nested beside it", "e1000103", plBlog, false},
		{"a root swept from under a task that is still live", "e1000104", plRelaunch, true},
		{"a root whose former parent was itself swept later", "e1000112", plContent, true},
		{"which carries it into the project too", "e1000112", plRelaunch, true},
		{"a task of a project that was archived whole", "e1000111", plProjects, true},
		{"which was never in a different project", "e1000111", plRelaunch, false},
		{"a root swept from another project", "e1000106", plRelaunch, false},
		{"a root swept from the top level belongs to no section", "e1000108", plProjects, false},
		{"a root swept before origins were recorded belongs to none", "e1000109", plRelaunch, false},
		{"a root swept from a project inside an area is in that project", "e1000120", plKitchen, true},
		{"and in the area the project sits in", "e1000120", plHousehold, true},
		{"but not in the plain list beside the project", "e1000120", plGarden, false},
		{"nor under the Projects heading, where the project never was", "e1000120", plProjects, false},
		{"a root swept from a list inside that project", "e1000121", plContractors, true},
		{"which carries it into the project", "e1000121", plKitchen, true},
		{"a task of a project archived whole out of the area", "e1000131", plHousehold, true},
		{"which was never in the project that is still there", "e1000131", plKitchen, false},
	}
	for _, testCase := range cases {
		if got := queries.InSection(archivedItem(t, queries, testCase.id), testCase.section); got != testCase.want {
			t.Errorf("%s: InSection(%s, %s) = %v", testCase.name, testCase.id, testCase.section, got)
		}
	}

	live := itemByID(t, queries, "e1000029")
	if !queries.InSection(live, plRelaunch) || queries.InSection(live, plAnalytics) {
		t.Error("a live subtask is in its parent's project and no other")
	}
	if queries.InSection(live, "") {
		t.Error("no section id names no section")
	}
}

// A read never trusts the file to be well formed. Two archived roots that name
// each other as their origin are a loop no sweep writes, and the climb has to
// end on it rather than follow it forever.
func TestInSectionEndsOnAnOriginLoop(t *testing.T) {
	root := t.TempDir()
	live := `{"type":"meta","version":2}
{"type":"section","id":"ab000001","title":"Projects"}
{"type":"section","id":"ab000002","parent":"ab000001","title":"Real project"}
`
	archive := `{"type":"meta","version":2}
{"type":"task","id":"ab000011","state":"DONE","title":"First of a loop","closed":"2026-07-01","archived":"2026-07-02","archived_parent":"ab000012"}
{"type":"task","id":"ab000012","state":"DONE","title":"Second of a loop","closed":"2026-07-01","archived":"2026-07-02","archived_parent":"ab000011"}
{"type":"task","id":"ab000013","state":"DONE","title":"Came from the project","closed":"2026-07-01","archived":"2026-07-02","archived_parent":"ab000002"}
`
	for name, content := range map[string]string{"tasks.jsonl": live, "archive.jsonl": archive} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := store.New(filepath.Join(root, "tasks.jsonl"), filepath.Join(root, "archive.jsonl")).
		ReadSnapshot(true)
	if err != nil {
		t.Fatal(err)
	}
	context, err := temporal.NewContext(time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC), "UTC", 12)
	if err != nil {
		t.Fatal(err)
	}
	queries := New(snapshot, context)
	if got := listIn(t, queries, "ab000002", "--archived"); !sameIDs(got, "ab000013") {
		t.Fatalf("archived in the project = %v", got)
	}
}

// A listing that never reads the archive still limits the live half: the
// archive is simply empty, not an error.
func TestListInProjectWorksOnALiveOnlyRead(t *testing.T) {
	root := copyFixture(t, filepath.Join("..", "..", "testdata", "fixtures", "valid", "project-listing", "store"))
	snapshot, err := store.New(filepath.Join(root, "tasks.jsonl"), filepath.Join(root, "archive.jsonl")).
		ReadSnapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	context, err := temporal.NewContext(time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC), "UTC", 12)
	if err != nil {
		t.Fatal(err)
	}
	queries := New(snapshot, context)
	if got := listIn(t, queries, plRelaunch, "--done"); !sameIDs(got, "e1000026", "e1000027", "e100002a", "e1000032") {
		t.Fatalf("done in the project = %v", got)
	}
}

// queriesOver reads an inline store pair at the day the fixture tests pin.
func queriesOver(t *testing.T, live, archive string) *Queries {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{"tasks.jsonl": live, "archive.jsonl": archive} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := store.New(filepath.Join(root, "tasks.jsonl"), filepath.Join(root, "archive.jsonl")).
		ReadSnapshot(true)
	if err != nil {
		t.Fatal(err)
	}
	context, err := temporal.NewContext(time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC), "UTC", 12)
	if err != nil {
		t.Fatal(err)
	}
	return New(snapshot, context)
}

// The origin is an id, so it is followed to wherever that record is now. A
// task swept from under a parent that has since moved to another project is
// listed there, not where the parent used to be.
func TestInSectionFollowsTheFormerParentToWhereItIsNow(t *testing.T) {
	queries := queriesOver(t, `{"type":"meta","version":2}
{"type":"section","id":"ab000001","title":"Projects"}
{"type":"section","id":"ab000002","parent":"ab000001","title":"Where it was"}
{"type":"section","id":"ab000003","parent":"ab000001","title":"Where it is"}
{"type":"task","id":"ab000004","parent":"ab000003","state":"TODO","title":"The parent, since moved"}
`, `{"type":"meta","version":2}
{"type":"task","id":"ab000011","state":"DONE","title":"Swept from under the parent","closed":"2026-07-01","archived":"2026-07-02","archived_parent":"ab000004"}
`)
	if got := listIn(t, queries, "ab000003", "--archived"); !sameIDs(got, "ab000011") {
		t.Errorf("archived where the parent is now = %v", got)
	}
	if got := listIn(t, queries, "ab000002", "--archived"); len(got) != 0 {
		t.Errorf("archived where the parent was = %v", got)
	}
}

// OriginUnrecorded is the one case a listing cannot answer for: an archive
// root with nothing about where it came from. A root swept from the top level
// is different — its origin is recorded, and it is no section.
func TestOriginUnrecordedIsOnlyARootThatRecordsNothing(t *testing.T) {
	queries := projectListingQueries(t)
	for id, want := range map[string]bool{
		"e1000109": true,  // swept before origins were recorded
		"e1000108": false, // swept from the top level, and says so
		"e1000101": false, // swept from a project
		"e1000102": false, // a subtask of that root
		"e1000111": false, // inside a project that was archived whole
		"e1000112": false, // its former parent was swept later, with an origin
		"e1000120": false, // swept from a project inside an area
		"e1000131": false, // its project was archived whole out of the area later
	} {
		if got := queries.OriginUnrecorded(archivedItem(t, queries, id)); got != want {
			t.Errorf("OriginUnrecorded(%s) = %v, want %v", id, got, want)
		}
	}
	if queries.OriginUnrecorded(itemByID(t, queries, "e1000021")) {
		t.Error("a live task has no origin to have lost")
	}

	// A subtask inherits the question from its root, in both older layouts:
	// a detached root, and tasks kept under an archive section.
	older := queriesOver(t, `{"type":"meta","version":2}
{"type":"section","id":"ab000001","title":"Projects"}
{"type":"section","id":"ab000002","parent":"ab000001","title":"Site"}
`, `{"type":"meta","version":2}
{"type":"task","id":"ab000011","state":"DONE","title":"A detached root","closed":"2026-05-01","archived":"2026-05-31"}
{"type":"task","id":"ab000012","parent":"ab000011","state":"DONE","title":"Its subtask","closed":"2026-05-01"}
{"type":"section","id":"ab000013","title":"Archive"}
{"type":"task","id":"ab000014","parent":"ab000013","state":"DONE","title":"Kept under a section","closed":"2026-05-02"}
`)
	for _, id := range []string{"ab000011", "ab000012", "ab000014"} {
		if !older.OriginUnrecorded(archivedItem(t, older, id)) {
			t.Errorf("%s records no origin", id)
		}
	}
	if got := listIn(t, older, "ab000002", "--all"); len(got) != 0 {
		t.Errorf("none of them is in the project: %v", got)
	}
}

// ArchivedWithoutOrigin is what a limited listing reports beside its rows: the
// archived tasks the rest of the filter selects and no section can claim.
func TestArchivedWithoutOriginIsWhatTheListingCouldNotPlace(t *testing.T) {
	queries := projectListingQueries(t)
	unplaced := func(section string, args ...string) []string {
		t.Helper()
		parsed, err := query.ParseCLI(args)
		if err != nil {
			t.Fatal(err)
		}
		return idsOf(queries.ArchivedWithoutOrigin(parsed.Filter().InProject(section)))
	}
	for _, testCase := range []struct {
		name    string
		section string
		args    []string
		want    []string
	}{
		{"the archive scope", plRelaunch, []string{"--archived"}, []string{"e1000109"}},
		{"every scope", plRelaunch, []string{"--all"}, []string{"e1000109"}},
		{"whichever section is asked about", plGarden, []string{"--archived"}, []string{"e1000109"}},
		{"an area", plHousehold, []string{"--archived"}, []string{"e1000109"}},
		{"a project inside an area", plKitchen, []string{"--all"}, []string{"e1000109"}},
		{"a filter it matches", plRelaunch, []string{"--archived", "/swept"}, []string{"e1000109"}},
		{"a filter it does not", plRelaunch, []string{"--archived", "/sitemap"}, []string{}},
		{"a state it is not in", plRelaunch, []string{"--rejected"}, []string{}},
		{"a scope that does not read the archive", plRelaunch, []string{"--done"}, []string{}},
		{"the default scope", plRelaunch, nil, []string{}},
		{"no section", "", []string{"--archived"}, []string{}},
	} {
		if got := unplaced(testCase.section, testCase.args...); !sameIDs(got, testCase.want...) {
			t.Errorf("%s: %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

// HiddenByAvailability is the gap between the default listing and everything
// open: the tasks `--unavailable` lists, under the same section and filters.
func TestHiddenByAvailabilityCountsWhatTheDefaultLeavesOut(t *testing.T) {
	queries := projectListingQueries(t)
	hidden := func(section string, args ...string) int {
		t.Helper()
		parsed, err := query.ParseCLI(args)
		if err != nil {
			t.Fatal(err)
		}
		return queries.HiddenByAvailability(parsed.Filter().InProject(section))
	}
	for _, testCase := range []struct {
		name    string
		section string
		args    []string
		want    int
	}{
		{"one behind a start date, one on hold", plRelaunch, nil, 2},
		{"the same under --open", plRelaunch, []string{"--open"}, 2},
		{"only the held one matches the text", plRelaunch, []string{"/theme"}, 1},
		{"neither is @computer", plRelaunch, []string{"@computer"}, 0},
		{"neither is delegated", plRelaunch, []string{"--delegated"}, 0},
		{"the flag that lists them hides nothing", plRelaunch, []string{"--unavailable"}, 0},
		{"nor does the on-hold listing", plRelaunch, []string{"--someday"}, 0},
		{"a closed scope hides nothing", plRelaunch, []string{"--done"}, 0},
		{"every scope hides nothing", plRelaunch, []string{"--all"}, 0},
		{"a project with nothing held", plAnalytics, nil, 0},
		{"the list the held tasks are not in", plContent, nil, 0},
		{"a project inside an area, one behind a start date", plKitchen, nil, 1},
		{"its area counts that one too, since it lists the project's tasks", plHousehold, nil, 1},
		{"the plain list beside the project", plGarden, nil, 0},
		{"the list inside the project", plContractors, nil, 0},
		{"the whole store", "", nil, 3},
	} {
		if got := hidden(testCase.section, testCase.args...); got != testCase.want {
			t.Errorf("%s: %d hidden, want %d", testCase.name, got, testCase.want)
		}
	}
	// What is listed and what is hidden are together every open task.
	if listed, held := len(listIn(t, queries, plRelaunch)), len(listIn(t, queries, plRelaunch, "--unavailable")); listed != 6 || held != 2 {
		t.Errorf("%d listed, %d unavailable", listed, held)
	}
}
