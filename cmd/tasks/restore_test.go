package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreCLI(t *testing.T) {
	const fixture = `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Study"}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"DONE","title":"Measure","closed":"2026-06-01"}
`
	dir := seedStore(t, fixture)
	run := func(args ...string) string {
		t.Helper()
		r := runCLI(t, dir, append(args, "--json")...)
		if r.status != 0 || !json.Valid([]byte(r.stdout)) {
			t.Fatalf("%v: %+v", args, r)
		}
		return r.stdout
	}
	run("archive")
	pair := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "archive.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return storeBytes(t, dir) + string(data)
	}
	before := pair()
	var preview struct {
		Data struct {
			Destination string `json:"destination_id"`
			Restored    bool
		}
		Meta struct {
			Revision string `json:"store_revision"`
		}
	}
	if err := json.Unmarshal([]byte(run("restore", "aaaa0003", "--dry-run")), &preview); err != nil || preview.Data.Destination != "aaaa0002" || preview.Data.Restored || preview.Meta.Revision == "" || pair() != before {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	run("restore", "aaaa0003", "--if-match", preview.Meta.Revision)
	restored := pair()
	if row := recordFor(t, dir, "aaaa0003"); row["state"] != "TODO" || row["parent"] != "aaaa0002" || row["closed"] != nil {
		t.Fatalf("restored: %v", row)
	}
	run("undo")
	if pair() != before {
		t.Fatal("undo changed the archive")
	}
	run("redo")
	if pair() != restored {
		t.Fatal("redo changed live task")
	}
	run("project", "archive", "aaaa0002", "--force")
	var sections struct{ Data []struct{ ID string } }
	if err := json.Unmarshal([]byte(run("restore", "--sections")), &sections); err != nil || len(sections.Data) != 1 || sections.Data[0].ID != "aaaa0002" {
		t.Fatalf("sections: %+v %v", sections, err)
	}
	run("restore", "aaaa0002")
	run("check", "--all-files")
}
