package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// lineOf is the one line of a human preview that holds an item's ref.
func lineOf(t *testing.T, output, ref string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), ref+"  ") {
			return line
		}
	}
	t.Fatalf("no line for item %s in:\n%s", ref, output)
	return ""
}

// printedCommand is the apply command a human preview ends with.
func printedCommand(output string) []string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	return strings.Fields(lines[len(lines)-1])[1:]
}

// Part of a file, then all of it, as a person at a terminal sees it. The
// carried parent's line shows what is written for it and nothing more; the
// later import says it fills that parent in, with which fields; a value the
// person set in between is kept and said; and a container the person closed
// is a duplicate that says why it is not filled in.
func TestImportCLIFillsInWhatAnEarlierImportBroughtAlong(t *testing.T) {
	dir := seedStore(t, importStoreFixture)
	file := importFile(t, "todoist-project.csv")

	preview := runUnchanged(t, dir, "import", "preview", file, "--select", "2,5")
	// The parent has a priority, a deadline, two tags and notes in the
	// file. None of it is written for a carried parent, so none is shown.
	if got, want := lineOf(t, preview.stdout, "1"),
		"    1  INBOX Plan the garden beds  [brought along to hold what is under it: created open, with its title only; not selected]"; got != want {
		t.Fatalf("carried parent line:\n%s\nwant:\n%s", got, want)
	}
	if got, want := lineOf(t, preview.stdout, "4"),
		"    4  Weekly chores/  [brought along to hold what is under it: created open, with its title only; not selected]"; got != want {
		t.Fatalf("carried project line:\n%s", got)
	}
	if strings.Contains(preview.stdout, "    1  INBOX Plan the garden beds  [brought along to hold what is under it: created open, with its title only; not selected]\n         !") {
		t.Fatalf("a line beneath a carried parent describes notes that are not written:\n%s", preview.stdout)
	}
	if applied := runCLI(t, dir, printedCommand(preview.stdout)...); applied.status != 0 {
		t.Fatalf("apply: %+v", applied)
	}
	partly := storeBytes(t, dir)

	var document struct {
		Data struct {
			Counts map[string]int
			Items  []struct {
				Ref       string
				Duplicate *struct{ Container *string }
				Fills     *struct {
					ID         string
					Sets, Kept []string
				}
				Losses  []struct{ Field, Value, Kind, Reason string }
				Outcome struct {
					Action string
					State  *string
				}
			}
		}
	}
	read := func(args ...string) {
		t.Helper()
		document.Data.Items = nil
		if err := json.Unmarshal([]byte(runUnchanged(t, dir, append([]string{"import", "preview", file, "--json"}, args...)...).stdout), &document); err != nil {
			t.Fatal(err)
		}
	}
	read()
	parent := document.Data.Items[0]
	if parent.Outcome.Action != "fill" || parent.Fills == nil || *parent.Outcome.State != "TODO" || parent.Duplicate != nil ||
		strings.Join(parent.Fills.Sets, ",") != "state,priority,tags,deadline,notes" || len(parent.Fills.Kept) != 0 ||
		document.Data.Counts["will_fill"] != 2 || document.Data.Counts["will_create"] != 7 || document.Data.Counts["duplicates"] != 2 {
		t.Fatalf("json preview: %+v counts %+v", parent, document.Data.Counts)
	}
	id := parent.Fills.ID

	preview = runUnchanged(t, dir, "import", "preview", file)
	for _, want := range []string{
		"    1  TODO Plan the garden beds  [A]  due 2027-03-14 +outdoors +spring  [fills in " + id + ", which an earlier import brought along with its title only: sets state, priority, tags, deadline, notes]",
		"    4  Weekly chores/  [fills in " + document.Data.Items[3].Fills.ID + ", which an earlier import brought along with its title only: sets notes]",
		"Likely duplicates: 2 tasks (2 already in the library, 0 repeated in the file).",
		"Of the tasks written, 0 will be Inbox items and 5 have a date: a dated task is TODO and shows by its date, not in the Inbox.",
		"Applying creates 7 of 11 items and fills in 2 that an earlier import brought along with their titles only. Nothing has been written.",
	} {
		if !strings.Contains(preview.stdout, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview.stdout)
		}
	}
	// Not chosen, it is not filled in, and the line says what choosing it does.
	if got := lineOf(t, runUnchanged(t, dir, "import", "preview", file, "--select", "3").stdout, "1"); !strings.HasSuffix(got,
		"[not imported: not selected; choosing it would fill in "+id+", which an earlier import brought along with its title only]") {
		t.Fatalf("an item that would fill a container, not chosen:\n%s", got)
	}

	applied := runCLI(t, dir, printedCommand(preview.stdout)...)
	if applied.status != 0 || !strings.Contains(applied.stdout, "imported 7 tasks from Todoist CSV, and filled in 2 that an earlier import brought along with their titles only "+
		"(\"Plan the garden beds\", \"Weekly chores\"); skipped 2 (2 duplicate). `tasks undo` reverts all of it.") {
		t.Fatalf("apply: %+v", applied)
	}
	if store := storeBytes(t, dir); !strings.Contains(store, `"state":"TODO","priority":"A","title":"Plan the garden beds","tags":["outdoors","spring"],"deadline":"2027-03-14"`) ||
		strings.Contains(store, "as a container") || !strings.Contains(store, `"title":"Weekly chores","body":"Things that repeat."`) {
		t.Fatalf("store:\n%s", store)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || storeBytes(t, dir) != partly {
		t.Fatalf("one undo did not restore the bytes the first import left: %+v", undo)
	}

	// The person gives the container a priority of their own. It is kept,
	// the file's is reported as not applied, and the line no longer shows it.
	if set := runCLI(t, dir, "priority", id, "C"); set.status != 0 {
		t.Fatalf("priority: %+v", set)
	}
	preview = runUnchanged(t, dir, "import", "preview", file)
	if got := lineOf(t, preview.stdout, "1"); got != "    1  TODO Plan the garden beds  due 2027-03-14 +outdoors +spring  [fills in "+id+
		", which an earlier import brought along with its title only: sets state, tags, deadline, notes; keeps its own priority]" {
		t.Fatalf("line with a kept value:\n%s", got)
	}
	if want := `! priority "A" (not imported): the task was given priority C after it was brought along; that is kept and the file's value is not applied`; !strings.Contains(preview.stdout, want) {
		t.Fatalf("preview lacks %q:\n%s", want, preview.stdout)
	}
	read()
	if kept := document.Data.Items[0]; strings.Join(kept.Fills.Kept, ",") != "priority" || kept.Losses[len(kept.Losses)-1].Field != "priority" ||
		kept.Losses[len(kept.Losses)-1].Value != "A" || kept.Losses[len(kept.Losses)-1].Kind != "dropped" {
		t.Fatalf("json preview of a kept value: %+v", kept)
	}
	var result struct {
		Data struct {
			Filled []struct {
				Ref, ID, Kind string
				Sets, Kept    []string
			}
			Counts map[string]int
		}
		Meta struct{ Changed bool }
	}
	applied = runCLI(t, dir, append(printedCommand(preview.stdout), "--select", "1", "--json")...)
	if err := json.Unmarshal([]byte(applied.stdout), &result); err != nil || applied.status != 0 || !result.Meta.Changed ||
		len(result.Data.Filled) != 1 || result.Data.Filled[0].ID != id || result.Data.Filled[0].Kind != "task" ||
		strings.Join(result.Data.Filled[0].Kept, ",") != "priority" || result.Data.Counts["filled"] != 1 || result.Data.Counts["created"] != 0 {
		t.Fatalf("json apply: %v %+v", err, applied)
	}
	if store := storeBytes(t, dir); !strings.Contains(store, `"state":"TODO","priority":"C","title":"Plan the garden beds","tags":["outdoors","spring"],"deadline":"2027-03-14"`) {
		t.Fatalf("the person's priority was written over:\n%s", store)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 {
		t.Fatalf("undo: %+v", undo)
	}
	human := runCLI(t, dir, append(printedCommand(preview.stdout), "--select", "1")...)
	if human.status != 0 || !strings.Contains(human.stdout, "imported nothing new from Todoist CSV, and filled in 1 that an earlier import brought along with its title only (\"Plan the garden beds\"); skipped 10 (10 not selected).") ||
		!strings.Contains(human.stdout, `Where a filled-in task had a value of its own, that was kept and the file's was not applied: "Plan the garden beds" keeps its own priority.`) {
		t.Fatalf("human apply with a kept value: %+v", human)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 {
		t.Fatalf("undo: %+v", undo)
	}

	// Closed by the person, it is theirs: a duplicate, and the line says so.
	// What is still new beneath it gets a parent the way it does under any
	// closed duplicate: a container of its own, which the line also says.
	if done := runCLI(t, dir, "done", id); done.status != 0 {
		t.Fatalf("done: %+v", done)
	}
	preview = runUnchanged(t, dir, "import", "preview", file)
	if got := lineOf(t, preview.stdout, "1"); !strings.Contains(got, "[duplicate of "+id+
		": live, by source id; an earlier import brought it along with its title only, and it has been closed since, so it is not filled in]") ||
		!strings.HasSuffix(got, "[brought along to hold what is under it: created open, with its title only; duplicate]") ||
		!strings.HasPrefix(got, "    1  INBOX Plan the garden beds  [duplicate of") {
		t.Fatalf("a closed container:\n%s", got)
	}
	read()
	if closed := document.Data.Items[0]; closed.Fills != nil || closed.Duplicate == nil || closed.Duplicate.Container == nil || *closed.Duplicate.Container != "closed" ||
		closed.Outcome.Action != "carry" || document.Data.Counts["will_fill"] != 1 {
		t.Fatalf("json preview of a closed container: %+v", closed)
	}
	// With nothing new beneath it, it is skipped like any duplicate.
	read("--select", "1,2")
	if closed := document.Data.Items[0]; closed.Outcome.Action != "skip" || closed.Outcome.State != nil {
		t.Fatalf("a closed container with nothing new under it: %+v", closed)
	}
}
