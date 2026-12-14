package api

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// GET /tasks?project= (GH #21): the tasks inside one section, under any scope.
//
// The corpus is testdata/fixtures/valid/project-listing, the one the CLI's
// `list --project` tests read, so the two surfaces are asked the same questions
// about the same records. Its "Website relaunch" project holds tasks directly,
// in a "Content" list, in a "Blog" list inside that, and as subtasks. Its
// "Household" area holds a task of its own, a plain "Garden" list and a marked
// project, "Kitchen refit", with a list of its own. The archive holds roots
// swept from each of those places, a project archived whole out of the area,
// and one root that records no origin at all.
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
	// plNewsletter is a project that was archived whole: a section, but no
	// longer a live one.
	plNewsletter = "e1000110"
)

func projectListingFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "valid", "project-listing", "store", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func projectListingHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, projectListingFile(t, "tasks.jsonl"), projectListingFile(t, "archive.jsonl"), "")
}

// unplaced is `meta.archived_without_origin`, and whether the member is there.
func unplaced(answered answer) (int, bool) {
	value, present := answered.dig("meta", "archived_without_origin").(float64)
	return int(value), present
}

func TestListLimitsEveryScopeToTheProject(t *testing.T) {
	h := projectListingHarness(t)
	archived := []string{"e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000105"}
	live := []string{
		"e1000021", "e1000022", "e1000023", "e1000024", "e1000025", "e1000026", "e1000027",
		"e1000028", "e1000029", "e100002a", "e1000031", "e1000032", "e1000041",
	}
	for _, testCase := range []struct {
		query string
		want  []string
	}{
		// What can be worked on in the project (open and available now), and
		// what it finished.
		{"project=" + plRelaunch, []string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}},
		{"project=" + plRelaunch + "&scope=done", []string{"e1000026", "e1000027", "e100002a", "e1000032"}},
		{"scope=done&project=" + plRelaunch, []string{"e1000026", "e1000027", "e100002a", "e1000032"}},
		{"project=" + plRelaunch + "&scope=proposed", []string{"e1000025"}},
		{"project=" + plRelaunch + "&scope=archived", archived},
		{"project=" + plRelaunch + "&scope=all", append(append([]string{}, live...), archived...)},
		{"project=" + plRelaunch + "&scope=rejected", []string{"e1000027", "e1000105"}},
		{"project=" + plRelaunch + "&scope=delegated", []string{"e1000024"}},
		// The one agent-ready task and the one recurring task are in the other
		// project: nothing here, and found there.
		{"project=" + plRelaunch + "&scope=agent_ready", []string{}},
		{"project=" + plAnalytics + "&scope=agent_ready", []string{"e1000053"}},
		{"project=" + plAnalytics + "&scope=delegated", []string{"e1000053"}},
		{"project=" + plAnalytics + "&recurring=true", []string{"e1000054"}},
		// Every other parameter still applies inside the project.
		{"project=" + plRelaunch + "&available=false", []string{"e1000022", "e1000023"}},
		{"project=" + plRelaunch + "&available=true",
			[]string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041"}},
		{"project=" + plRelaunch + "&deferred=true", []string{"e1000023"}},
		{"project=" + plRelaunch + "&recurring=true", []string{}},
		{"project=" + plRelaunch + "&context=computer", []string{"e1000021", "e1000029", "e1000031"}},
		{"project=" + plRelaunch + "&tag=writing", []string{"e1000031"}},
		{"project=" + plRelaunch + "&priority=A", []string{"e1000021"}},
		{"project=" + plRelaunch + "&text=post", []string{"e1000028", "e1000029", "e1000041"}},
		{"project=" + plRelaunch + "&text=announce&body=true", []string{"e1000041"}},
		{"project=" + plRelaunch + "&scope=all&priority=B", []string{"e1000025", "e1000031"}},
		{"project=" + plRelaunch + "&scope=all&state=CANCELLED", []string{"e1000027", "e1000104", "e1000105"}},
		// Its neighbours answer for themselves, never for each other.
		{"project=" + plAnalytics + "&scope=all", []string{"e1000051", "e1000052", "e1000053", "e1000054", "e1000106"}},
		{"project=" + plOffice, []string{}},
		{"project=" + plOffice + "&scope=done", []string{"e1000061", "e1000062"}},
	} {
		answered := h.get("/api/v1/tasks?" + testCase.query)
		assertStatus(t, answered, 200)
		assertStrings(t, answered.ids(), testCase.want, testCase.query)
	}

	// Without the parameter the same scope reaches the other projects and the
	// area, which is what a dropped limit would look like.
	assertStrings(t, h.get("/api/v1/tasks?scope=done").ids(), []string{
		"e1000026", "e1000027", "e100002a", "e1000032", "e1000052", "e1000061", "e1000062", "e1000082", "e1000093",
	}, "unlimited scope=done")
	assertStrings(t, h.get("/api/v1/tasks?scope=agent_ready").ids(), []string{"e1000053"}, "unlimited scope=agent_ready")
	assertStrings(t, h.get("/api/v1/tasks?recurring=true").ids(), []string{"e1000054"}, "unlimited recurring=true")
	assertStrings(t, h.get("/api/v1/tasks?scope=delegated").ids(), []string{"e1000024", "e1000053"}, "unlimited scope=delegated")
}

// Any live section id is a container: the parameter is named for the common
// case, not restricted to it.
func TestListProjectAcceptsEveryKindOfLiveSection(t *testing.T) {
	h := projectListingHarness(t)
	for _, testCase := range []struct {
		name  string
		query string
		want  []string
	}{
		{"a list inside a project", "project=" + plContent, []string{"e1000031", "e1000041"}},
		{"what that list finished", "project=" + plContent + "&scope=done", []string{"e1000032"}},
		// e1000112 was swept from under e1000113, which was itself swept from
		// the list later: the origin is followed through the archive.
		{"what was swept out of that list", "project=" + plContent + "&scope=archived",
			[]string{"e1000112", "e1000103", "e1000113"}},
		{"a list nested in a list", "project=" + plBlog + "&scope=all", []string{"e1000041"}},
		{"a plain list inside an area", "project=" + plGarden + "&scope=all",
			[]string{"e1000081", "e1000082", "e1000107"}},
		{"the Inbox", "project=" + plInbox, []string{"e1000002"}},
		// The projects filed under the heading. A project inside an area is
		// under its area, so neither it nor the area is here.
		{"the Projects heading", "project=" + plProjects,
			[]string{"e1000021", "e1000024", "e1000028", "e1000029", "e1000031", "e1000041", "e1000051", "e1000053", "e1000054"}},
		// A project archived whole was swept from the Projects heading, so its
		// tasks are still found there. The two roots with no recorded section
		// (e1000108 from the top level, e1000109 from before origins were
		// kept) and everything swept out of the area are not.
		{"the Projects heading's archive", "project=" + plProjects + "&scope=archived",
			[]string{"e1000111", "e1000112", "e1000101", "e1000102", "e1000103", "e1000104", "e1000113", "e1000106", "e1000105"}},
	} {
		answered := h.get("/api/v1/tasks?" + testCase.query)
		assertStatus(t, answered, 200)
		assertStrings(t, answered.ids(), testCase.want, testCase.name)
	}
}

// An area holds projects: a section marked `"role":"project"` under an area is
// a project, with the area as its `parent_id`. Naming the area lists the tasks
// of the projects inside it along with its own; naming the project lists only
// the project. The same holds for what each finished and what was swept out.
func TestListProjectReachesAProjectInsideAnArea(t *testing.T) {
	h := projectListingHarness(t)

	// The id the projects listing publishes for the area's project is the one
	// the parameter takes.
	var kitchen map[string]any
	for _, row := range h.get("/api/v1/projects").rows() {
		if row["id"] == plKitchen {
			kitchen = row
		}
	}
	if kitchen == nil || kitchen["kind"] != "project" || kitchen["parent_id"] != plHousehold {
		t.Fatalf("the project inside the area as /projects lists it: %v", kitchen)
	}

	for _, testCase := range []struct {
		name  string
		query string
		want  []string
	}{
		{"the project inside the area", "project=" + plKitchen, []string{"e1000091", "e1000095"}},
		{"its open task behind a start date", "project=" + plKitchen + "&available=false", []string{"e1000092"}},
		{"what it finished", "project=" + plKitchen + "&scope=done", []string{"e1000093"}},
		{"what was swept out of it and out of the list inside it", "project=" + plKitchen + "&scope=archived",
			[]string{"e1000120", "e1000121"}},
		{"everything in it", "project=" + plKitchen + "&scope=all",
			[]string{"e1000091", "e1000092", "e1000093", "e1000095", "e1000120", "e1000121"}},
		{"the list inside the project", "project=" + plContractors + "&scope=all", []string{"e1000095", "e1000121"}},
		// The area: its own task, its plain list, and its project's tasks.
		{"the area", "project=" + plHousehold, []string{"e1000071", "e1000081", "e1000091", "e1000095"}},
		{"the area's open tasks that cannot be worked yet", "project=" + plHousehold + "&available=false",
			[]string{"e1000092"}},
		{"what the area finished", "project=" + plHousehold + "&scope=done", []string{"e1000082", "e1000093"}},
		// e1000131 is the task of a project archived whole out of the area.
		{"what was swept out of the area", "project=" + plHousehold + "&scope=archived",
			[]string{"e1000107", "e1000120", "e1000121", "e1000131"}},
		{"everything in the area", "project=" + plHousehold + "&scope=all",
			[]string{"e1000071", "e1000081", "e1000082", "e1000091", "e1000092", "e1000093", "e1000095",
				"e1000107", "e1000120", "e1000121", "e1000131"}},
		{"the plain list beside the project", "project=" + plGarden, []string{"e1000081"}},
	} {
		answered := h.get("/api/v1/tasks?" + testCase.query)
		assertStatus(t, answered, 200)
		assertStrings(t, answered.ids(), testCase.want, testCase.name)
	}

	// The area's rollup stops at its project, so its open count is its own
	// tasks; the listing is the whole subtree. A row says which it is in.
	area := h.get("/api/v1/projects/" + plHousehold)
	assertStatus(t, area, 200)
	if got := area.dig("data", "open_count"); got != float64(2) {
		t.Errorf("the area's rollup open_count = %v, want 2", got)
	}
	rows := map[string]map[string]any{}
	for _, row := range h.get("/api/v1/tasks?project=" + plHousehold).rows() {
		id, _ := row["id"].(string)
		rows[id] = row
	}
	for id, want := range map[string]string{
		"e1000071": "Household", "e1000081": "Garden", "e1000091": "Kitchen refit", "e1000095": "Contractors",
	} {
		if got := rows[id]["project"]; got != want {
			t.Errorf("%s project = %v, want %s", id, got, want)
		}
	}
}

// The rows are the standard task resources: the limit chooses rows, it does
// not reshape them.
func TestListProjectRowsAreTheStandardResources(t *testing.T) {
	h := projectListingHarness(t)
	unlimited := map[string]map[string]any{}
	for _, row := range h.get("/api/v1/tasks?scope=all").rows() {
		id, _ := row["id"].(string)
		unlimited[id] = row
	}
	limited := h.get("/api/v1/tasks?scope=all&project=" + plRelaunch)
	assertStatus(t, limited, 200)
	if len(limited.rows()) == 0 {
		t.Fatal("the limited read answered nothing")
	}
	for _, row := range limited.rows() {
		id, _ := row["id"].(string)
		want, found := unlimited[id]
		if !found {
			t.Errorf("%s is not in the unlimited read", id)
			continue
		}
		if len(row) != len(want) {
			t.Errorf("%s has %d members, the unlimited row has %d", id, len(row), len(want))
		}
		for _, key := range []string{"title", "state", "source", "section_id", "parent_id", "project", "etag"} {
			if row[key] != want[key] {
				t.Errorf("%s.%s = %v, want %v", id, key, row[key], want[key])
			}
		}
	}

	// A task directly in the project and one in a list inside it both say
	// where they are; `project` stays the nearest container's title, as on
	// any read.
	rows := map[string]map[string]any{}
	for _, row := range h.get("/api/v1/tasks?project=" + plRelaunch).rows() {
		id, _ := row["id"].(string)
		rows[id] = row
	}
	if got := rows["e1000021"]["section_id"]; got != plRelaunch {
		t.Errorf("e1000021 section_id = %v, want %s", got, plRelaunch)
	}
	if got := rows["e1000021"]["project"]; got != "Website relaunch" {
		t.Errorf("e1000021 project = %v", got)
	}
	if got := rows["e1000031"]["section_id"]; got != plContent {
		t.Errorf("e1000031 section_id = %v, want %s", got, plContent)
	}

	// An empty project is an empty collection, not an absent one.
	empty := h.get("/api/v1/tasks?project=" + plOffice)
	assertStatus(t, empty, 200)
	if list, ok := empty.dig("data").([]any); !ok || len(list) != 0 {
		t.Errorf("an empty project answered %s", empty.Body)
	}
}

// "Nothing in this project" and "no such project" are different answers, and a
// value that cannot be an id is refused before the store is read.
func TestListProjectRefusesWhatIsNotALiveSection(t *testing.T) {
	h := projectListingHarness(t)
	for _, value := range []string{"", "xyz", "E1000020", "e100002", "e10000200", "Website%20relaunch", "L5", "%20"} {
		refused := h.get("/api/v1/tasks?project=" + value)
		assertError(t, refused, 422, "validation_failed")
		reasons := stringsOf(refused.dig("error", "details", "fields", "project"))
		assertStrings(t, reasons, []string{"must be a stable section id"}, "project="+value)
	}
	for name, id := range map[string]string{
		"an unknown id":              "0badc0de",
		"a task":                     "e1000021",
		"an archived task":           "e1000101",
		"a project archived whole":   plNewsletter,
		"an id only the archive has": "e1000113",
	} {
		for _, scope := range []string{"", "&scope=all", "&scope=archived"} {
			missing := h.get("/api/v1/tasks?project=" + id + scope)
			assertError(t, missing, 404, "not_found")
			if got := missing.dig("error", "details", "project"); got != id {
				t.Errorf("%s%s: details.project = %v, want %s", name, scope, got, id)
			}
			if got := missing.message(); got != "project does not identify a live section." {
				t.Errorf("%s%s: message = %q", name, scope, got)
			}
		}
	}
	// One section per request: a repeated parameter is malformed, like any
	// other repeated one.
	assertError(t, h.get("/api/v1/tasks?project="+plRelaunch+"&project="+plAnalytics), 400, "malformed_request")
	// Validation still comes first, so a bad scope on a good project is the
	// scope's refusal.
	assertError(t, h.get("/api/v1/tasks?scope=nope&project="+plRelaunch), 422, "validation_failed")
}

func TestMetaAdvertisesTheProjectFilter(t *testing.T) {
	h := projectListingHarness(t)
	if got := h.get("/api/v1/meta").dig("data", "capabilities", "project_filter"); got != true {
		t.Errorf("capabilities.project_filter = %v", got)
	}
}

// An archive written before v1.20.0 records no origin, so a `project` request
// over it places nothing. `meta.archived_without_origin` is how many archived
// tasks the request selected and could not place, so that answer is not read
// as "this project archived nothing".
func TestListProjectCountsArchivedTasksItCannotPlace(t *testing.T) {
	archive := regexp.MustCompile(`,"archived_parent":"[^"]*"`).
		ReplaceAllString(projectListingFile(t, "archive.jsonl"), "")
	h := newHarnessWith(t, projectListingFile(t, "tasks.jsonl"), archive, "")
	for _, testCase := range []struct {
		query string
		rows  int
		want  int
	}{
		{"project=" + plRelaunch + "&scope=archived", 0, 15},
		{"project=" + plRelaunch + "&scope=all", 13, 15},
		{"project=" + plGarden + "&scope=archived", 0, 15},
		// Nothing says a task came from the area or from the project inside
		// it either, so both report the same count beside their live rows.
		{"project=" + plHousehold + "&scope=all", 7, 15},
		{"project=" + plKitchen + "&scope=all", 4, 15},
		{"project=" + plRelaunch + "&scope=archived&text=registrars", 0, 1},
		{"project=" + plRelaunch + "&scope=all&state=CANCELLED", 1, 2},
		{"project=" + plRelaunch + "&scope=rejected", 1, 1},
		// `available=true` refines the answer to open work, which no archived
		// task is, so there is nothing left to place.
		{"project=" + plRelaunch + "&scope=all&available=true", 6, 0},
		// Scopes that do not read the archive, and a request with no project.
		{"project=" + plRelaunch, 6, 0},
		{"project=" + plRelaunch + "&scope=done", 4, 0},
		{"project=" + plRelaunch + "&scope=proposed", 1, 0},
		{"scope=archived", 15, 0},
		{"scope=all", 42, 0},
	} {
		answered := h.get("/api/v1/tasks?" + testCase.query)
		assertStatus(t, answered, 200)
		got, present := unplaced(answered)
		if len(answered.rows()) != testCase.rows || got != testCase.want || present != (testCase.want > 0) {
			t.Errorf("%s: %d rows, archived_without_origin %d (present %v); want %d rows, %d",
				testCase.query, len(answered.rows()), got, present, testCase.rows, testCase.want)
		}
		if _, ok := answered.dig("meta", "store_revision").(string); !ok {
			t.Errorf("%s: meta lost its store_revision: %s", testCase.query, answered.Body)
		}
	}

	// The fixture as shipped has one root with no origin beside the ones that
	// record theirs; a root swept from the top level is not counted, because
	// where it belongs is known.
	shipped := projectListingHarness(t)
	answered := shipped.get("/api/v1/tasks?scope=archived&project=" + plRelaunch)
	if got, _ := unplaced(answered); got != 1 || len(answered.rows()) != 7 {
		t.Errorf("shipped fixture: %d rows, archived_without_origin %d", len(answered.rows()), got)
	}
	if _, present := unplaced(shipped.get("/api/v1/tasks?scope=archived&text=sitemap&project=" + plRelaunch)); present {
		t.Error("a text the unplaced root does not match still reported it")
	}

	// The older layout — tasks kept under an archive section — is the default
	// harness fixture, and counts the same way.
	older := newHarness(t)
	if got, _ := unplaced(older.get("/api/v1/tasks?scope=all&project=" + fixWork)); got != 2 {
		t.Errorf("an archive section with no origin: archived_without_origin %d, want 2", got)
	}
}
