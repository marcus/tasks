package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const chainFixture = `{"type":"meta","version":2}
{"type":"section","id":"00000010","title":"Garden"}
{"type":"task","id":"00000001","parent":"00000010","state":"NEXT","title":"Plant","tags":["@home","food"],"scheduled":"2026-07-01","body":"Keep me."}
{"type":"task","id":"00000002","parent":"00000010","state":"INBOX","title":"Water"}
{"type":"task","id":"00000003","parent":"00000010","state":"TODO","title":"Check soil"}
{"type":"task","id":"00000004","parent":"00000010","state":"TODO","title":"Add compost"}
`

func TestChainCLIJourney(t *testing.T) {
	dir := seedStore(t, chainFixture)
	runJSON := func(args ...string) map[string]any {
		t.Helper()
		res := runCLI(t, dir, append(args, "--json")...)
		var doc map[string]any
		if res.status != 0 || json.Unmarshal([]byte(res.stdout), &doc) != nil {
			t.Fatalf("%v: %d %s %s", args, res.status, res.stdout, res.stderr)
		}
		return doc
	}
	original := storeBytes(t, dir)
	created := runJSON("chain", "set", "00000001:3", "00000002", "00000003:2")
	initial := storeBytes(t, dir)
	runJSON("undo")
	if storeBytes(t, dir) != original {
		t.Fatal("undo did not restore the pre-chain file")
	}
	runJSON("redo")
	if storeBytes(t, dir) != initial {
		t.Fatal("redo lost the chain")
	}
	show := runJSON("chain", "show", "00000003")
	if show["store_revision"] != created["store_revision"] || show["steps"].([]any)[0].(map[string]any)["id"] != "00000001" {
		t.Fatalf("show order or revision: %+v", show)
	}
	waiting := runJSON("show", "00000002")
	if waiting["available"] != false || waiting["scheduled"] != nil || waiting["chain"].(map[string]any)["active"] != false {
		t.Fatalf("step is not dormant: %v", waiting)
	}
	runUnchanged(t, dir, "done", "00000001", "--dry-run")
	cycle := runJSON("done", "00000001")
	if len(cycle["touched"].([]any)) != 2 {
		t.Fatalf("expected two touched rows: %+v", cycle)
	}
	after := storeBytes(t, dir)
	first := recordFor(t, dir, "00000001")
	next := recordFor(t, dir, "00000002")
	if first["closed"] != nil || first["state"] != "NEXT" || first["scheduled"] != nil ||
		first["body"] != "Keep me.\n- Did [2026-07-20]." || next["state"] != "TODO" || next["scheduled"] != "2026-07-23" {
		t.Fatalf("first handoff: %+v -> %+v", first, next)
	}
	runJSON("undo")
	if storeBytes(t, dir) != initial {
		t.Fatal("one undo did not restore both tasks")
	}
	runJSON("redo")
	if storeBytes(t, dir) != after {
		t.Fatal("one redo did not restore both tasks")
	}

	stale := runCLI(t, dir, "chain", "clear", "00000002", "--if-match", created["store_revision"].(string), "--json")
	if stale.status == 0 || !strings.Contains(stale.stdout, "stale") || storeBytes(t, dir) != after {
		t.Fatalf("stale clear: %+v", stale)
	}
	runJSON("state", "00000002", "DONE")
	third := runJSON("show", "00000003")
	if third["scheduled"] != "2026-07-20" || third["available"] != true {
		t.Fatalf("immediate start: %+v", third)
	}
	runJSON("done", "00000003")
	wrapped := runJSON("show", "00000001")
	if wrapped["scheduled"] != "2026-07-22" || wrapped["closed"] != nil || wrapped["chain"].(map[string]any)["active"] != true {
		t.Fatalf("wraparound: %+v", wrapped)
	}
	runJSON("chain", "set", "00000001:1", "00000004")
	if former := runJSON("show", "00000002"); former["chain"] != nil || former["deferred"] != false {
		t.Fatalf("former step still held: %+v", former)
	}
	runJSON("chain", "clear", "00000004")
	if strings.Contains(storeBytes(t, dir), `"chain"`) || strings.Contains(storeBytes(t, dir), `"defer"`) {
		t.Fatal("clear left markers")
	}
	runJSON("check")
}

func TestChainRefusesDamagingEdits(t *testing.T) {
	dir := seedStore(t, chainFixture)
	if result := runCLI(t, dir, "chain", "set", "00000001:2", "00000002"); result.status != 0 {
		t.Fatal(result.stderr)
	}
	before := storeBytes(t, dir)
	for _, args := range [][]string{
		{"done", "00000002"}, {"cancel", "00000001"}, {"delete", "00000001"},
		{"activate", "00000002"}, {"someday", "00000001"}, {"schedule", "00000002", "tomorrow"},
		{"due", "00000001", "tomorrow"}, {"recur", "00000001", "weekly"},
		{"capture", "Child", "--under", "00000001"}, {"chain", "set", "00000003", "00000002"},
		{"project", "complete", "00000010"}, {"project", "drop", "00000010"}, {"project", "archive", "00000010", "--force"},
	} {
		res := runCLI(t, dir, args...)
		if res.status == 0 || storeBytes(t, dir) != before {
			t.Errorf("%v should fail without changing a byte: %+v", args, res)
		}
	}
}

func TestOneTimeChainClosesAndArchivesIndependentSteps(t *testing.T) {
	dir := seedStore(t, chainFixture)
	run := func(args ...string) cliResult {
		t.Helper()
		res := runCLI(t, dir, args...)
		if res.status != 0 {
			t.Fatalf("%v: %d %s %s", args, res.status, res.stdout, res.stderr)
		}
		return res
	}
	show := func(id string) map[string]any {
		t.Helper()
		var doc map[string]any
		res := run("show", id, "--include-done", "--json")
		if err := json.Unmarshal([]byte(res.stdout), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	run("chain", "set", "--once", "00000001:3", "00000002", "00000003", "--json")
	initial := storeBytes(t, dir)
	terminal := show("00000003")
	marker := terminal["chain"].(map[string]any)
	if terminal["scheduled"] != nil || terminal["available"] != false || marker["next_id"] != "" || marker["repeating"] != false {
		t.Fatalf("terminal must wait for its predecessor: %+v", terminal)
	}
	view := run("chain", "show", "00000003", "--json")
	var chain struct {
		Repeat bool
		Steps  []struct{ ID string }
	}
	if err := json.Unmarshal([]byte(view.stdout), &chain); err != nil || chain.Repeat || len(chain.Steps) != 3 || chain.Steps[0].ID != "00000001" {
		t.Fatalf("lookup via terminal: %s", view.stdout)
	}
	run("done", "00000001")
	after := storeBytes(t, dir)
	if a := show("00000001"); a["state"] != "DONE" || a["closed"] != "2026-07-20" || a["chain"] != nil {
		t.Fatalf("first step: %+v", a)
	}
	if b := show("00000002"); b["scheduled"] != "2026-07-23" || b["chain"].(map[string]any)["active"] != true {
		t.Fatalf("second step: %+v", b)
	}
	run("undo")
	if storeBytes(t, dir) != initial {
		t.Fatal("undo did not restore the closed task and both links")
	}
	run("redo")
	if storeBytes(t, dir) != after {
		t.Fatal("redo changed chain state")
	}
	run("archive")
	if strings.Contains(storeBytes(t, dir), `"id":"00000001"`) {
		t.Fatal("completed step remained live after archive")
	}
	run("chain", "show", "00000003")
	run("state", "00000002", "DONE")
	if c := show("00000003"); c["scheduled"] != "2026-07-20" || c["chain"] != nil || c["available"] != true {
		t.Fatalf("final step should be an ordinary task: %+v", c)
	}
	run("done", "00000003")
	if c := show("00000003"); c["state"] != "DONE" || c["chain"] != nil {
		t.Fatalf("final step should stay done: %+v", c)
	}
	run("check", "--all-files")
}
