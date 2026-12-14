// Package outline classifies sections: what a section is follows from its
// title, its parent and its own role marker. Readers (taskquery) and writers
// (store, importer, merge) share this one rule so they can never disagree.
package outline

import (
	"sort"
	"strings"

	"github.com/marcus/tasks/internal/record"
)

// Section kinds.
const (
	Inbox        = "inbox"
	ProjectsRoot = "projects_root"
	Project      = "project"
	Area         = "area"
	List         = "list"
	Subsection   = "subsection"
)

// RoleKey is the section field that marks a project explicitly. Once set it is
// sticky: moves, placement, archive and restore keep it.
const RoleKey = "role"

// Marked reports a section carrying the explicit project marker.
func Marked(section record.Record) bool { return section.String(RoleKey) == Project }

var reservedListTitles = map[string]bool{
	"inbox": true, "next actions": true, "next": true,
	"waiting for": true, "waiting": true,
	"someday / maybe": true, "someday/maybe": true, "someday": true,
}

func norm(title string) string { return strings.ToLower(strings.TrimSpace(title)) }

// ReservedList reports a saved GTD list title (Inbox included).
func ReservedList(title string) bool { return reservedListTitles[norm(title)] }

// InboxTitle reports the Inbox title.
func InboxTitle(title string) bool { return norm(title) == "inbox" }

// ProjectsTitle reports the Projects heading title.
func ProjectsTitle(title string) bool { return norm(title) == "projects" }

// TopKind is the kind of a top-level section. rootID is the id of the Projects
// heading (the first top-level section titled Projects), or "".
func TopKind(section record.Record, rootID string) string {
	title := section.String("title")
	switch {
	case rootID != "" && section.String("id") == rootID:
		return ProjectsRoot
	case InboxTitle(title):
		return Inbox
	case ReservedList(title):
		return List
	default:
		return Area
	}
}

// Kind classifies a live section. parent is its parent section; hasParent is
// false for a top-level section. A child of the Projects heading is a project,
// marked or not; a marked child of an area is a project; anything else nested
// is a subsection.
func Kind(section, parent record.Record, hasParent bool, rootID string) string {
	if !hasParent {
		return TopKind(section, rootID)
	}
	if parent.Truthy("parent") {
		return Subsection
	}
	switch TopKind(parent, rootID) {
	case ProjectsRoot:
		return Project
	case Area:
		if Marked(section) {
			return Project
		}
	}
	return Subsection
}

// RootID finds the Projects heading among records: the first top-level
// section titled Projects.
func RootID(records []record.Record) string {
	for _, parsed := range records {
		if parsed.String("type") == "section" && !parsed.Truthy("parent") && ProjectsTitle(parsed.String("title")) {
			return parsed.String("id")
		}
	}
	return ""
}

// Kinds classifies every section among records by id.
func Kinds(records []record.Record) map[string]string {
	rootID := RootID(records)
	byID := map[string]record.Record{}
	for _, parsed := range records {
		if parsed.String("type") == "section" {
			byID[parsed.String("id")] = parsed
		}
	}
	kinds := map[string]string{}
	for id, section := range byID {
		if !section.Truthy("parent") {
			kinds[id] = TopKind(section, rootID)
		} else if parent, ok := byID[section.String("parent")]; ok {
			kinds[id] = Kind(section, parent, true, rootID)
		} else {
			kinds[id] = Subsection
		}
	}
	return kinds
}

// Problems names what a live tree breaks in the section model, keyed so two
// trees can be compared: "placement:<id>" for a marked project that is not
// directly under an area or the Projects heading, and "title:<title>" for a
// title two projects or areas share. An archive file (any archived stamp) has
// no placement rules and is never judged.
func Problems(records []record.Record) map[string]string {
	problems := map[string]string{}
	for _, parsed := range records {
		if parsed.Has("archived") {
			return problems
		}
	}
	kinds := Kinds(records)
	rootID := RootID(records)
	byTitle := map[string][]string{}
	for _, parsed := range records {
		if parsed.String("type") != "section" {
			continue
		}
		id, title := parsed.String("id"), parsed.String("title")
		if Marked(parsed) {
			parentKind := ""
			if parsed.Truthy("parent") {
				parentKind = kinds[parsed.String("parent")]
			}
			if parentKind != Area && parentKind != ProjectsRoot {
				problems["placement:"+id] = "the project " + quote(title) + " is no longer in an area or under Projects"
			}
		}
		if id != rootID && (!parsed.Truthy("parent") || kinds[id] == Project) {
			byTitle[norm(title)] = append(byTitle[norm(title)], title)
		}
	}
	for key, titles := range byTitle {
		if len(titles) > 1 {
			problems["title:"+key] = "two projects or areas are named " + quote(titles[0])
		}
	}
	return problems
}

// NewProblems is what a merged tree breaks that its common ancestor did not
// and the two sides did not already agree on: a merge must not introduce a
// misplaced project or a colliding title pair. Existing ones stay (tasks
// check reports them).
func NewProblems(merged, base, ours, theirs []record.Record) []string {
	before, left, right := Problems(base), Problems(ours), Problems(theirs)
	messages := []string{}
	for key, message := range Problems(merged) {
		_, inBase := before[key]
		_, inLeft := left[key]
		_, inRight := right[key]
		if !inBase && !(inLeft && inRight) {
			messages = append(messages, message)
		}
	}
	sort.Strings(messages)
	return messages
}

func quote(title string) string { return `"` + strings.TrimSpace(title) + `"` }
