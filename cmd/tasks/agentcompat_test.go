package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// The real released binary, when one is named: TASKS_COMPAT_V125_BIN points at
// a Tasks v1.25.x executable (on aerie, the Homebrew `tasks` before 1.26). It
// loads a library holding `"mode":"open"` with a warning, not an error, and
// keeps writing it. A missing mode, which is what "agent decides" would have
// been without the reserved word, is the contrast: v1.25 refuses that file.
// Skipped when no binary is named, so CI stays hermetic; the recorded fixtures
// above carry the same facts for every run.
func TestV125BinaryLoadsAnOpenModeLibrary(t *testing.T) {
	binary := os.Getenv("TASKS_COMPAT_V125_BIN")
	if binary == "" {
		t.Skip("TASKS_COMPAT_V125_BIN not set")
	}
	version, err := exec.Command(binary, "version", "--json").Output()
	if err != nil || !strings.Contains(strings.Replace(string(version), `"version":"v`, `"version":"`, 1), `"version":"1.25.`) {
		t.Fatalf("%s is not Tasks v1.25: %s %v", binary, version, err)
	}
	fixture := filepath.Join("..", "..", "testdata", "fixtures", "compat", "delegation-agent-open-v1.25", "before.jsonl")
	open, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	runV125 := func(contents string, argv ...string) (string, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "tasks.jsonl"), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		command := exec.Command(binary, argv...)
		command.Env = []string{"HOME=" + dir, "TASKS_DIR=" + dir, "XDG_CONFIG_HOME=" + filepath.Join(dir, "cfg"),
			"XDG_STATE_HOME=" + filepath.Join(dir, "state"), "TZ=UTC", "PATH=/usr/bin:/bin"}
		output, err := command.CombinedOutput()
		return string(output), err
	}

	checked, err := runV125(string(open), "check")
	if err != nil || !strings.Contains(checked, `warn`) || !strings.Contains(checked, `delegation.mode "open"`) ||
		strings.Contains(checked, "error  ") || !strings.Contains(checked, "no structural errors") {
		t.Fatalf("v1.25 check of an open library: %v\n%s", err, checked)
	}
	if written, err := runV125(string(open), "priority", "ccee0003", "A"); err != nil {
		t.Fatalf("v1.25 refused a write to an open library: %v\n%s", err, written)
	}

	missing := strings.Replace(string(open), `"mode":"open",`, "", 1)
	if missing == string(open) {
		t.Fatal("fixture has no open mode to remove")
	}
	if refused, err := runV125(missing, "check"); err == nil || !strings.Contains(refused, `delegation.mode nil`) {
		t.Fatalf("v1.25 accepted a missing mode, so the reserved word would not be needed: %v\n%s", err, refused)
	}
}
