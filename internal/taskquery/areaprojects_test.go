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

// Review of area-projects, P2: Projects groups rows by their review owner's
// id. A task in a plain list inside an area is the area's, a task in a list
// inside a project is the project's, and two lists of one title in two areas
// never become one group.
func TestProjectsGroupsByReviewOwnerID(t *testing.T) {
	queries := queriesFrom(t, `{"type":"meta","version":2}
{"type":"section","id":"aaaa0001","title":"Projects"}
{"type":"section","id":"aaaa0002","parent":"aaaa0001","title":"Launch"}
{"type":"section","id":"aaaa0003","parent":"aaaa0002","title":"Copy"}
{"type":"task","id":"aaaa0004","parent":"aaaa0003","state":"NEXT","title":"Write copy"}
{"type":"section","id":"aaaa0005","title":"Home"}
{"type":"section","id":"aaaa0006","parent":"aaaa0005","title":"Misc"}
{"type":"task","id":"aaaa0007","parent":"aaaa0006","state":"NEXT","title":"Home chore"}
{"type":"section","id":"aaaa0008","parent":"aaaa0005","title":"Garden","role":"project"}
{"type":"task","id":"aaaa0009","parent":"aaaa0008","state":"NEXT","title":"Plant bulbs"}
{"type":"section","id":"aaaa000a","title":"Work"}
{"type":"section","id":"aaaa000b","parent":"aaaa000a","title":"Misc"}
{"type":"task","id":"aaaa000c","parent":"aaaa000b","state":"NEXT","title":"Work chore"}
`)
	view := NewViewQuery(ViewProjects, queries, 3, false, nil)
	got := map[string]string{}
	for _, group := range view.SortedGroups(view.GroupItems(queries.LiveItems())) {
		for _, node := range group.Nodes {
			got[node.Item.Title] = group.Key + "/" + group.Label
		}
	}
	want := map[string]string{
		"Write copy": "aaaa0002/Launch", "Home chore": "aaaa0005/Home",
		"Plant bulbs": "aaaa0008/Garden", "Work chore": "aaaa000a/Work",
	}
	for title, group := range want {
		if got[title] != group {
			t.Errorf("%s grouped %q, want %q", title, got[title], group)
		}
	}
}
