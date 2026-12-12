package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlowCLI(t *testing.T) {
	dir := seedStore(t, chainFixture)
	path := filepath.Join(dir, "template.json")
	graph := `{"current_id":"start","steps":[
		{"id":"start","title":"Plant","next":[{"id":"water","delay_days":3,"weather":{"city":"2988507","condition":"dry"}},{"id":"water"},{"id":"water"}]},
		{"id":"water","title":"Water","max_open":2,"checklist":["Check the hose"]}
	]}`
	if err := os.WriteFile(path, []byte(graph), 0600); err != nil {
		t.Fatal(err)
	}
	jsonRun := func(args ...string) map[string]any {
		t.Helper()
		got := runCLI(t, dir, append(args, "--json")...)
		var body map[string]any
		if got.status != 0 || json.Unmarshal([]byte(got.stdout), &body) != nil {
			t.Fatalf("%v: %+v", args, got)
		}
		return body
	}
	const root = "00000001"
	before := jsonRun("flow", "show", root)["revision"].(string)
	jsonRun("flow", "set", root, "--if-match", before, "--file", path)
	loaded := jsonRun("flow", "show", root)
	if loaded["flow"].(map[string]any)["current_id"] != "start" {
		t.Fatalf("attached: %+v", loaded)
	}
	stale := runCLI(t, dir, "flow", "clear", root, "--if-match", before, "--json")
	if stale.status == 0 || !strings.Contains(stale.stdout, "stale") {
		t.Fatalf("stale clear: %+v", stale)
	}
	runUnchanged(t, dir, "done", root, "--dry-run")
	configured := storeBytes(t, dir)
	done := jsonRun("done", root)
	completed := storeBytes(t, dir)
	touched := done["touched"].([]any)
	if len(touched) != 3 || done["skipped_steps"].([]any)[0] != "water" {
		t.Fatalf("counted wrong steps: %+v", done)
	}
	one, two := touched[1].(map[string]any), touched[2].(map[string]any)
	if one["id"] == two["id"] || one["scheduled"] != "2026-07-23" || one["deferred"] != true || two["available"] != true {
		t.Fatalf("children: %+v %+v", one, two)
	}
	jsonRun("undo")
	if storeBytes(t, dir) != configured {
		t.Fatal("undo did not restore both rule and tasks")
	}
	jsonRun("redo")
	if storeBytes(t, dir) != completed {
		t.Fatal("redo minted different task ids")
	}
	id := one["id"].(string)
	show := jsonRun("flow", "show", id)
	if show["weather_hold"].(map[string]any)["condition"] != "dry" {
		t.Fatalf("weather: %v", show)
	}
	jsonRun("flow", "weather-ready", id, "--if-match", show["revision"].(string))
	if row := jsonRun("show", id); row["scheduled"] != "2026-07-23" || row["weather_hold"] != nil || row["available"] != false {
		t.Fatalf("weather-ready: %v", row)
	}
	jsonRun("check")
}
