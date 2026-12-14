package taskquery

import "testing"

// Review of area-projects, P2: an area is never stuck. One holding only a
// healthy project, and one holding loose tasks with no NEXT, both answer
// false; the project keeps its own stuck flag.
func TestAreasAreNeverStuck(t *testing.T) {
	queries := queriesFrom(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0007","parent":"aaaa0005","title":"Garden","role":"project"}
{"type":"task","id":"aaaa0008","parent":"aaaa0007","state":"NEXT","title":"Plant bulbs"}
{"type":"section","id":"aaaa0009","title":"Work"}
{"type":"task","id":"aaaa000a","parent":"aaaa0009","state":"TODO","title":"File report"}
{"type":"section","id":"aaaa000b","parent":"aaaa0009","title":"Hiring","role":"project"}
{"type":"task","id":"aaaa000c","parent":"aaaa000b","state":"TODO","title":"Post the role"}
`)
	for id, want := range map[string]bool{"aaaa0005": false, "aaaa0009": false, "aaaa0007": false, "aaaa000b": true} {
		view, found := queries.ProjectView(id)
		if !found || view.Stuck != want {
			t.Errorf("%s: found %v stuck %v, want %v", id, found, view.Stuck, want)
		}
	}
}
