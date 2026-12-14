package importer

import (
	"strings"
	"testing"
)

func TestInterchangeAreaJoinsAnExistingOne(t *testing.T) {
	lib := libraryOf(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Inbox"}
{"type":"section","id":"aaaa0002","title":"Home"}
`)
	source := []byte(`{"format":"tasks-import/1","items":[{"kind":"area","title":"Home","children":[{"title":"Fix the gate"}]}]}`)
	plan := mustPreview(t, source, Options{}, lib)
	_, written := built(t, plan, lib, Selection{})
	if strings.Count(written, `"title":"Home"`) != 1 || titled(t, written, "Fix the gate").String("parent") != "aaaa0002" {
		t.Fatalf("did not join: %s", written)
	}
}
