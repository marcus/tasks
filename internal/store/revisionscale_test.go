package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcus/tasks/internal/ranks"
	"github.com/marcus/tasks/internal/record"
)

// joinedLocationFingerprint is the location fingerprint as it was spelled
// before the sibling prefix was shared: the whole [parent, siblings,
// structure, ranks?] array joined and then hashed. The shared-prefix digest
// must agree with it byte for byte, or every stored If-Match goes stale.
func joinedLocationFingerprint(t *testing.T, records []record.Record, index int) string {
	t.Helper()
	siblings := map[string][]json.RawMessage{}
	for _, parsed := range records {
		id := fieldRaw(parsed, "id")
		if id == nil || string(id) == "null" {
			continue
		}
		parent, err := canonical(fieldRaw(parsed, "parent"))
		if err != nil {
			continue
		}
		value, err := canonical(id)
		if err != nil {
			continue
		}
		siblings[string(parent)] = append(siblings[string(parent)], value)
	}
	parsed := records[index]
	end := subtreeEnd(records, index)
	structural := []json.RawMessage{}
	for _, child := range records[index:end] {
		triple, err := canonicalAll(fieldRaw(child, "type"), fieldRaw(child, "id"), fieldRaw(child, "parent"))
		if err != nil {
			t.Fatal(err)
		}
		structural = append(structural, jsonArray(triple...))
	}
	parent, err := canonical(fieldRaw(parsed, "parent"))
	if err != nil {
		t.Fatal(err)
	}
	parts := []json.RawMessage{parent, jsonArray(siblings[string(parent)]...), jsonArray(structural...)}
	if values, _ := ranks.Parse(fieldRaw(parsed, ranks.Field)); len(values) > 0 {
		encoded, err := canonical(ranks.Encode(values))
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, jsonArray(jsonString(ranks.Field), encoded))
	}
	return semanticDigest(jsonArray(parts...))
}

// Every task in every valid fixture keeps the location digest the joined
// spelling produced, whatever order the shared prefixes are first built in.
func TestSharedSiblingPrefixKeepsLocationDigests(t *testing.T) {
	files, err := filepath.Glob("../../testdata/fixtures/valid/*/store/*.jsonl")
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v %d", err, len(files))
	}
	// Ranked tasks under shared parents, a task without a parent, and a
	// nested subtree, which the fixtures may not all cover.
	extra := `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"task","id":"aaaa0002","parent":"aaaa0001","state":"TODO","title":"A","ranks":{"today":"m"}}
{"type":"task","id":"aaaa0003","parent":"aaaa0002","state":"TODO","title":"B"}
{"type":"task","id":"aaaa0004","parent":"aaaa0001","state":"DONE","title":"C","closed":"2026-01-02"}
{"type":"task","id":"aaaa0005","state":"TODO","title":"Loose"}
`
	sources := map[string][]byte{"extra": []byte(extra)}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		sources[file] = raw
	}
	checked := 0
	for name, raw := range sources {
		parsed := record.Parse(raw)
		if !parsed.OK() {
			continue
		}
		records := parsed.Records
		for _, reverse := range []bool{false, true} {
			index := siblingIDsByParent(records)
			for step := range records {
				at := step
				if reverse {
					at = len(records) - 1 - step
				}
				if stringField(records[at], "type") != "task" {
					continue
				}
				got, err := locationFingerprint(records, at, index)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if want := joinedLocationFingerprint(t, records, at); got != want {
					t.Fatalf("%s line %d: location %s, joined spelling %s", name, at, got, want)
				}
				checked++
			}
		}
	}
	if checked < 50 {
		t.Fatalf("only %d tasks checked", checked)
	}
}

// Every task's revision is linear in the store, not in its siblings: a
// logbook of many closed tasks under one area made each read quadratic
// (daymark GH #43). 40,000 siblings took about 20 seconds before the shared
// prefix; the bound leaves room for a slow, loaded host.
func TestTaskRevisionsStayLinearUnderOneParent(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	var lines strings.Builder
	lines.WriteString(`{"type":"meta","version":2}` + "\n" + `{"type":"section","id":"a0000000","title":"Logbook"}` + "\n")
	for n := 1; n <= 40000; n++ {
		fmt.Fprintf(&lines, `{"type":"task","id":"a%07x","parent":"a0000000","state":"DONE","title":"Done %d","closed":"2026-01-01"}`+"\n", n, n)
	}
	parsed := record.Parse([]byte(lines.String()))
	if !parsed.OK() {
		t.Fatalf("parse: %v", parsed.Errors)
	}
	start := time.Now()
	revisions, err := taskRevisions(parsed.Records)
	if err != nil || len(revisions) != 40000 {
		t.Fatalf("revisions: %d %v", len(revisions), err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("40,000 sibling revisions took %v", elapsed)
	}
}
