package main

import (
	"strings"
	"testing"
)

// The CLI journey: approve and delegate prints where the work went, the
// queue narrows by agent, another worker's claim names the reservation, and
// one undo takes the whole approval back.
func TestApproveAndDelegateFromTheCLI(t *testing.T) {
	dir := seedStore(t, batchFixture)
	before := storeBytes(t, dir)

	pool := runPinned(t, dir, "approve", "ccee0002", "--agent", "any")
	if pool.status != 1 || !strings.Contains(pool.stderr, "an agent-pool delegation needs a mode") {
		t.Fatalf("pool with no mode: exit %d %q", pool.status, pool.stderr)
	}
	if done := runPinned(t, dir, "approve", "ccee0002", "--delegate", "research", "--done"); done.status != 1 ||
		!strings.Contains(done.stderr, "a completed task cannot be delegated") {
		t.Fatalf("--done with a delegation: exit %d %q", done.status, done.stderr)
	}
	if storeBytes(t, dir) != before {
		t.Fatal("a refusal wrote")
	}

	single := runPinned(t, dir, "approve", "ccee0002", "--delegate", "research", "--agent", "clara", "--note", "Find the form.")
	if single.status != 0 || single.stdout != "approved → agent-ready (research) for clara: Renew the passport\n" {
		t.Fatalf("single: exit %d %q %q", single.status, single.stdout, single.stderr)
	}
	// No mode: Clara decides how far to go, and the rows say only whom the
	// work waits for.
	batch := runPinned(t, dir, "approve", "ccee0003", "ccee0004", "--agent", "Clara")
	if batch.status != 0 || batch.stdout != "approved 2 proposals → agent-ready (agent decides) for Clara\n" {
		t.Fatalf("batch: exit %d %q %q", batch.status, batch.stdout, batch.stderr)
	}
	person := runPinned(t, dir, "approve", "ccee0005", "ccee0006", "--to", "pat@example.com")
	if person.status != 0 || person.stdout != "approved 2 proposals → delegated → pat@example.com (WAITING)\n" {
		t.Fatalf("person: exit %d %q %q", person.status, person.stdout, person.stderr)
	}

	listed := runPinned(t, dir, "list", "--agent-ready", "--agent", "clara")
	for _, want := range []string{"agent-ready (research) for clara: Renew the passport",
		"agent-ready (agent decides) for Clara: Book the dentist", "agent-ready (agent decides) for Clara: Order printer ink"} {
		if !strings.Contains(listed.stdout, want) {
			t.Errorf("list --agent clara missing %q:\n%s", want, listed.stdout)
		}
	}
	if pool := runPinned(t, dir, "list", "--agent-ready", "--agent", "none"); strings.Contains(pool.stdout, "for clara") {
		t.Errorf("--agent none listed a reservation:\n%s", pool.stdout)
	}
	if wrong := runPinned(t, dir, "list", "--agent", "clara"); wrong.status == 0 {
		t.Error("--agent without --agent-ready must be refused")
	}

	claim := runPinned(t, dir, "claim", "ccee0002", "--worker", "wren", "--json")
	if claim.status != 1 || !strings.Contains(claim.stdout, `"reserved_for":"clara"`) ||
		!strings.Contains(claim.stderr, "conflict: reserved for clara") {
		t.Fatalf("claim by another worker: exit %d %q %q", claim.status, claim.stdout, claim.stderr)
	}
	// The worker's agent is the first segment of its id: another agent's
	// session is refused, one of clara's own sessions claims, and only that
	// exact session may release.
	if other := runPinned(t, dir, "claim", "ccee0002", "--worker", "wren/claude-opus-5/1"); other.status != 1 ||
		!strings.Contains(other.stderr, "conflict: reserved for clara") {
		t.Fatalf("claim by another agent's session: exit %d %q", other.status, other.stderr)
	}
	session := "clara/claude-opus-5/9a11d0c2"
	if mine := runPinned(t, dir, "claim", "ccee0002", "--worker", session); mine.status != 0 {
		t.Fatalf("claim by a clara session: exit %d %q", mine.status, mine.stderr)
	}
	if sibling := runPinned(t, dir, "release", "ccee0002", "--worker", "clara/claude-opus-5/other"); sibling.status != 1 {
		t.Fatalf("release by another clara session: exit %d %q", sibling.status, sibling.stderr)
	}
	if released := runPinned(t, dir, "release", "ccee0002", "--worker", session); released.status != 0 {
		t.Fatalf("release by the holding session: exit %d %q", released.status, released.stderr)
	}
	if mine := runPinned(t, dir, "claim", "ccee0002", "--worker", "clara"); mine.status != 0 {
		t.Fatalf("claim by clara: exit %d %q", mine.status, mine.stderr)
	}

	targets := runPinned(t, dir, "delegation-targets")
	if targets.status != 0 || !strings.Contains(targets.stdout, "pat@example.com") ||
		!strings.Contains(targets.stdout, "clara · research") {
		t.Fatalf("delegation-targets: %q %q", targets.stdout, targets.stderr)
	}

	// delegate --agent any puts a reservation back in the pool; a modeless
	// one needs a mode stated for that.
	back := runPinned(t, dir, "delegate", "ccee0004", "research", "--agent", "any")
	if back.status != 0 || back.stdout != "agent-ready (research): Order printer ink\n" {
		t.Fatalf("delegate --agent any: exit %d %q %q", back.status, back.stdout, back.stderr)
	}
}

// Moving a reservation back to the pool without a mode keeps the task's own
// mode: nothing about the work's authority changed.
func TestDelegateAgentAnyKeepsTheCurrentMode(t *testing.T) {
	dir := seedStore(t, batchFixture)
	if result := runPinned(t, dir, "delegate", "ccee0008", "refine", "--agent", "clara"); result.status != 0 {
		t.Fatalf("delegate: %q", result.stderr)
	}
	back := runPinned(t, dir, "delegate", "ccee0008", "--agent", "any")
	if back.status != 0 || back.stdout != "agent-ready (refine): Accepted work\n" {
		t.Fatalf("--agent any: exit %d %q %q", back.status, back.stdout, back.stderr)
	}
}
