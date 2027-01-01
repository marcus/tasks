package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHandoverOnTheCommandLine(t *testing.T) {
	dir := seedStore(t, delegationNoteFixture)
	do := func(status int, argv ...string) cliResult {
		t.Helper()
		result := runCLI(t, dir, argv...)
		if result.status != status {
			t.Fatalf("%v: exit %d, want %d: %s%s", argv, result.status, status, result.stdout, result.stderr)
		}
		return result
	}
	says := func(result cliResult, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(result.stdout+result.stderr, part) {
				t.Errorf("missing %q in:\n%s%s", part, result.stdout, result.stderr)
			}
		}
	}
	do(0, "delegate", "ffff0002", "research")
	do(0, "claim", "ffff0002", "--worker", "clara/1")
	const at = "2026-07-20T12:00:00Z"
	says(do(1, "progress", "ffff0002", "Reading", "--worker", "clara/1"), "missing --claimed-at")
	says(do(1, "progress", "ffff0002", "Reading", "--worker", "clara/1", "--claimed-at", "2026-07-20T11:59:59Z"), "requires a matching claim")
	says(do(1, "progress", "ffff0002", "Reading"), "missing worker id")
	says(do(1, "progress", "ffff0002", "Reading", "--worker", "wren", "--claimed-at", at), "requires a matching claim")
	says(do(0, "progress", "ffff0002", "Reading", "the", "quotes", "--worker", "clara/1", "--claimed-at", at), "progress: Ship the thing")
	says(do(0, "progress", "ffff0002", "Again", "--worker", "clara/1", "--claimed-at", at), "not written", "next in 15 s")
	says(do(0, "progress", "ffff0002", "Again", "--worker", "clara/1", "--claimed-at", at, "--json"), `"written":false,"retry_after_seconds":15`)
	says(do(0, "list", "--delegated"), "claimed by clara/1: Ship the thing", "progress: Reading the quotes")
	says(do(0, "list", "--awaiting-review"), "No matching tasks.")

	says(do(1, "result", "ffff0002", "--worker", "clara/1", "--claimed-at", at), "usage: tasks result")
	says(do(1, "result", "ffff0002", "text", "--file", "-", "--worker", "clara/1", "--claimed-at", at), "usage: tasks result")
	withStdin(t, "Go with two.\r\n\r\nIt has a warranty.\n", func() {
		says(do(0, "result", "ffff0002", "--file", "-", "--work-ref", "pr/1", "--worker", "clara/1", "--claimed-at", at, "--json"), `"written":true`,
			`"result":{"summary":"Go with two.\n\nIt has a warranty.","at":"2026-07-20T12:00:00Z","worker":"clara/1","claimed_at":"2026-07-20T12:00:00Z"}`)
	})
	says(do(0, "list", "--awaiting-review"), "result from clara/1: Ship the thing", "result: Go with two. …")
	says(do(0, "show", "ffff0002"), "progress:  Reading the quotes", "result:    Go with two.", "             It has a warranty.")
	says(do(1, "list", "--awaiting-review", "--delegated"), "cannot be combined")
	says(do(1, "list", "--awaiting-review", "--done"), "only valid with --open")

	says(do(1, "send-back", "ffff0002"), "usage: tasks send-back")
	says(do(0, "send-back", "ffff0002", "--note", "How long?"), "sent back to clara: Ship the thing")
	says(do(0, "show", "ffff0002"), "sent back: How long?", "Result from clara: Go with two.", "Sent back: How long?")
	says(do(0, "list", "--agent-ready", "--agent", "clara"), "sent back: How long?")
	says(do(1, "send-back", "ffff0002", "--note", "Again"), "no result is waiting for review")

	// A release files the waiting result, and its note goes below it.
	do(0, "claim", "ffff0002", "--worker", "clara/1")
	var task map[string]any
	if err := json.Unmarshal([]byte(do(0, "show", "ffff0002", "--json").stdout), &task); err != nil {
		t.Fatal(err)
	}
	again := task["delegation"].(map[string]any)["at"].(string)
	says(do(1, "result", "ffff0002", "Two years.", "--worker", "clara/1", "--claimed-at", again, "--work-ref", "--json"), "expects a value")
	do(0, "result", "ffff0002", "Two years.", "--worker", "clara/1", "--claimed-at", again, "--work-ref", "off")
	do(0, "defer", "ffff0002", "2099-01-01")
	says(do(0, "list", "--awaiting-review"), "result: Two years.")
	do(0, "release", "ffff0002", "--worker", "clara/1", "--note", "Blocked.")
	says(do(0, "show", "ffff0002"), "Result from clara: Two years.", "Blocked.", "pr/1")
}
