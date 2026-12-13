package store

import (
	"strings"

	"github.com/marcus/tasks/internal/record"
)

// Areas, and the order of a person's projects and areas, are plain section
// records: an area is a top-level section, and the order is file order. These
// writes create one, remove an empty one, and move one among its siblings,
// each as one checked, journaled transaction.

// CreateAreaAt appends a new top-level section. Its title must not match a
// project or a top-level section, since those titles are the project-ref
// candidate set, and must not be the Inbox, the Projects heading or a saved
// GTD list.
func (s *Store) CreateAreaAt(title, expected string, reserved func(string) bool) MutationResult {
	title = rubyStrip(title)
	if title == "" {
		return MutationResult{
			Status: MutationInvalid, Errors: []string{"title cannot be blank"},
			FieldErrors: map[string][]string{"title": {"cannot be blank"}},
		}
	}
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if refusal := s.unsupportedSchemaRefusal(); refusal != nil {
			result = *refusal
			return nil
		}
		if expected != "" && revisionOfSnapshot(before) != expected {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		if reason, ok := s.createPreflightFailure(); !ok {
			result = MutationResult{Status: MutationStoreInvalid, Errors: []string{reason}}
			return nil
		}
		records := record.CloneAll(freshRecords(s.org))
		if len(records) == 0 {
			records = []record.Record{metaRecord()}
		}
		refuse := func(message string) {
			result = MutationResult{
				Status: MutationInvalid, Errors: []string{message},
				FieldErrors: map[string][]string{"title": {message}},
			}
		}
		if reserved(title) || strings.EqualFold(title, "Projects") {
			refuse(rubyInspectText(title) + " is a built-in list, not an area")
			return nil
		}
		rootID := ""
		for _, parsed := range records {
			if parsed.String("type") == "section" && !parsed.Truthy("parent") &&
				strings.EqualFold(rubyStrip(parsed.String("title")), "Projects") {
				rootID = parsed.String("id")
			}
		}
		for _, parsed := range records {
			if parsed.String("type") != "section" {
				continue
			}
			parent := parsed.String("parent")
			if (parent == "" || (rootID != "" && parent == rootID)) &&
				strings.EqualFold(rubyStrip(parsed.String("title")), title) {
				refuse("a project or area named " + rubyInspectText(title) + " already exists")
				return nil
			}
		}
		id := s.genID(append(idsOf(records), s.archivedIDs()...))
		records = append(records, record.Record{Fields: []record.Field{
			{Key: "type", Value: record.RawString("section")},
			{Key: "id", Value: record.RawString(id)},
			{Key: "title", Value: record.RawString(title)},
		}})
		if _, err := record.Dump(records); err != nil {
			result = MutationResult{Status: MutationInvalid, Errors: []string{err.Error()}}
			return nil
		}
		result = s.commit(before, records, "create area: "+title, "")
		if result.Status == MutationOK {
			result.TouchedIDs = []string{id}
			result.Summary = MutationSummary{CreatedID: id}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// RemoveEmptySectionAt deletes a section that holds nothing: no tasks and no
// sub-sections, open or closed. Anything inside is someone's data, so a
// section with contents is refused rather than emptied. Archived tasks that
// came from it restore to the Inbox, as they do for any missing parent.
func (s *Store) RemoveEmptySectionAt(id, expected string) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if expected != "" && revisionOfSnapshot(before) != expected {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		records := record.CloneAll(freshRecords(s.org))
		index := sectionIndex(records, id)
		if index < 0 {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}
		if end := subtreeEnd(records, index); end != index+1 {
			result = MutationResult{Status: MutationConflict, Errors: []string{
				"only an empty project or area can be removed; move or archive what it holds first",
			}}
			return nil
		}
		title := records[index].String("title")
		records = append(records[:index:index], records[index+1:]...)
		result = s.commit(before, records, "remove section: "+title, "")
		if result.Status == MutationOK {
			result.TouchedIDs = []string{id}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}

// MoveSectionAt moves a section, with everything inside it, to just before or
// just after a sibling: a section with the same parent. Moving whole sibling
// subtrees keeps the file's DFS pre-order intact.
func (s *Store) MoveSectionAt(id, targetID string, after bool, expected string) MutationResult {
	var result MutationResult
	err := s.withLock(func() error {
		s.clearRollback()
		before := s.fileSnapshot()
		if expected != "" && revisionOfSnapshot(before) != expected {
			result = MutationResult{Status: MutationStale}
			return nil
		}
		records := record.CloneAll(freshRecords(s.org))
		index := sectionIndex(records, id)
		target := sectionIndex(records, targetID)
		if index < 0 || target < 0 {
			result = MutationResult{Status: MutationNotFound}
			return nil
		}
		if id == targetID || records[index].String("parent") != records[target].String("parent") {
			message := "a project or area moves before or after another one in the same place"
			result = MutationResult{Status: MutationInvalid, Errors: []string{message},
				FieldErrors: map[string][]string{"target": {message}}}
			return nil
		}
		end := subtreeEnd(records, index)
		moved := append([]record.Record{}, records[index:end]...)
		rest := append(append([]record.Record{}, records[:index]...), records[end:]...)
		at := sectionIndex(rest, targetID)
		if after {
			at = subtreeEnd(rest, at)
		}
		records = spliceAt(rest, at, moved)
		result = s.commit(before, records, "move section: "+moved[0].String("title"), "")
		if result.Status == MutationOK {
			result.TouchedIDs = []string{id}
		}
		return nil
	})
	if err != nil {
		return mutationUnavailable(err)
	}
	return result
}
