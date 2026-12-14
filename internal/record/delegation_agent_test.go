package record

import (
	"reflect"
	"strings"
	"testing"
)

// agent is appended after note, which is where an older binary that keeps it
// as an unknown member emits it, so old and new writers agree byte for byte.
func TestAgentIsAppendedAfterNote(t *testing.T) {
	marker := map[string]any{"agent": "clara", "note": "brief", "kind": "agent", "mode": "research",
		"status": "ready", "at": "2026-12-14T18:02:11Z"}
	want := []string{"kind", "mode", "status", "at", "note", "agent"}
	if got := DelegationOrderedKeys(marker, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("ordered keys = %#v, want %#v", got, want)
	}
	if got := DelegationUnknownKeys(marker); len(got) != 0 {
		t.Fatalf("unknown keys = %#v, want agent to be known", got)
	}
	if got := DelegationErrors(marker); len(got) != 0 {
		t.Fatalf("errors = %#v", got)
	}
}

func TestAgentNameGrammar(t *testing.T) {
	for _, good := range []string{"clara", "Clara", "wren-2", "a", "a.b_c", "x" + strings.Repeat("y", 63)} {
		if message := AgentNameError(good); message != "" {
			t.Errorf("AgentNameError(%q) = %q, want accepted", good, message)
		}
	}
	for _, bad := range []string{"", "@work", "pat@localhost", "any", "None", "off", "POOL",
		"two words", " clara", "9lives", "-x", "x" + strings.Repeat("y", 64), "café"} {
		if message := AgentNameError(bad); message == "" {
			t.Errorf("AgentNameError(%q) accepted, want refused", bad)
		}
	}
	if !SameAgent("Clara", "clara") || SameAgent("clara", "wren") {
		t.Fatal("SameAgent must compare case-insensitively")
	}
}

func TestStoredAgentRules(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{"kind": "agent", "mode": "research", "status": "ready",
			"at": "2026-12-14T18:02:11Z", "agent": "clara"}
	}
	human := map[string]any{"kind": "human", "status": "delegated", "assignee": "pat@example.com",
		"at": "2026-12-14T18:02:11Z", "agent": "clara"}
	if got := DelegationErrors(human); len(got) != 1 || !strings.Contains(got[0], "only allowed on an agent") {
		t.Fatalf("human with agent: %#v", got)
	}
	bad := base()
	bad["agent"] = "@work"
	if got := DelegationErrors(bad); len(got) != 1 || !strings.HasPrefix(got[0], "delegation.agent ") {
		t.Fatalf("bad name: %#v", got)
	}
	notString := base()
	notString["agent"] = 7.0
	if got := DelegationErrors(notString); len(got) != 1 {
		t.Fatalf("non-string: %#v", got)
	}
	claimed := base()
	claimed["status"], claimed["assignee"] = "claimed", "Clara"
	if got := DelegationErrors(claimed); len(got) != 0 {
		t.Fatalf("claim by the reserved agent, any case: %#v", got)
	}
	// A Tasks before 1.26 ignores the reservation when it claims. The file it
	// leaves must stay valid here, or one old claim would lock every write.
	claimed["assignee"] = "wren"
	if got := DelegationErrors(claimed); len(got) != 0 {
		t.Fatalf("claim by another worker through an old writer: %#v", got)
	}
}

// A mode is optional only when a named agent holds the authority: the pool
// still needs one, and a stated mode is still held to the vocabulary.
func TestModeIsOptionalOnlyForANamedAgent(t *testing.T) {
	named := map[string]any{"kind": "agent", "status": "ready", "at": "2026-12-14T18:02:11Z", "agent": "clara"}
	if got := DelegationErrors(named); len(got) != 0 {
		t.Fatalf("modeless named agent: %#v", got)
	}
	pool := map[string]any{"kind": "agent", "status": "ready", "at": "2026-12-14T18:02:11Z"}
	if got := DelegationErrors(pool); len(got) != 1 || !strings.HasPrefix(got[0], "delegation.mode") {
		t.Fatalf("modeless pool: %#v", got)
	}
	blank := map[string]any{"kind": "agent", "status": "ready", "at": "2026-12-14T18:02:11Z", "agent": ""}
	if got := DelegationErrors(blank); len(got) == 0 {
		t.Fatal("an empty agent must not stand in for a mode")
	}
	named["mode"] = "vibes"
	if got := DelegationErrors(named); len(got) != 1 || !strings.HasPrefix(got[0], "delegation.mode") {
		t.Fatalf("bad stated mode: %#v", got)
	}
	if DelegationModeLabel("") != "" || DelegationModeLabel("refine") != " (refine)" {
		t.Fatal("mode label")
	}
}
