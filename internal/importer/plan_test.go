package importer

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

const libraryFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"INBOX","title":"Buy  STAMPS"}
{"type":"task","id":"aaaa0003","parent":"aaaa0001","state":"TODO","title":"Post the parcel"}
{"type":"section","id":"aaaa0004","title":"Projects"}
{"type":"section","id":"aaaa0005","parent":"aaaa0004","title":"Garden Shed"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"TODO","title":"Clear out the shed"}
{"type":"section","id":"aaaa0007","parent":"aaaa0004","title":"Old","state":"DONE","closed":"2026-01-01"}
`

func libraryOf(t *testing.T, live string) Library {
	t.Helper()
	parsed := record.Parse([]byte(live))
	if !parsed.OK() {
		t.Fatalf("fixture: %+v", parsed.Errors)
	}
	return Library{Live: parsed.Records, Revision: "s1.fixture"}
}

func minter() func() string {
	counter := 0
	return func() string {
		counter++
		return fmt.Sprintf("bbbb%04x", counter)
	}
}

// built applies a selection and returns the new file text, which must be a
// valid store with every existing line still present and in order.
func built(t *testing.T, plan *Plan, lib Library, selection Selection) (*Build, string) {
	t.Helper()
	build, refusal := plan.Build(selection, lib.Live, minter())
	if refusal != nil {
		t.Fatalf("build refused: %+v", refusal)
	}
	text, err := record.Dump(build.Records)
	if err != nil {
		t.Fatal(err)
	}
	if result := check.CheckText([]byte(text)); !result.OK() {
		t.Fatalf("invalid store: %+v\n%s", result.Errors, text)
	}
	return build, text
}

func outline(text string) string {
	out := []string{}
	for _, row := range record.Parse([]byte(text)).Records {
		if row.String("type") == "meta" {
			continue
		}
		out = append(out, row.String("id")+"<"+row.String("parent")+" "+row.String("title"))
	}
	return strings.Join(out, "\n")
}

func duplicates(proposal Proposal) string {
	out := []string{}
	for _, item := range proposal.Items {
		if item.Duplicate == nil {
			continue
		}
		out = append(out, item.Ref+":"+item.Duplicate.Of+"/"+item.Duplicate.Reason+"="+text(item.Duplicate.MatchedID)+text(item.Duplicate.MatchedRef))
	}
	return strings.Join(out, " ")
}

func TestDuplicatesByTitleUnderTheSameParent(t *testing.T) {
	lib := libraryOf(t, libraryFixture)
	plain := mustPreview(t, fixture(t, "plain.txt"), Options{Format: FormatText}, lib)
	// "Buy stamps" and "Post the parcel" are in the Inbox already; the subtask
	// under the matched parent is new, and so is the last line.
	if got := duplicates(plain.Proposal); got != "1:library/title=aaaa0002 2:library/title=aaaa0003" {
		t.Fatalf("duplicates %q", got)
	}
	if counts := plain.Proposal.Counts; counts.Duplicates != 2 || counts.DuplicatesInLibrary != 2 || counts.WillCreate != 2 {
		t.Fatalf("counts %+v", counts)
	}
	build, text := built(t, plain, lib, Selection{})
	want := `aaaa0001< Inbox
aaaa0002<aaaa0001 Buy  STAMPS
aaaa0003<aaaa0001 Post the parcel
bbbb0001<aaaa0003 Weigh it first
bbbb0002<aaaa0001 Return the library books
aaaa0004< Projects
aaaa0005<aaaa0004 Garden Shed
aaaa0006<aaaa0005 Clear out the shed
aaaa0007<aaaa0004 Old`
	if outline(text) != want {
		t.Fatalf("outline:\n%s", outline(text))
	}
	if len(build.Skipped) != 2 || build.Skipped[0].Reason != SkipDuplicate || len(build.Headings) != 0 {
		t.Fatalf("skipped %+v", build.Skipped)
	}

	// Keeping duplicates creates them beside the originals.
	_, kept := built(t, plain, lib, Selection{Duplicates: "keep"})
	if !strings.Contains(outline(kept), "bbbb0001<aaaa0001 Buy stamps\nbbbb0002<aaaa0001 Post the parcel\nbbbb0003<bbbb0002 Weigh it first") {
		t.Fatalf("kept:\n%s", outline(kept))
	}

	// A project of the same name takes the new tasks; it is never duplicated,
	// whichever way duplicates are handled. A closed one is not reused.
	paper := mustPreview(t, fixture(t, "outline.taskpaper"), Options{}, lib)
	if got := duplicates(paper.Proposal); got != "1:library/title=aaaa0005 2:library/title=aaaa0006" {
		t.Fatalf("duplicates %q", got)
	}
	for _, selection := range []Selection{{}, {Duplicates: "keep"}} {
		build, text := built(t, paper, lib, selection)
		if strings.Count(text, `"title":"Garden shed"`) != 0 || build.Skipped[0].Reason != SkipMerged {
			t.Fatalf("the project was duplicated: %+v\n%s", build.Skipped, text)
		}
		if !strings.Contains(outline(text), "<aaaa0005 Oil the hinges") {
			t.Fatalf("new tasks did not join the existing project:\n%s", outline(text))
		}
	}
	old := mustPreview(t, []byte("# Old\n- [ ] Sweep\n"), Options{}, lib)
	if _, text := built(t, old, lib, Selection{}); duplicates(old.Proposal) != "" || !strings.Contains(outline(text), "bbbb0001<aaaa0004 Old\nbbbb0002<bbbb0001 Sweep") {
		t.Fatalf("a closed project was reused:\n%s", outline(text))
	}
}

// Two tasks with the same title in one file are usually two tasks: "Call
// Sam" on Monday's list and again on Friday's. They are not copies of each
// other. A copy is a task the library already has, or the same source id
// seen twice.
func TestSameTitledTasksInOneFileAreDistinct(t *testing.T) {
	todoist := mustPreview(t, fixture(t, "todoist-project.csv"), Options{}, Library{})
	if todoist.Proposal.Items[5].Title != todoist.Proposal.Items[10].Title {
		t.Fatal("the fixture no longer has two rows with one title")
	}
	if got := duplicates(todoist.Proposal); got != "" || todoist.Proposal.Counts.DuplicatesInFile != 0 || todoist.Proposal.Counts.WillCreate != 11 {
		t.Fatalf("duplicates %q counts %+v", got, todoist.Proposal.Counts)
	}
	// Each still has its own source identifier, so a second import finds
	// each one again and neither is taken for the other.
	if *todoist.Proposal.Items[5].SourceID == *todoist.Proposal.Items[10].SourceID {
		t.Fatal("two rows share a source identifier")
	}
	twice := []byte("- Call Sam\n- Call Sam\n")
	plan := mustPreview(t, twice, Options{}, Library{})
	build, text := built(t, plan, Library{}, Selection{})
	if len(build.Created) != 2 || len(build.Skipped) != 0 {
		t.Fatalf("build %+v", build)
	}
	if got := duplicates(mustPreview(t, twice, Options{}, libraryOf(t, text)).Proposal); got != "1:library/source_id=bbbb0002 2:library/source_id=bbbb0003" {
		t.Fatalf("a second import: %q\n%s", got, text)
	}

	// The same source id twice is the same item twice.
	ids := mustPreview(t, []byte(`{"format":"tasks-import/1","items":[{"id":"x","title":"One"},{"id":"x","title":"Renamed"},{"title":"One"}]}`), Options{}, Library{})
	if got := duplicates(ids.Proposal); got != "2:file/source_id=1" {
		t.Fatalf("duplicates %q", got)
	}
	if build, _ := built(t, ids, Library{}, Selection{}); len(build.Created) != 2 || len(build.Skipped) != 1 {
		t.Fatalf("build %+v", build)
	}

	// A task the library already has is a copy however often the file has it.
	lib := libraryOf(t, libraryFixture)
	if got := duplicates(mustPreview(t, []byte("- buy stamps\n- Buy stamps\n"), Options{}, lib).Proposal); got != "1:library/title=aaaa0002 2:library/title=aaaa0002" {
		t.Fatalf("against the library: %q", got)
	}

	// Two projects of one name are one project: the second joins the first.
	projects := mustPreview(t, []byte("# Chores\n- [ ] sweep\n# Chores\n- [ ] sweep\n"), Options{}, Library{})
	if got := duplicates(projects.Proposal); got != "3:file/title=1" {
		t.Fatalf("projects: %q", got)
	}
	if _, text := built(t, projects, Library{}, Selection{}); !strings.HasSuffix(outline(text), "bbbb0002<bbbb0001 Chores\nbbbb0003<bbbb0002 sweep\nbbbb0004<bbbb0002 sweep") {
		t.Fatalf("projects:\n%s", outline(text))
	}
}

func TestSelection(t *testing.T) {
	lib := libraryOf(t, libraryFixture)
	plan := mustPreview(t, fixture(t, "reminders.json"), Options{}, lib)
	cases := []struct {
		name      string
		selection Selection
		created   string
		skipped   string
	}{
		{"everything", Selection{}, "1 2 3 4 5 6 7 8 9 10 11 12 13", ""},
		{"without completed", Selection{Completed: "exclude"}, "1 2 3 4 5 7 9 10 11 12 13", "6:completed 8:completed"},
		{"chosen items keep their place and bring their parents", Selection{Refs: []string{"1", "3", "9"}}, "1 3 7+ 9",
			"2:not_selected 4:not_selected 5:not_selected 6:not_selected 8:not_selected 10:not_selected 11:not_selected 12:not_selected 13:not_selected"},
		{"flat leaves the parents behind", Selection{Refs: []string{"1", "3", "9"}, Ancestors: "flat"}, "1 3 9!",
			"2:not_selected 4:not_selected 5:not_selected 6:not_selected 7:not_selected 8:not_selected 10:not_selected 11:not_selected 12:not_selected 13:not_selected"},
		{"a project with nothing left in it is not created", Selection{Refs: []string{"4", "6"}, Completed: "exclude"}, "",
			"1:not_selected 2:not_selected 3:not_selected 4:empty_project 5:not_selected 6:completed 7:not_selected 8:not_selected 9:not_selected 10:not_selected 11:not_selected 12:not_selected 13:not_selected"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			build, _ := built(t, plan, lib, test.selection)
			created, skipped := []string{}, []string{}
			for _, entry := range build.Created {
				mark := ""
				if entry.Carried {
					mark += "+"
				}
				if entry.Detached {
					mark += "!"
				}
				created = append(created, entry.Ref+mark)
			}
			for _, entry := range build.Skipped {
				skipped = append(skipped, entry.Ref+":"+entry.Reason)
			}
			if strings.Join(created, " ") != test.created || strings.Join(skipped, " ") != test.skipped {
				t.Fatalf("created %v\nskipped %v", created, skipped)
			}
		})
	}
	for _, selection := range []Selection{{Refs: []string{"99"}}, {Duplicates: "merge"}, {Completed: "maybe"}, {Ancestors: "some"}} {
		if _, refusal := plan.Build(selection, lib.Live, minter()); refusal == nil || refusal.Code != RefusalInvalidOptions {
			t.Errorf("%+v: refusal %+v", selection, refusal)
		}
	}
}

// A new project whose only new task belongs under a task that already exists
// elsewhere is not created empty, and neither is a heading made only for it.
func TestAProjectLeftWithNothingIsNotCreated(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"Plan the trip","body":"`+SourceLine("2026-12-01", FormatJSON, hashKey(FormatJSON, "id", "trip"))+`"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"Travel","children":[{"id":"trip","title":"Plan the trip","children":[{"id":"bags","title":"Pack the bags"}]}]}]}`)
	plan := mustPreview(t, source, Options{}, lib)
	build, text := built(t, plan, lib, Selection{})
	if len(build.Created) != 1 || build.Created[0].ParentID != "aaaa0002" || len(build.Headings) != 0 || strings.Contains(text, "Travel") {
		t.Fatalf("created %+v headings %+v\n%s", build.Created, build.Headings, text)
	}
	reasons := []string{}
	for _, skipped := range build.Skipped {
		reasons = append(reasons, skipped.Ref+":"+skipped.Reason)
	}
	if strings.Join(reasons, " ") != "1:empty_project 2:duplicate" || plan.Proposal.Counts.WillCreate != 1 {
		t.Fatalf("skipped %v, will create %d", reasons, plan.Proposal.Counts.WillCreate)
	}
}

func TestDestination(t *testing.T) {
	lib := libraryOf(t, libraryFixture)
	source := fixture(t, "checklist.md")

	// With no library at all the two default headings are created by apply
	// and only named by preview.
	empty := mustPreview(t, source, Options{}, Library{})
	if destination := empty.Proposal.Destination; !destination.Default || destination.Tasks.Exists || destination.Projects.ID != nil || destination.Projects.Title != "Projects" {
		t.Fatalf("destination %+v", destination)
	}
	build, text := built(t, empty, Library{}, Selection{})
	if len(build.Headings) != 1 || build.Headings[0].Title != "Projects" || !strings.HasPrefix(text, `{"type":"meta","version":2}`+"\n") {
		t.Fatalf("headings %+v\n%s", build.Headings, text)
	}

	into := mustPreview(t, source, Options{Into: "aaaa0005"}, lib)
	if destination := into.Proposal.Destination; destination.Default || *destination.Tasks.ID != "aaaa0005" || destination.Tasks.Title != "Garden Shed" {
		t.Fatalf("destination %+v", destination)
	}
	_, text = built(t, into, lib, Selection{})
	if !strings.Contains(outline(text), "aaaa0006<aaaa0005 Clear out the shed\nbbbb0001<aaaa0005 Kitchen refit\nbbbb0002<bbbb0001 Choose the worktop") {
		t.Fatalf("outline:\n%s", outline(text))
	}
	for _, id := range []string{"aaaa0002", "ffff0000", "nope", "aaaa0007"} {
		if _, refusal := Preview(source, Options{Into: id}, testEnv, lib); refusal == nil || refusal.Code != RefusalUnknownDestination {
			t.Errorf("into %s: refusal %+v", id, refusal)
		}
	}
}

func TestLimitsRefuseRatherThanTruncate(t *testing.T) {
	big := make([]byte, MaxSourceBytes+1)
	for index := range big {
		big[index] = 'a'
	}
	if _, refusal := Preview(big, Options{Format: FormatText}, testEnv, Library{}); refusal == nil || refusal.Code != RefusalTooLarge {
		t.Fatalf("size: %+v", refusal)
	}
	if _, refusal := Preview(big[:MaxSourceBytes], Options{Format: FormatText}, testEnv, Library{}); refusal != nil {
		t.Fatalf("a file exactly at the limit was refused: %+v", refusal)
	}
	many := strings.Repeat("- [ ] task\n", MaxItems+1)
	if _, refusal := Preview([]byte(many), Options{}, testEnv, Library{}); refusal == nil || refusal.Code != RefusalTooManyItems {
		t.Fatalf("items: %+v", refusal)
	}
	if plan := mustPreview(t, []byte(many[:len("- [ ] task\n")*MaxItems]), Options{}, Library{}); plan.Proposal.Counts.Items != MaxItems {
		t.Fatalf("a file exactly at the limit: %+v", plan.Proposal.Counts)
	}
	deep := "- one\n  - two\n    - three\n      - four\n        - five\n"
	_, refusal := Preview([]byte(deep), Options{}, testEnv, Library{})
	if refusal == nil || refusal.Code != RefusalTooDeep || refusal.Line != 5 || !strings.Contains(refusal.Message, `"five"`) {
		t.Fatalf("depth: %+v", refusal)
	}
	if plan := mustPreview(t, []byte(deep[:strings.Index(deep, "        - five")]), Options{}, Library{}); plan.Proposal.Counts.Items != 4 {
		t.Fatal("four levels were refused")
	}
	// Nesting that only becomes too deep by merging into existing tasks is
	// refused too, at preview and at apply.
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"one"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"TODO","title":"deep"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"TODO","title":"deeper"}
`)
	source := []byte("- deeper\n  - a\n    - b\n")
	if _, refusal := Preview(source, Options{Into: "aaaa0001"}, testEnv, lib); refusal != nil {
		t.Fatalf("an unrelated title was treated as a merge: %+v", refusal)
	}
	source = []byte("- one\n  - deep\n    - deeper\n      - a\n        - b\n")
	shallow := testEnv
	shallow.MaxDepth = 5
	if _, refusal := Preview(source, Options{}, shallow, lib); refusal != nil {
		t.Fatalf("within the limit: %+v", refusal)
	}
	if _, refusal := Preview(source, Options{}, testEnv, lib); refusal == nil || refusal.Code != RefusalTooDeep {
		t.Fatalf("merged depth: %+v", refusal)
	}
}

func TestTokenBindsEveryInput(t *testing.T) {
	source := []byte("- [ ] a\n")
	base := Token(source, Options{}, testEnv, "s1.a")
	if !strings.HasPrefix(base, "i3.") || len(base) != 67 || base != Token(source, Options{}, testEnv, "s1.a") {
		t.Fatalf("token %q", base)
	}
	tomorrow, shallow, elsewhere := testEnv, testEnv, testEnv
	tomorrow.Today = tomorrow.Today.AddDays(1)
	shallow.MaxDepth = 3
	elsewhere.Timezone = "Asia/Tokyo"
	others := map[string]string{
		"source":   Token([]byte("- [ ] a \n"), Options{}, testEnv, "s1.a"),
		"format":   Token(source, Options{Format: FormatText}, testEnv, "s1.a"),
		"into":     Token(source, Options{Into: "aaaa0001"}, testEnv, "s1.a"),
		"columns":  Token(source, Options{Columns: map[string]string{"title": "x"}}, testEnv, "s1.a"),
		"order":    Token(source, Options{DateOrder: "dmy"}, testEnv, "s1.a"),
		"revision": Token(source, Options{}, testEnv, "s1.b"),
		"day":      Token(source, Options{}, tomorrow, "s1.a"),
		"depth":    Token(source, Options{}, shallow, "s1.a"),
		"zone":     Token(source, Options{}, elsewhere, "s1.a"),
	}
	seen := map[string]string{base: "base"}
	for name, token := range others {
		if previous, clash := seen[token]; clash {
			t.Errorf("%s produced the same token as %s", name, previous)
		}
		seen[token] = name
	}
	plan := mustPreview(t, source, Options{}, Library{Revision: "s1.a"})
	if plan.Proposal.Token != base {
		t.Fatal("the proposal carries a different token")
	}
}

func TestPreviewIsDeterministic(t *testing.T) {
	render := func(name string) string {
		raw, err := json.Marshal(mustPreview(t, fixture(t, name), Options{}, Library{}).Proposal)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, name := range []string{"todoist-project.csv", "reminders.json", "untitled.json", "todos.ics", "generic.csv", "checklist.md"} {
		first := render(name)
		for round := 0; round < 5; round++ {
			if render(name) != first {
				t.Fatalf("%s: two previews of the same bytes differ", name)
			}
		}
	}
}

// Two projects of one name under one parent are one project, and that holds
// one level down as well: when the second project joins the first, a project
// inside it joins the project of the same name inside the first, instead of
// standing beside it as a second project with the same name. The fuzz run
// found this by importing a part of such a file and then the whole, which
// gave one project where importing it at once gave two.
func TestProjectsInsideProjectsThatAreOneProjectAreOneProject(t *testing.T) {
	source := []byte("# House\n## Garden\n- Mow\n# House\n## Garden\n- Rake\n## Shed\n- Sweep\n")
	lib := libraryOf(t, libraryFixture)
	plan := mustPreview(t, source, Options{Format: FormatText}, lib)
	if got := duplicates(plan.Proposal); got != "4:file/title=1 5:file/title=2" {
		t.Fatalf("duplicates: %q", got)
	}
	_, text := built(t, plan, lib, Selection{})
	want := "bbbb0001<aaaa0004 House\nbbbb0002<bbbb0001 Garden\nbbbb0003<bbbb0002 Mow\nbbbb0004<bbbb0002 Rake\nbbbb0005<bbbb0001 Shed\nbbbb0006<bbbb0005 Sweep"
	if got := outline(text); !strings.HasSuffix(got, want) {
		t.Fatalf("outline:\n%s\nwant it to end:\n%s", got, want)
	}
}
