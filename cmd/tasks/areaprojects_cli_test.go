package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const areaProjectsCLIFixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Projects"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Launch"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"TODO","title":"Ship it"}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"task","id":"aaaa0006","parent":"aaaa0005","state":"TODO","title":"Water plants"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"TODO","title":"Plant bulbs"}
{"type":"section","id":"aaaa0009","parent":"aaaa0005","title":"Garage"}
{"type":"section","id":"aaaa000a","title":"Work"}
`

func storeRecord(t *testing.T, dir, id string) map[string]any {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl"))
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"id":"`+id+`"`) {
			var parsed map[string]any
			if err := json.Unmarshal([]byte(line), &parsed); err != nil {
				t.Fatal(err)
			}
			return parsed
		}
	}
	return nil
}

// daymark GH #6 through the CLI: create in an area, place, place --all-in,
// and the archive and rename refusals.
func TestCLIAreaProjects(t *testing.T) {
	dir := seedStore(t, areaProjectsCLIFixture)

	created := projectJSON(t, runCLI(t, dir, "project", "create", "Kitchen", "--in-area", "Home", "--json"))
	if created["kind"] != "project" || created["parent_id"] != "aaaa0005" {
		t.Fatalf("created %#v", created)
	}
	if both := runCLI(t, dir, "project", "create", "X", "--area", "--in-area", "Home"); both.status == 0 {
		t.Fatal("--area with --in-area was accepted")
	}
	if notArea := runCLI(t, dir, "project", "create", "X", "--in-area", "Launch"); notArea.status == 0 ||
		!strings.Contains(notArea.stderr, "not an area") {
		t.Fatalf("not an area: %#v", notArea)
	}
	if dup := runCLI(t, dir, "project", "create", "kitchen", "--in-area", "Work"); dup.status == 0 ||
		!strings.Contains(dup.stderr, "already exists") {
		t.Fatalf("duplicate: %#v", dup)
	}

	// A plain list inside an area is a place target by name.
	dry := runCLI(t, dir, "project", "place", "Garden", "--area", "Home", "--dry-run")
	if dry.status != 0 || !strings.Contains(dry.stdout, `would place "Garden" in area "Home"`) {
		t.Fatalf("dry run: %#v", dry)
	}
	if placed := runCLI(t, dir, "project", "place", "Garden", "--area", "Home"); placed.status != 0 {
		t.Fatalf("place: %#v", placed)
	}
	if storeRecord(t, dir, "aaaa0007")["role"] != "project" {
		t.Fatal("Garden is not marked")
	}
	moved := projectJSON(t, runCLI(t, dir, "project", "place", "Launch", "--area", "Work", "--json"))
	if moved["parent_id"] != "aaaa000a" {
		t.Fatalf("moved %#v", moved)
	}
	back := runCLI(t, dir, "project", "place", "Launch", "--no-area")
	if back.status != 0 || storeRecord(t, dir, "aaaa0003")["parent"] != "aaaa0002" {
		t.Fatalf("back: %#v", back)
	}
	if again := runCLI(t, dir, "project", "place", "Launch", "--no-area"); again.status != 0 ||
		!strings.Contains(again.stdout, "already") {
		t.Fatalf("again: %#v", again)
	}
	if neither := runCLI(t, dir, "project", "place", "Launch"); neither.status == 0 {
		t.Fatal("place without a destination was accepted")
	}

	// --all-in marks what is left, with a preview first.
	preview := runCLI(t, dir, "project", "place", "--all-in", "Home", "--dry-run", "--json")
	var listed map[string]any
	if err := json.Unmarshal([]byte(preview.stdout), &listed); err != nil || preview.status != 0 {
		t.Fatalf("preview: %#v", preview)
	}
	if placed := listed["placed"].([]any); len(placed) != 1 || placed[0].(map[string]any)["title"] != "Garage" {
		t.Fatalf("preview %#v", listed)
	}
	if storeRecord(t, dir, "aaaa0009")["role"] != nil {
		t.Fatal("the preview wrote")
	}
	all := runCLI(t, dir, "project", "place", "--all-in", "Home")
	if all.status != 0 || !strings.Contains(all.stdout, "Garage") || storeRecord(t, dir, "aaaa0009")["role"] != "project" {
		t.Fatalf("all-in: %#v", all)
	}

	// An area holding projects is never archived, --force or not.
	before, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl"))
	for _, args := range [][]string{{"project", "archive", "Home"}, {"project", "archive", "Home", "--force"}} {
		refused := runCLI(t, dir, args...)
		if refused.status == 0 || !strings.Contains(refused.stderr, "holds projects") {
			t.Fatalf("%v: %#v", args, refused)
		}
	}
	if renamed := runCLI(t, dir, "project", "rename", "Home", "Someday"); renamed.status == 0 ||
		!strings.Contains(renamed.stderr, "built-in list") {
		t.Fatalf("rename: %#v", renamed)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "tasks.jsonl")); string(after) != string(before) {
		t.Fatal("a refusal changed the file")
	}
	if renamed := runCLI(t, dir, "project", "rename", "Home", "Household"); renamed.status != 0 {
		t.Fatalf("plain rename: %#v", renamed)
	}
}
