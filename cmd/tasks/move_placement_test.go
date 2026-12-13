package main

import (
	"strings"
	"testing"
)

func TestCLIRootPlacementAndStoreRevision(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	history := func() string { return runCLI(t, dir, "history", "--json").stdout }
	pin := func() string { return decodeObject(t, history())["store_revision"].(string) }
	seen := pin()
	preview := runUnchanged(t, dir, "move", "dddd0002", "--root", "--store-revision", seen, "--dry-run")
	if !strings.Contains(preview.stdout, "at the file root") {
		t.Fatalf("preview: %+v", preview)
	}
	moved := runCLI(t, dir, "move", "dddd0002", "--root", "--store-revision", seen, "--json")
	if moved.status != 0 {
		t.Fatalf("root append: %+v", moved)
	}
	placement := decodeObject(t, moved.stdout)["placement"].(map[string]any)
	if placement["parent_id"] != "root" || placement["parent_type"] != "root" ||
		placement["parent_title"] != nil || placement["before_id"] != nil || placement["before_title"] != nil {
		t.Fatalf("root append: %v", placement)
	}
	original, peek := storeBytes(t, dir), history()
	for _, args := range [][]string{
		{"--root"}, {"--root", "--dry-run"}, {"--under", "dddd0004"},
		{"Inbox"}, {"--root", "--before", "dddd0002"},
	} {
		stale := runCLI(t, dir, append([]string{"move", "dddd0009", "--store-revision", seen, "--json"}, args...)...)
		if stale.status != 1 || decodeObject(t, stale.stdout)["error"] != "stale" ||
			storeBytes(t, dir) != original || history() != peek {
			t.Fatalf("stale %v: %+v", args, stale)
		}
	}
	for _, args := range [][]string{
		{"--root", "--before", "dddd0002", "--store-revision", pin()}, {"--before", "dddd0002"},
	} {
		result := runCLI(t, dir, append([]string{"move", "dddd0009", "--json"}, args...)...)
		if result.status != 0 {
			t.Fatalf("place %v: %+v", args, result)
		}
		placement := decodeObject(t, result.stdout)["placement"].(map[string]any)
		if placement["parent_id"] != "root" || placement["before_id"] != "dddd0002" ||
			recordFor(t, dir, "dddd0009")["parent"] != nil || recordFor(t, dir, "dddd000a")["parent"] != "dddd0009" ||
			strings.Index(storeBytes(t, dir), "dddd000a") > strings.Index(storeBytes(t, dir), "dddd0002") {
			t.Fatalf("placement: %v", placement)
		}
	}
	if undo := runCLI(t, dir, "undo"); undo.status != 0 || storeBytes(t, dir) != original {
		t.Fatal("root move and repeated no-op should undo in one step")
	}
	for _, args := range [][]string{{"--under", "dddd0004"}, {"Inbox"}} {
		result := runCLI(t, dir, append([]string{"move", "dddd0009", "--store-revision", pin(), "--json"}, args...)...)
		if result.status != 0 || decodeObject(t, result.stdout)["placement"] == nil {
			t.Fatalf("guarded append %v: %+v", args, result)
		}
	}
}

func TestCLIMoveRefusesAmbiguousDestinationsAndBadPins(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	before := storeBytes(t, dir)
	for _, args := range [][]string{
		{"--root", "--top"}, {"--root", "--under", "dddd0004"}, {"--root", "Inbox"},
		{"--root", "--before", "dddd0004"}, {"--root", "--before"}, {"--root", "--before", ""},
		{"--root", "--store-revision"}, {"--root", "--store-revision", " "},
		{"--top", "--store-revision", "old"}, {"--store-revision", "old"},
		{"--before", "dddd0006", "--include-done"},
	} {
		result := runCLI(t, dir, append([]string{"move", "dddd0009"}, args...)...)
		if result.status != 1 || storeBytes(t, dir) != before {
			t.Errorf("move %v: %+v", args, result)
		}
	}
}

func TestCLIMoveHelpPublishesRootAndPin(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	human := runCLI(t, dir, "help").stdout
	registry := decodeObject(t, runCLI(t, dir, "help", "--json").stdout)
	var usage string
	for _, entry := range registry["commands"].([]any) {
		command := entry.(map[string]any)
		if command["name"] == "move" {
			usage, _ = command["usage"].(string)
		}
	}
	for _, flag := range []string{"--root", "--store-revision"} {
		if !strings.Contains(usage, flag) || !strings.Contains(human, flag) {
			t.Errorf("missing %s in move help", flag)
		}
	}
}

func TestCLIMoveExplainsWrongRootAnchor(t *testing.T) {
	dir := seedStore(t, mutationFixture)
	result := runCLI(t, dir, "move", "dddd0009", "--root", "--before", "dddd0004")
	if result.status != 1 || !strings.Contains(result.stderr, "is not at the file root") {
		t.Fatalf("anchor refusal: %+v", result)
	}
}
