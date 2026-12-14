package tui

import (
	"strings"
	"testing"
)

// A task left to a named agent (`mode: open`, agent decides) can have its
// briefing edited in the delegate modal without forcing a mode onto it, and
// its compact row names the agent rather than the raw word `open`.
func TestDelegateModalKeepsAgentDecides(t *testing.T) {
	const fixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0003","title":"Work"}
{"type":"task","id":"aaaa0007","parent":"aaaa0003","state":"TODO","title":"Left to clara","delegation":{"kind":"agent","mode":"open","status":"ready","at":"2026-07-10T09:00:00Z","agent":"clara"}}
`
	harness := newModelHarness(t, harnessOptions{live: fixture})
	modal := openDelegateModal(t, harness, "aaaa0007")
	if got := modal.Value(delegateFieldMode); got != "open" {
		t.Fatalf("mode prefilled as %q", got)
	}
	modal.SetValue(delegateFieldNote, "Take your time.")
	harness.pressKeys("\r")
	line := taskLineIn(harness.content(), "aaaa0007")
	if !strings.Contains(line, `"mode":"open"`) || !strings.Contains(line, `"agent":"clara"`) ||
		!strings.Contains(line, `"note":"Take your time."`) {
		t.Fatalf("the briefing edit did not keep agent decides:\n%s\nflash %q", line, harness.model.FlashMessage())
	}
	if got := defaultMode(map[string]string{"mode": "open", "agent": "clara"}); got != "clara" {
		t.Errorf("row word = %q, want the agent's name", got)
	}
	if got := defaultMode(map[string]string{"mode": "research", "agent": "clara"}); got != "research" {
		t.Errorf("row word = %q", got)
	}
}
