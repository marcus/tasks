package record

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The vectors are the cross-repo contract: Daymark's MCP layer tests its
// worker identity against the same file.
func TestAgentSlugVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agent-slug", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Slug []struct {
			Display string `json:"display"`
			Agent   string `json:"agent"`
		} `json:"slug"`
		Identity []struct {
			Identity string `json:"identity"`
			Agent    string `json:"agent"`
		} `json:"identity"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Slug) == 0 || len(vectors.Identity) == 0 {
		t.Fatal("no vectors")
	}
	for _, vector := range vectors.Slug {
		if got := AgentSlug(vector.Display); got != vector.Agent {
			t.Errorf("AgentSlug(%q) = %q, want %q", vector.Display, got, vector.Agent)
		}
		// A slug is a fixed point: slugging an agent name gives it back.
		if vector.Agent != "" && AgentSlug(vector.Agent) != vector.Agent {
			t.Errorf("AgentSlug(%q) is not a fixed point", vector.Agent)
		}
	}
	for _, vector := range vectors.Identity {
		if got := AgentFromIdentity(vector.Identity); got != vector.Agent {
			t.Errorf("AgentFromIdentity(%q) = %q, want %q", vector.Identity, got, vector.Agent)
		}
	}
}

func FuzzAgentSlugIsValidOrEmpty(f *testing.F) {
	for _, seed := range []string{"Claude Code", "", "--", "Any", "a/b"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, display string) {
		slug := AgentSlug(display)
		if slug != "" && (AgentNameError(slug) != "" || AgentSlug(slug) != slug) {
			t.Fatalf("AgentSlug(%q) = %q is not a stable valid name", display, slug)
		}
		if agent := AgentFromIdentity(display); agent != "" && AgentNameError(agent) != "" {
			t.Fatalf("AgentFromIdentity(%q) = %q is not a valid name", display, agent)
		}
	})
}
