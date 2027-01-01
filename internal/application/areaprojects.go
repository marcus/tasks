package application

import (
	"strings"

	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

func entryMessages(entries []store.Entry) []string {
	messages := []string{}
	for _, entry := range entries {
		messages = append(messages, entry.Message)
	}
	return messages
}

// AreaProjectWriter creates projects inside areas and places projects between
// areas and the Projects heading (daymark GH #6). Every rule is decided by the
// store under its write lock; these methods are the one path CLI, HTTP and
// TUI share.
type AreaProjectWriter interface {
	ProjectWriter
	CreateProjectInAreaAt(title, areaID, expected string) store.MutationResult
	PlaceProjectAt(id, areaID, expected string) store.MutationResult
	PlaceAllInAreaAt(areaID, expected string) store.MutationResult
}

func (a *Application) areaProjectWriter(action string) (AreaProjectWriter, *Outcome) {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return nil, refusal
	}
	writer, ok := target.(AreaProjectWriter)
	if !ok {
		refusal := unsupported(action)
		return nil, &refusal
	}
	return writer, nil
}

// CreateProjectInArea creates a marked project as the last child of an open,
// live area. Its title joins the one namespace projects and areas share.
func (a *Application) CreateProjectInArea(title, areaID string, operation *OperationContext) Outcome {
	title = strings.TrimSpace(title)
	if title == "" {
		return invalid("title cannot be blank")
	}
	writer, refusal := a.areaProjectWriter("create a project in an area")
	if refusal != nil {
		return *refusal
	}
	return Outcome{MutationResult: writer.CreateProjectInAreaAt(title, areaID, operation.expectedProjectRevision())}
}

// PlaceProject moves a project, or a plain list directly inside an area, to the
// end of an open area (areaID) or, with areaID "", under the Projects heading.
// The section is marked as a project either way. The same place is a no-op.
func (a *Application) PlaceProject(id, areaID string, operation *OperationContext) Outcome {
	writer, refusal := a.areaProjectWriter("place a project")
	if refusal != nil {
		return *refusal
	}
	result := writer.PlaceProjectAt(id, areaID, operation.expectedProjectRevision())
	if result.Status == store.MutationNotFound {
		return projectFailure(writer, result.Status)
	}
	return Outcome{MutationResult: result}
}

// PlaceAllInArea marks every plain list directly inside an open area as a
// project in one journaled write. With preview it writes nothing and reports
// the lists it would mark (TouchedIDs), read from the same checked snapshot
// every other query uses.
func (a *Application) PlaceAllInArea(areaID string, preview bool, operation *OperationContext) Outcome {
	writer, refusal := a.areaProjectWriter("place an area's lists as projects")
	if refusal != nil {
		return *refusal
	}
	if !preview {
		return Outcome{MutationResult: writer.PlaceAllInAreaAt(areaID, operation.expectedProjectRevision())}
	}
	// The preview carries the revision of the one checked snapshot it read,
	// and a pinned caller's revision is checked against that snapshot, so a
	// preview can never be stamped with a later file it did not describe.
	type planned struct {
		ids     []string
		refusal *store.MutationResult
	}
	read := checkedQuery(a, operation, func(queries *taskquery.Queries) (planned, bool) {
		ids, refusal := store.PlanPlaceAll(queries.Snapshot().LiveRecords(), areaID)
		return planned{ids: ids, refusal: refusal}, true
	})
	if !read.OK() {
		status := store.MutationUnavailable
		if read.Status == ReadStoreInvalid {
			status = store.MutationStoreInvalid
		}
		return Outcome{MutationResult: store.MutationResult{Status: status, Errors: entryMessages(read.Errors)}}
	}
	if expected := operation.expectedProjectRevision(); expected != "" && expected != read.StoreRevision && !a.StoreRevisionHolds(expected) {
		return Outcome{MutationResult: store.MutationResult{Status: store.MutationStale}}
	}
	if read.Data.refusal != nil {
		return Outcome{MutationResult: *read.Data.refusal}
	}
	return Outcome{MutationResult: store.MutationResult{
		Status: store.MutationOK, TouchedIDs: read.Data.ids, StoreRevision: read.StoreRevision,
	}}
}

// ArchiveBlocked is why a section's archive is refused whatever the force: an
// area that still holds projects. The store decides it again under its write
// lock; this read lets an adapter say so before its open-work policy.
func (a *Application) ArchiveBlocked(id string, operation *OperationContext) string {
	queries, err := a.Queries(false, operation)
	if err != nil {
		return ""
	}
	return store.SectionArchiveRefusal(queries.Snapshot().LiveRecords(), id)
}
