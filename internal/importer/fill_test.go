package importer

import (
	"sort"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/check"
	"github.com/marcus/tasks/internal/record"
)

// applied previews a source with a selection against a library given as text,
// applies it, and returns the proposal, the build and the new library text.
func applied(t *testing.T, source []byte, options Options, live string, selection Selection) (Proposal, *Build, string) {
	t.Helper()
	lib := libraryOf(t, live)
	plan := planned(t, source, options, lib, selection)
	build, text := builtAgain(t, plan, lib, selection)
	return plan.Proposal, build, text
}

// builtAgain is built for a library an import has already written to: it
// mints ids no record of that library has, as the store does.
func builtAgain(t *testing.T, plan *Plan, lib Library, selection Selection) (*Build, string) {
	t.Helper()
	taken := map[string]bool{}
	for _, row := range lib.Live {
		taken[row.String("id")] = true
	}
	next := minter()
	build, refusal := plan.Build(selection, lib.Live, func() string {
		for {
			if id := next(); !taken[id] {
				return id
			}
		}
	})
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

// substance is every task and project of a library without what differs
// between two imports of the same thing: ids, parents and order.
func substance(text string) string {
	out := []string{}
	for _, row := range record.Parse([]byte(text)).Records {
		if row.String("type") == "meta" {
			continue
		}
		line := []string{}
		for _, key := range []string{"type", "state", "priority", "title", "tags", "scheduled", "scheduled_time", "deadline", "deadline_time", "recur", "closed", "links", "body"} {
			if raw, held := row.Get(key); held {
				line = append(line, key+"="+string(raw))
			}
		}
		out = append(out, strings.Join(line, " "))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func titled(t *testing.T, text, title string) record.Record {
	t.Helper()
	for _, row := range record.Parse([]byte(text)).Records {
		if row.String("title") == title {
			return row
		}
	}
	t.Fatalf("no %q in\n%s", title, text)
	return record.Record{}
}

// fills is every item that fills a container, as ref>id sets[...] kept[...].
func fills(proposal Proposal) string {
	out := []string{}
	for _, item := range proposal.Items {
		if item.Fills != nil {
			out = append(out, item.Ref+">"+item.Fills.ID+" sets["+strings.Join(item.Fills.Sets, ",")+"] kept["+strings.Join(item.Fills.Kept, ",")+"]")
		}
	}
	return strings.Join(out, "\n")
}

// replaced is a library text with one record's line changed, the way a person
// changes a task between two imports.
func replaced(t *testing.T, text, title string, change func(row *record.Record)) string {
	t.Helper()
	rows := record.Parse([]byte(text)).Records
	found := false
	for index := range rows {
		if rows[index].String("title") == title {
			change(&rows[index])
			found = true
		}
	}
	if !found {
		t.Fatalf("no %q to change", title)
	}
	out, err := record.Dump(rows)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The finding this guards: part of a file is imported, and a parent that was
// not chosen comes along as a container with its title only. Importing the
// whole file afterwards used to find that container by its source line, call
// the parent a duplicate and skip it, so the parent's priority, deadline,
// tags, notes and repeat never arrived and nothing said so. A container is a
// placeholder the importer made: the later import fills it in.
func TestALaterImportFillsInWhatWasBroughtAlong(t *testing.T) {
	source := fixture(t, "todoist-project.csv")
	first, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2", "5"}})
	if got := first.Items[0].Outcome; got.Action != ActionCarry || text(got.State) != "INBOX" {
		t.Fatalf("the parent was not carried: %+v", got)
	}
	if got := first.Items[3].Outcome; got.Action != ActionCarry || got.State != nil {
		t.Fatalf("the project was not carried: %+v", got)
	}
	beds := titled(t, partly, "Plan the garden beds")
	if beds.Has("priority") || beds.Has("deadline") || beds.Has("tags") || !strings.HasSuffix(beds.String("body"), containerEnding+".") {
		t.Fatalf("a carried parent holds more than its title: %s", partly)
	}

	lib := libraryOf(t, partly)
	plan := planned(t, source, Options{}, lib, Selection{})
	proposal := plan.Proposal
	// The deadline makes it more than an Inbox item, so the state is set too.
	want := "1>" + beds.String("id") + " sets[state,priority,tags,deadline,notes] kept[]\n" +
		"4>" + titled(t, partly, "Weekly chores").String("id") + " sets[notes] kept[]"
	if got := fills(proposal); got != want {
		t.Fatalf("fills:\n%s\nwant:\n%s", got, want)
	}
	// Neither is a duplicate, and what is said of each is what is written.
	if got := duplicates(proposal); got != "2:library/source_id="+titled(t, partly, "Measure the plot").String("id")+
		" 5:library/source_id="+titled(t, partly, "Water the tomatoes").String("id") {
		t.Fatalf("duplicates: %s", got)
	}
	if outcome := proposal.Items[0].Outcome; outcome.Action != ActionFill || text(outcome.State) != "TODO" || outcome.Under != nil || outcome.Reason != nil {
		t.Fatalf("outcome of the parent: %+v", outcome)
	}
	if counts := proposal.Counts; counts.WillFill != 2 || counts.WillCreate != counts.Items-4 || counts.Duplicates != 2 {
		t.Fatalf("counts %+v", counts)
	}

	build, whole := builtAgain(t, plan, lib, Selection{})
	if len(build.Filled) != 2 || build.Filled[0].Ref != "1" || build.Filled[0].Kind != "task" || build.Filled[1].Kind != "project" ||
		strings.Join(build.Filled[0].Sets, ",") != "state,priority,tags,deadline,notes" || len(build.Created) != proposal.Counts.WillCreate {
		t.Fatalf("filled %+v", build.Filled)
	}
	beds = titled(t, whole, "Plan the garden beds")
	if beds.String("priority") != "A" || beds.String("deadline") != "2027-03-14" || beds.String("state") != "TODO" ||
		beds.String("body") != SourceLine("2026-12-12", FormatTodoist, strings.TrimPrefix(*proposal.Items[0].SourceID, "todoist:"))+
			"\nSketch the layout first.\nAsk at the nursery about soil." {
		t.Fatalf("the parent was not filled in:\n%s", whole)
	}
	if chores := titled(t, whole, "Weekly chores"); chores.String("body") != "Things that repeat." {
		t.Fatalf("the project was not filled in:\n%s", whole)
	}
	// The container is filled where it stands: every line that was there is
	// still there, in order, and only the two filled lines differ.
	before, after := strings.Split(strings.TrimSpace(partly), "\n"), strings.Split(strings.TrimSpace(whole), "\n")
	position, changed := 0, 0
	for _, line := range before {
		id := record.Parse([]byte(line)).Records[0].String("id")
		for position < len(after) && (id == "" || !strings.Contains(after[position], `"id":"`+id+`"`)) && after[position] != line {
			position++
		}
		if position == len(after) {
			t.Fatalf("a line went missing or moved: %s", line)
		}
		if after[position] != line {
			changed++
		}
	}
	if changed != 2 {
		t.Fatalf("%d existing lines changed, want the 2 filled ones", changed)
	}

	// Part and then the rest is the whole: the same tasks and projects, with
	// the same fields, as importing everything at once.
	_, _, atOnce := applied(t, source, Options{}, libraryFixture, Selection{})
	if substance(whole) != substance(atOnce) {
		t.Fatalf("part and then the rest differs from the whole:\n%s\n\nat once:\n%s", substance(whole), substance(atOnce))
	}

	// Once filled, it is an imported task like any other: a third import
	// finds everything and writes nothing.
	again := planned(t, source, Options{}, libraryOf(t, whole), Selection{})
	if got := again.Proposal.Counts; got.WillFill != 0 || got.WillCreate != 0 || fills(again.Proposal) != "" {
		t.Fatalf("a filled container is filled again: %+v", got)
	}
}

const tripSource = `{"format":"tasks-import/1","items":[
	{"id":"trip","title":"Plan the trip","priority":1,"notes":"Ask about dates.","tags":["travel"],
	 "start":{"date":"2027-01-10"},"due":{"date":"2027-02-01"},"recurrence":[{"frequency":"yearly"}],
	 "links":[{"url":"https://example.com/trip"}],
	 "children":[{"id":"bags","title":"Pack the bags"}]},
	{"kind":"project","title":"House","notes":"Jobs.","children":[{"id":"gate","title":"Fix the gate"}]}]}`

// What a person set on a container after it was brought along is theirs. The
// file's value for that field is reported on the item, as a loss with the
// reason, and is never written over the person's.
func TestFillingKeepsWhatWasSetSince(t *testing.T) {
	source := []byte(tripSource)
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2", "4"}})
	marker := titled(t, partly, "Plan the trip").String("body")
	theirs := replaced(t, partly, "Plan the trip", func(row *record.Record) {
		row.SetString("title", "Plan the big trip")
		row.SetString("state", "NEXT")
		row.SetString("priority", "B")
		row.Set("tags", record.RawStrings([]string{"@phone"}))
		row.SetString("deadline", "2027-03-03")
		row.SetString("body", marker+"\nMy own note.")
	})
	theirs = replaced(t, theirs, "House", func(row *record.Record) {
		row.SetString("body", row.String("body")+"\nMine.")
	})

	lib := libraryOf(t, theirs)
	plan := planned(t, source, Options{}, lib, Selection{})
	trip := plan.Proposal.Items[0]
	if got := fills(plan.Proposal); got != "1>bbbb0001 sets[scheduled,links] kept[title,priority,tags,deadline,recurrence,notes]\n3>bbbb0003 sets[] kept[notes]" {
		t.Fatalf("fills:\n%s", got)
	}
	losses := map[string]Loss{}
	for _, loss := range trip.Losses {
		losses[loss.Field] = loss
	}
	for field, value := range map[string]string{"title": "Plan the trip", "priority": "A", "tags": "travel", "deadline": "2027-02-01", "notes": "Ask about dates."} {
		loss, reported := losses[field]
		if !reported || loss.Value != value || loss.Kind != LossDropped || !strings.Contains(loss.Reason, "after it was brought along") {
			t.Fatalf("%s: the file's value is not reported as not applied: %+v", field, trip.Losses)
		}
	}
	if !strings.Contains(losses["recurrence"].Reason, "a repeat is counted from the task's dates") ||
		!strings.Contains(losses["priority"].Reason, "priority B") || !strings.Contains(losses["deadline"].Reason, "2027-03-03") {
		t.Fatalf("the reasons do not say what the task holds: %+v", trip.Losses)
	}
	if plan.Proposal.Counts.ItemsWithLosses == 0 {
		t.Fatal("the kept values are not counted as losses")
	}

	_, whole := builtAgain(t, plan, lib, Selection{})
	row := titled(t, whole, "Plan the big trip")
	if row.String("state") != "NEXT" || row.String("priority") != "B" || row.String("deadline") != "2027-03-03" || row.Has("recur") ||
		strings.Join(record.DecodeStrings(mustGet(row, "tags")), ",") != "@phone" ||
		row.String("scheduled") != "2027-01-10" || !strings.Contains(string(mustGet(row, "links")), "example.com/trip") ||
		row.String("body") != SourceLine("2026-12-12", FormatJSON, hashKey(FormatJSON, "id", "trip"))+"\nMy own note." {
		t.Fatalf("a value the person set was written over, or one they did not set was left out:\n%s", whole)
	}
	if house := titled(t, whole, "House"); house.String("body") != "Mine." {
		t.Fatalf("project notes: %q", house.String("body"))
	}

	// A value the person set that is the file's own value is not a loss.
	same := replaced(t, partly, "Plan the trip", func(row *record.Record) { row.SetString("priority", "A") })
	plan = planned(t, source, Options{}, libraryOf(t, same), Selection{})
	if got := fills(plan.Proposal); !strings.HasPrefix(got, "1>bbbb0001 sets[state,tags,scheduled,deadline,recurrence,links,notes] kept[]") {
		t.Fatalf("an equal value: %s", got)
	}
}

// The state follows the file only from the states a container is created
// in, and a record the checker would refuse is never what filling makes.
func TestFillingSettlesTheState(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[
		{"id":"done","title":"Finished parent","completed":true,"completed_at":"2026-11-01","children":[{"id":"a","title":"Open child"}]},
		{"id":"dated","title":"Dated parent","due":{"date":"2027-02-01"},"children":[{"id":"b","title":"Other child"}]},
		{"id":"both","title":"Two dates","start":{"date":"2027-01-10"},"due":{"date":"2027-02-01"},"children":[{"id":"c","title":"Third child"}]}]}`)
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2", "4", "6"}})
	for _, title := range []string{"Finished parent", "Dated parent", "Two dates"} {
		if state := titled(t, partly, title).String("state"); state != "INBOX" {
			t.Fatalf("%s was carried as %s", title, state)
		}
	}

	// Finished in the file: closed on the file's day. Given a date: no
	// longer an Inbox item, which is what a date on one means.
	proposal, _, whole := applied(t, source, Options{}, partly, Selection{})
	if row := titled(t, whole, "Finished parent"); row.String("state") != "DONE" || row.String("closed") != "2026-11-01" {
		t.Fatalf("finished parent:\n%s", whole)
	}
	if row := titled(t, whole, "Dated parent"); row.String("state") != "TODO" || row.String("deadline") != "2027-02-01" {
		t.Fatalf("dated parent:\n%s", whole)
	}
	if got := fills(proposal); !strings.Contains(got, "sets[state]") || !strings.Contains(got, "sets[state,deadline]") ||
		text(proposal.Items[0].Outcome.State) != "DONE" || text(proposal.Items[2].Outcome.State) != "TODO" {
		t.Fatalf("fills:\n%s", got)
	}

	// Finished items left out: the container is not this import's to fill.
	proposal, build, same := applied(t, source, Options{}, partly, Selection{Completed: "exclude"})
	if outcome := proposal.Items[0].Outcome; outcome.Action != ActionSkip || text(outcome.Reason) != SkipCompleted || len(build.Filled) != 2 ||
		titled(t, same, "Finished parent").String("body") != titled(t, partly, "Finished parent").String("body") {
		t.Fatalf("a finished item was filled in though finished items were excluded: %+v", outcome)
	}

	// A state a person chose stays, and so does a task handed to someone.
	moved := replaced(t, partly, "Finished parent", func(row *record.Record) { row.SetString("state", "WAITING") })
	proposal, _, whole = applied(t, source, Options{}, moved, Selection{})
	if row := titled(t, whole, "Finished parent"); row.String("state") != "WAITING" || row.Has("closed") || !strings.Contains(fills(proposal), "kept[state]") {
		t.Fatalf("a chosen state was written over:\n%s", whole)
	}

	// A lead time stands beside one date. The file's second date would make
	// a record the checker refuses, so it is reported and not set.
	led := replaced(t, partly, "Two dates", func(row *record.Record) {
		row.SetString("state", "TODO")
		row.SetString("deadline", "2027-02-01")
		row.SetString("lead", "3d")
	})
	proposal, _, whole = applied(t, source, Options{}, led, Selection{})
	if row := titled(t, whole, "Two dates"); row.Has("scheduled") || row.String("lead") != "3d" || !strings.Contains(fills(proposal), "sets[] kept[scheduled]") {
		t.Fatalf("a second date was set beside a lead time:\n%s\n%s", whole, fills(proposal))
	}
}

// Filling in is part of importing the item, so it happens only when the item
// is chosen, and whatever is asked of duplicates: the container is not a copy.
func TestFillingFollowsTheSelection(t *testing.T) {
	source := []byte(tripSource)
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2", "4"}})

	proposal, build, same := applied(t, source, Options{}, partly, Selection{Refs: []string{"2", "4"}})
	if got := outcomes(proposal); got != "1 skip(not_selected)\n2 skip(duplicate)\n3 skip(not_selected)\n4 skip(duplicate)" ||
		proposal.Items[0].Fills == nil || proposal.Counts.WillFill != 0 || len(build.Filled) != 0 || same != partly {
		t.Fatalf("an item that was not chosen was filled in:\n%s", got)
	}

	proposal, build, whole := applied(t, source, Options{}, partly, Selection{Refs: []string{"1"}, Duplicates: "keep"})
	if got := outcomes(proposal); got != "1 fill\n2 skip(not_selected)\n3 skip(not_selected)\n4 skip(not_selected)" ||
		len(build.Created) != 0 || len(build.Filled) != 1 || titled(t, whole, "Plan the trip").String("priority") != "A" ||
		strings.Count(whole, "Plan the trip") != 1 {
		t.Fatalf("keeping duplicates made a second task of a container:\n%s\n%s", got, whole)
	}
}

// What a person has closed, archived or put out of use is theirs, container
// or not: the item is a duplicate like any other, the proposal says which of
// the three it is, and nothing is filled in.
func TestAContainerThePersonFinishedIsADuplicate(t *testing.T) {
	source := []byte(tripSource)
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2"}})
	marker := titled(t, partly, "Plan the trip").String("body")

	closed := replaced(t, partly, "Plan the trip", func(row *record.Record) {
		row.SetString("state", "DONE")
		row.SetString("closed", "2026-12-12")
	})
	proposed := replaced(t, partly, "Plan the trip", func(row *record.Record) { row.SetString("state", "PROPOSED") })
	for _, test := range []struct{ name, live, archive, want string }{
		{"closed", closed, "", ContainerClosed},
		{"unavailable", proposed, "", ContainerUnavailable},
		{"archived", libraryFixture, `{"type":"meta","version":2}` + "\n" +
			`{"type":"task","id":"cccc0001","state":"DONE","closed":"2026-12-12","title":"Plan the trip","body":"` + marker + `"}` + "\n", ContainerArchived},
	} {
		lib := libraryOf(t, test.live)
		if test.archive != "" {
			lib.Archive = record.Parse([]byte(test.archive)).Records
		}
		plan := planned(t, source, Options{}, lib, Selection{})
		trip := plan.Proposal.Items[0]
		if trip.Fills != nil || trip.Duplicate == nil || trip.Duplicate.Reason != "source_id" || text(trip.Duplicate.Container) != test.want ||
			plan.Proposal.Counts.WillFill != 0 {
			t.Fatalf("%s: %+v %+v", test.name, trip.Duplicate, trip.Fills)
		}
		// Kept as a duplicate, it is a new task, as any duplicate is.
		kept := planned(t, source, Options{}, lib, Selection{Duplicates: "keep"})
		if outcome := kept.Proposal.Items[0].Outcome; outcome.Action != ActionCreate {
			t.Fatalf("%s kept: %+v", test.name, outcome)
		}
	}

	// A deleted container leaves nothing to find: the item is new again.
	rows := []record.Record{}
	for _, row := range record.Parse([]byte(partly)).Records {
		if row.String("title") != "Plan the trip" && row.String("title") != "Pack the bags" {
			rows = append(rows, row)
		}
	}
	gone, _ := record.Dump(rows)
	if outcome := planned(t, source, Options{}, libraryOf(t, gone), Selection{}).Proposal.Items[0]; outcome.Outcome.Action != ActionCreate || outcome.Duplicate != nil || outcome.Fills != nil {
		t.Fatalf("after a delete: %+v", outcome.Outcome)
	}
}

// Source lines written before containers were marked have no ending and read
// as they always did: a plain line is an imported task, never a container,
// whatever the task holds. A container's line is found by the same key.
func TestOlderSourceLinesStayReadable(t *testing.T) {
	source := []byte(tripSource)
	key := hashKey(FormatJSON, "id", "trip")
	plain := libraryFixture + `{"type":"task","id":"cccc0001","parent":"aaaa0001","state":"INBOX","title":"Plan the trip","body":"` +
		SourceLine("2026-11-01", FormatJSON, key) + `"}` + "\n"
	trip := planned(t, source, Options{}, libraryOf(t, plain), Selection{}).Proposal.Items[0]
	if trip.Fills != nil || trip.Duplicate == nil || trip.Duplicate.Reason != "source_id" || trip.Duplicate.Container != nil {
		t.Fatalf("a plain source line was read as a container: %+v", trip.Duplicate)
	}
	if !sourceMarker.MatchString("Imported [2026-12-12] from todoist (source 88997bcc79e987ce).") ||
		!sourceMarker.MatchString(ContainerLine("2026-12-12", FormatTodoist, "88997bcc79e987ce")) ||
		sourceMarker.MatchString("Imported [2026-12-12] from todoist (source 88997bcc79e987ce) as a container.") ||
		containerMarker.MatchString(SourceLine("2026-12-12", FormatTodoist, "88997bcc79e987ce")) ||
		!containerMarker.MatchString(ProjectContainerLine("2026-12-12", FormatTodoist)) {
		t.Fatal("the source lines do not read as documented")
	}
	// Only the first line of the notes counts, for a container as for a task.
	quoted := libraryFixture + `{"type":"task","id":"cccc0001","parent":"aaaa0001","state":"INBOX","title":"Something else","body":"See:\n` +
		ContainerLine("2026-11-01", FormatJSON, key) + `"}` + "\n"
	if trip := planned(t, source, Options{}, libraryOf(t, strings.ReplaceAll(quoted, "\n"+`Imported`, `\nImported`)), Selection{}).Proposal.Items[0]; trip.Fills != nil || trip.Duplicate != nil {
		t.Fatalf("a quoted line identified a container: %+v", trip)
	}
}

// One container is filled by one item. A second item of the file with the
// same source id repeats the first, and a project that was brought along from
// another format is somebody's project of that name, not this file's.
func TestAContainerIsFilledOnceAndOnlyFromItsOwnFormat(t *testing.T) {
	twice := []byte(`{"format":"tasks-import/1","items":[
		{"id":"p","title":"Parent","priority":1,"children":[{"id":"c","title":"Child"}]},
		{"id":"p","title":"Parent again","priority":2}]}`)
	_, _, partly := applied(t, twice, Options{}, libraryFixture, Selection{Refs: []string{"2"}})
	proposal, build, whole := applied(t, twice, Options{}, partly, Selection{})
	if got := outcomes(proposal); got != "1 fill\n2 skip(duplicate)\n3 skip(duplicate)" || len(build.Filled) != 1 ||
		proposal.Items[2].Duplicate.Of != "file" || text(proposal.Items[2].Duplicate.MatchedRef) != "1" ||
		titled(t, whole, "Parent").String("priority") != "A" {
		t.Fatalf("two items filled one container:\n%s\n%s", got, whole)
	}

	text := []byte("House:\n\tnotes for the house\n\t- Fix the gate\n")
	fromJSON := []byte(tripSource)
	_, _, partly = applied(t, fromJSON, Options{}, libraryFixture, Selection{Refs: []string{"4"}})
	proposal, _, _ = applied(t, text, Options{Format: FormatText}, partly, Selection{})
	if house := proposal.Items[0]; house.Kind != "project" || house.Fills != nil || house.Duplicate == nil || house.Duplicate.Reason != "title" {
		t.Fatalf("a project from another format was filled in: %+v", house)
	}
}

// A project that was brought along is marked by the first line of its notes,
// and a project's notes are the file's own text. A file cannot write that
// line: it would make a project a later import takes for a container and
// fills in, dropping the line. The words stay, the full stop goes, and the
// item says so.
func TestAFileCannotMarkAProjectAsAContainer(t *testing.T) {
	forged := ProjectContainerLine("2026-01-01", FormatJSON)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"project","title":"House","notes":"` + forged + `\nSecond line.",
		"children":[{"id":"gate","title":"Fix the gate","notes":"` + forged + `"}]}]}`)
	proposal, _, whole := applied(t, source, Options{}, libraryFixture, Selection{})
	house := proposal.Items[0]
	want := strings.TrimSuffix(forged, ".") + "\nSecond line."
	if house.Notes != want || lossLines(house.Losses) != "notes="+forged+" (changed)" || titled(t, whole, "House").String("body") != want {
		t.Fatalf("project notes %q, losses %s", house.Notes, lossLines(house.Losses))
	}
	// A task's notes follow the import's own first line, so they are kept
	// as written and identify nothing.
	if gate := titled(t, whole, "Fix the gate"); !strings.HasSuffix(gate.String("body"), "\n"+forged) || len(proposal.Items[1].Losses) != 0 {
		t.Fatalf("task notes: %q", gate.String("body"))
	}
	again := planned(t, source, Options{}, libraryOf(t, whole), Selection{})
	if got := again.Proposal; fills(got) != "" || got.Counts.WillFill != 0 || got.Items[0].Duplicate == nil {
		t.Fatalf("a project the file marked was taken for a container: %s", fills(got))
	}
}

// ADR 0018, review: a parent first brought along as a container gets its
// checklist when the whole file is imported later.
func TestALaterImportFillsInTheChecklist(t *testing.T) {
	source := []byte(`{"format":"tasks-import/1","items":[{"id":"p1","title":"Trip","checklist":[{"heading":"Bags"},{"title":"Passport","completed":true}],
		"children":[{"id":"c1","title":"Book hotel"}]}]}`)
	_, _, partly := applied(t, source, Options{}, libraryFixture, Selection{Refs: []string{"2"}})
	if titled(t, partly, "Trip").Has("checklist") {
		t.Fatalf("a carried parent holds its checklist already: %s", partly)
	}
	lib := libraryOf(t, partly)
	plan := planned(t, source, Options{}, lib, Selection{})
	if got := fills(plan.Proposal); !strings.Contains(got, "sets[checklist]") {
		t.Fatalf("fills: %s", got)
	}
	_, whole := builtAgain(t, plan, lib, Selection{})
	trip := titled(t, whole, "Trip")
	if held, _ := trip.Get("checklist"); string(held) != `[{"heading":"Bags"},{"title":"Passport","done":true}]` {
		t.Fatalf("the checklist was not filled in: %s", whole)
	}
}
