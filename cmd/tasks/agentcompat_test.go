package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/marcus/tasks/internal/determinism"
)

// A file a 1.26 writer reserved for a named agent, rewritten by the released
// v1.25.0 binary, must be the same bytes this build writes for the same
// commands. v1.25 keeps `agent` as an unknown delegation member and emits it
// after the known keys, which is exactly where 1.26 declares it, so old and new
// writers cannot churn the line between them.
func TestNamedAgentRoundTripsByteForByteWithV125(t *testing.T) {
	replayV125Fixture(t, "delegation-agent-v1.25", [][]string{
		{"priority", "ccee0002", "A"},
		{"delegate", "ccee0002", "--note", "Find the renewal form"},
		{"claim", "ccee0002", "--worker", "clara"},
		{"workref", "ccee0002", "https://example.com/x"},
		{"release", "ccee0002", "--worker", "clara"},
	})
}

// "Agent decides" is stored as the mode word `open`, which v1.25 reads with a
// vocabulary warning and keeps writing around. (A missing mode would have made
// v1.25 refuse the whole file.) Its ordinary writes on the task match ours.
func TestOpenModeRoundTripsByteForByteWithV125(t *testing.T) {
	replayV125Fixture(t, "delegation-agent-open-v1.25", [][]string{
		{"priority", "ccee0002", "A"},
		{"retitle", "ccee0002", "Renew the passport online"},
		{"state", "ccee0002", "NEXT"},
		{"tag", "ccee0002", "+errands"},
	})
}

func replayV125Fixture(t *testing.T, name string, commands [][]string) {
	t.Helper()
	fixture := filepath.Join("..", "..", "testdata", "fixtures", "compat", name)
	before, err := os.ReadFile(filepath.Join(fixture, "before.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(fixture, "after-v1.25.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	dir := seedStore(t, string(before))
	previous := env
	env = determinism.Env{
		"TASKS_FILE":      filepath.Join(dir, "tasks.jsonl"),
		"TASKS_ARCHIVE":   filepath.Join(dir, "archive.jsonl"),
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "cfg"),
		"TASKS_PIN_NOW":   "2026-12-14T18:00:00Z",
		"TASKS_DEVICE":    "fixture",
		"TZ":              "UTC",
	}
	defer func() { env = previous }()
	for _, argv := range commands {
		stdout, stderr := captureOutput(t, func() int { return run(argv) })
		if stdout.status != 0 {
			t.Fatalf("%v: exit %d %s", argv, stdout.status, stderr.text)
		}
	}
	if got := storeBytes(t, dir); got != string(want) {
		t.Fatalf("this build and v1.25 wrote different bytes:\n got: %s\nwant: %s", got, want)
	}
}
