package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// project note sets, replaces and clears a project or area's note, reports a
// repeat as a no-op, refuses bad usage without writing, and undoes.
func TestProjectNoteSetsClearsAndUndoes(t *testing.T) {
	dir := seedStore(t, projectRefusalFixture)

	set := runCLI(t, dir, "project", "note", "Home", "Repairs", "around", "the", "house.")
	if set.status != 0 || !strings.Contains(set.stdout, `set the note of "Home"`) {
		t.Fatalf("set = %d %q %q", set.status, set.stdout, set.stderr)
	}
	if !strings.Contains(string(storeBytes(t, dir)), `"title":"Home","body":"Repairs around the house."`) {
		t.Fatalf("store = %s", storeBytes(t, dir))
	}

	repeat := runCLI(t, dir, "project", "note", "Home", "Repairs around the house.")
	if repeat.status != 0 || !strings.Contains(repeat.stdout, "already has that note") {
		t.Fatalf("repeat = %d %q", repeat.status, repeat.stdout)
	}

	asJSON := runCLI(t, dir, "project", "note", "Garden", "Beds and borders.", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(asJSON.stdout), &doc); err != nil || asJSON.status != 0 {
		t.Fatalf("--json = %d %q: %v", asJSON.status, asJSON.stdout, err)
	}
	if !strings.Contains(asJSON.stdout, "Beds and borders.") {
		t.Errorf("--json does not report the note: %s", asJSON.stdout)
	}

	before := string(storeBytes(t, dir))
	for _, args := range [][]string{
		{"project", "note", "Home"},
		{"project", "note", "Home", "x", "--clear"},
		{"project", "note", "Nowhere", "x"},
	} {
		if refused := runCLI(t, dir, args...); refused.status == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	if dry := runCLI(t, dir, "project", "note", "Home", "--clear", "--dry-run"); dry.status != 0 || !strings.Contains(dry.stdout, "would clear") {
		t.Errorf("dry run = %d %q", dry.status, dry.stdout)
	}
	if string(storeBytes(t, dir)) != before {
		t.Fatal("a refusal or dry run wrote")
	}

	cleared := runCLI(t, dir, "project", "note", "Home", "--clear")
	if cleared.status != 0 || strings.Contains(string(storeBytes(t, dir)), "Repairs around") {
		t.Fatalf("clear = %d %q", cleared.status, cleared.stdout)
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || !strings.Contains(string(storeBytes(t, dir)), "Repairs around the house.") {
		t.Fatalf("undo = %d %q", undo.status, undo.stdout)
	}
	if check := runCLI(t, dir, "check"); check.status != 0 {
		t.Fatalf("check = %q", check.stdout)
	}
}

// Review of 3d77c86: blank text clears, blank text with --clear is usage,
// --dry-run --json is one JSON document, and the Inbox refuses a note.
func TestProjectNoteEdges(t *testing.T) {
	dir := seedStore(t, projectRefusalFixture)
	runCLI(t, dir, "project", "note", "Home", "Kept")
	if blank := runCLI(t, dir, "project", "note", "Home", "   "); blank.status != 0 || strings.Contains(string(storeBytes(t, dir)), `"body":"Kept"`) {
		t.Fatalf("blank text = %d %q, store %s", blank.status, blank.stderr, storeBytes(t, dir))
	}
	if both := runCLI(t, dir, "project", "note", "Home", "  ", "--clear"); both.status == 0 {
		t.Error("blank text with --clear succeeded")
	}
	dry := runCLI(t, dir, "project", "note", "Home", "Planned", "--dry-run", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(dry.stdout), &doc); err != nil || doc["dry_run"] != true || doc["body"] != "Planned" {
		t.Fatalf("dry run json = %q (%v)", dry.stdout, err)
	}
	before := string(storeBytes(t, dir))
	if inbox := runCLI(t, dir, "project", "note", "aa000001", "x"); inbox.status == 0 {
		t.Error("the Inbox took a note")
	}
	if string(storeBytes(t, dir)) != before {
		t.Error("a refusal or dry run wrote")
	}
}
