package application

import (
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

// ADR 0019: the CLI and HTTP order a view through these two commands, which
// keep the schema gate every write has.
func TestViewOrderCommandsWriteAndKeepTheSchemaGate(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	ordered := h.app.OrderView("today", []string{fixPlants, fixGarden}, "", nil)
	if ordered.Status != store.MutationOK || strings.Join(ordered.TouchedIDs, ",") != fixGarden+","+fixPlants {
		t.Fatalf("order: %+v", ordered)
	}
	if !strings.Contains(h.read(), `"ranks":{"today":`) {
		t.Fatalf("no ranks written: %s", h.read())
	}
	if cleared := h.app.ClearViewOrder("today", "", nil); cleared.Status != store.MutationOK || strings.Contains(h.read(), `"ranks"`) {
		t.Fatalf("clear: %+v", cleared)
	}

	future := `{"type":"meta","version":99}` + "\n"
	gated := newHarness(t, harnessOptions{live: future})
	for name, run := range map[string]func() Outcome{
		"order": func() Outcome { return gated.app.OrderView("today", []string{fixGarden}, "", nil) },
		"clear": func() Outcome { return gated.app.ClearViewOrder("today", "", nil) },
	} {
		if result := run(); result.Status != store.MutationUnsupportedSchema || len(result.Errors) == 0 {
			t.Fatalf("%s behind the gate: %+v", name, result)
		}
	}
	if gated.read() != future {
		t.Fatal("a gated order wrote")
	}
}
