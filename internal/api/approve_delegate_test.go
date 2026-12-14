package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// The single approve route takes `{"delegate": {…}}`, the delegate route's
// own body, and writes what a batch of one with the same member writes.
func TestApproveWithADelegateBodyMatchesTheBatch(t *testing.T) {
	alone, batched := newBatchHarness(t), newBatchHarness(t)
	delegate := map[string]any{"mode": "research", "agent": "clara", "note": "Find the form."}
	body, _ := json.Marshal(map[string]any{"delegate": delegate})
	one := alone.json("POST", "/api/v1/tasks/"+batchDentist+"/approve", string(body),
		alone.withIfMatch(alone.etagOf(batchDentist)))
	assertStatus(t, one, 200)
	if one.data()["state"] != "TODO" {
		t.Fatalf("state = %v", one.data()["state"])
	}
	marker, _ := one.data()["delegation"].(map[string]any)
	if marker["agent"] != "clara" || marker["mode"] != "research" || marker["note"] != "Find the form." {
		t.Fatalf("delegation = %v", marker)
	}
	many := batched.decide(batched.batchBody("approve", map[string]any{"delegate": delegate}, batchDentist))
	assertStatus(t, many, 200)
	if string(alone.storeBytes()) != string(batched.storeBytes()) {
		t.Fatal("the single route and a batch of one wrote different bytes")
	}
	for _, h := range []*harness{alone, batched} {
		if label := h.get("/api/v1/history").dig("data", "undo"); label != "approve and delegate proposal: Book the dentist → clara (research)" {
			t.Errorf("label = %v", label)
		}
	}
}

func TestApproveDelegateRefusals(t *testing.T) {
	h := newBatchHarness(t)
	before := string(h.storeBytes())
	approve := func(query, body string) answer {
		return h.json("POST", "/api/v1/tasks/"+batchDentist+"/approve"+query, body,
			h.withIfMatch(h.etagOf(batchDentist)))
	}
	assertError(t, approve("?complete=true", `{"delegate":{"mode":"research"}}`), 422, "validation_failed")
	assertError(t, approve("", `{"delegate":"research"}`), 422, "validation_failed")
	assertError(t, approve("", `{"delegate":{"mode":"research","colour":"red"}}`), 422, "validation_failed")
	bad := approve("", `{"delegate":{"mode":"research","agent":"@work"}}`)
	assertError(t, bad, 422, "validation_failed")
	if !strings.Contains(bad.message(), `agent "@work"`) {
		t.Errorf("message = %q", bad.message())
	}
	assertError(t, approve("", `{"delegate":{"mode":"vibes"}}`), 422, "validation_failed")
	assertError(t, h.decide(h.batchBody("reject", map[string]any{"delegate": map[string]any{"mode": "research"}}, batchDentist)),
		422, "validation_failed")
	assertError(t, h.decide(h.batchBody("approve", map[string]any{"complete": true,
		"delegate": map[string]any{"mode": "research"}}, batchDentist)), 422, "validation_failed")
	if string(h.storeBytes()) != before {
		t.Fatal("a refusal wrote")
	}
}

// A named agent on the delegate route reserves the task: another worker's
// claim is a 409 naming who it waits for, the agent's own claim succeeds, and
// the agent-ready list narrows by reservation.
func TestNamedAgentOverHTTP(t *testing.T) {
	h := newBatchHarness(t)
	delegated := h.json("POST", "/api/v1/tasks/"+batchAccepted+"/delegate",
		`{"mode":"implement","agent":"Clara"}`, h.withIfMatch(h.etagOf(batchAccepted)))
	assertStatus(t, delegated, 200)
	if marker, _ := delegated.data()["delegation"].(map[string]any); marker["agent"] != "Clara" {
		t.Fatalf("delegation = %v", marker)
	}
	assertStrings(t, h.get("/api/v1/tasks?scope=agent_ready&agent=clara").ids(), []string{batchAccepted}, "agent=clara")
	assertStrings(t, h.get("/api/v1/tasks?scope=agent_ready&agent=none").ids(), []string{}, "agent=none")
	assertStrings(t, h.get("/api/v1/tasks?scope=agent_ready&agent=any").ids(), []string{batchAccepted}, "agent=any")
	assertError(t, h.get("/api/v1/tasks?agent=clara"), 422, "validation_failed")

	refused := h.json("POST", "/api/v1/tasks/"+batchAccepted+"/claim", `{"worker":"wren"}`,
		h.withIfMatch(h.etagOf(batchAccepted)))
	assertError(t, refused, 409, "conflict")
	if refused.dig("error", "details", "reserved_for") != "Clara" {
		t.Fatalf("details = %s", refused.Body)
	}
	other := h.json("POST", "/api/v1/tasks/"+batchAccepted+"/claim", `{"worker":"wren/clara/1"}`,
		h.withIfMatch(h.etagOf(batchAccepted)))
	assertError(t, other, 409, "conflict")
	if other.dig("error", "details", "reserved_for") != "Clara" {
		t.Fatalf("details = %s", other.Body)
	}
	// A worker id's agent is its first segment, so a clara session claims.
	assertStatus(t, h.json("POST", "/api/v1/tasks/"+batchAccepted+"/claim", `{"worker":"clara/claude-opus-5/s1"}`,
		h.withIfMatch(h.etagOf(batchAccepted))), 200)
	assertError(t, h.json("POST", "/api/v1/tasks/"+batchAccepted+"/release", `{"worker":"clara/claude-opus-5/s2"}`,
		h.withIfMatch(h.etagOf(batchAccepted))), 409, "conflict")
	assertStatus(t, h.json("POST", "/api/v1/tasks/"+batchAccepted+"/release", `{"worker":"clara/claude-opus-5/s1"}`,
		h.withIfMatch(h.etagOf(batchAccepted))), 200)
	assertStatus(t, h.json("POST", "/api/v1/tasks/"+batchAccepted+"/claim", `{"worker":"clara"}`,
		h.withIfMatch(h.etagOf(batchAccepted))), 200)

	// The snapshot lists where work went, newest first.
	targets, _ := h.get("/api/v1/snapshot").dig("data", "delegation_targets").([]any)
	if len(targets) != 1 {
		t.Fatalf("targets = %v", targets)
	}
	if first, _ := targets[0].(map[string]any); first["agent"] != "clara" || first["mode"] != "implement" || first["kind"] != "agent" {
		t.Fatalf("target = %v", first)
	}
}

// Over HTTP a named agent needs no mode, on the delegate route and inside an
// approval; the pool still does.
func TestModelessNamedAgentOverHTTP(t *testing.T) {
	h := newBatchHarness(t)
	delegated := h.json("POST", "/api/v1/tasks/"+batchAccepted+"/delegate", `{"agent":"clara"}`,
		h.withIfMatch(h.etagOf(batchAccepted)))
	assertStatus(t, delegated, 200)
	if marker, _ := delegated.data()["delegation"].(map[string]any); marker["agent"] != "clara" || marker["mode"] != "open" {
		t.Fatalf("delegation = %v", marker)
	}
	approved := h.json("POST", "/api/v1/tasks/"+batchDentist+"/approve", `{"delegate":{"agent":"clara"}}`,
		h.withIfMatch(h.etagOf(batchDentist)))
	assertStatus(t, approved, 200)
	// `open` (agent decides) belongs to a named agent: refused on the pool.
	assertError(t, h.json("POST", "/api/v1/tasks/"+batchInk+"/approve", `{"delegate":{"mode":"open"}}`,
		h.withIfMatch(h.etagOf(batchInk))), 422, "validation_failed")
	pool := h.json("POST", "/api/v1/tasks/"+batchInk+"/approve", `{"delegate":{}}`,
		h.withIfMatch(h.etagOf(batchInk)))
	assertError(t, pool, 422, "validation_failed")
	if !strings.Contains(pool.message(), "an agent-pool delegation needs a mode") {
		t.Fatalf("message = %q", pool.message())
	}
}
