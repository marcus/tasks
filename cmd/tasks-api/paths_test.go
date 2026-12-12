package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/determinism"
)

func TestPrivateLibraryProbe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	for _, key := range []string{"TASKS_FILE", "TASKS_DIR", "TASKS_ARCHIVE"} {
		t.Setenv(key, "")
	}
	if err := os.Mkdir(filepath.Join(home, "tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		config              string
		configured, partial bool
	}{
		{"timezone = America/Los_Angeles", false, false},
		{"file = ~/custom.jsonl", false, true},
		{"dir = ~/Lists", true, false},
		{"dir=~/Lists", true, false},
	} {
		if err := os.WriteFile(filepath.Join(home, "tasks", "config"), []byte(tt.config+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := printPaths(&out, config.Resolve("", determinism.OSEnv(), nil)); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Configured, Partial bool
			File, Archive       string
		}
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Configured != tt.configured || got.Partial != tt.partial {
			t.Fatalf("%q: %+v", tt.config, got)
		}
		if got.Configured {
			if got.File != filepath.Join(home, "Lists", "tasks.jsonl") || got.Archive != filepath.Join(home, "Lists", "archive.jsonl") {
				t.Fatalf("wrong library: %+v", got)
			}
		} else if got.File != "" || got.Archive != "" {
			t.Fatal("returned incomplete pair")
		}
		if _, err := os.Stat(filepath.Join(home, "Lists")); !os.IsNotExist(err) {
			t.Fatal("probe created a library")
		}
	}
}
