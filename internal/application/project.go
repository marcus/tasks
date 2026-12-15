package application

import (
	"strings"

	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
)

// WithProjectRevision pins project writes to the library the caller reviewed.
// Existing callers that supply no context or no revision remain unguarded.
func (c *OperationContext) WithProjectRevision(revision string) *OperationContext {
	if c == nil {
		return nil
	}
	copied := *c
	copied.projectRevision = revision
	return &copied
}

func (c *OperationContext) expectedProjectRevision() string {
	if c == nil {
		return ""
	}
	return c.projectRevision
}

// Preserve the store's lock and rollback details for legacy project writes.
// Stale writes never enter the mutation body and have no rollback to report.
func projectFailure(writer ProjectWriter, status store.MutationStatus) Outcome {
	if status == store.MutationInvalid {
		if refuser, ok := writer.(interface{ LastRefusal() string }); ok && refuser.LastRefusal() != "" {
			return Outcome{MutationResult: store.MutationResult{
				Status: status, Errors: []string{refuser.LastRefusal()},
			}}
		}
	}
	if status != store.MutationStale {
		if refusal := lockUnavailable(writer); refusal != nil {
			return *refusal
		}
		if rollback := rollbackOutcome(writer); rollback != nil {
			return *rollback
		}
	}
	return Outcome{MutationResult: store.MutationResult{Status: status}}
}

// CreateProject creates a new empty project: a section under the top-level
// "Projects" root.
//
// When no root exists yet — an empty or rootless store — it is created first,
// top-level and appended at the end, then the project beneath it, so an agent
// is never stranded. A blank title is refused, and so is a title that
// duplicates an existing project or area: those names are the project-ref
// candidate set, so a duplicate would make later refs ambiguous.
func (a *Application) CreateProject(title string, operation *OperationContext) Outcome {
	title = strings.TrimSpace(title)
	if title == "" {
		return invalid("title cannot be blank")
	}
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("create a project")
	}
	// Every open project and area, empty areas included, is a ref candidate.
	queries, err := a.Queries(false, operation)
	var existing []taskquery.ProjectView
	if err == nil {
		existing = taskquery.FilterClosed(queries.ProjectsInFileOrder(), "exclude")
	}
	if err != nil {
		return Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{store.UnavailableMessage(err)},
		}}
	}
	for _, view := range existing {
		if strings.EqualFold(strings.TrimSpace(view.Title), title) {
			// The reason goes under the FIELD that caused it, exactly as
			// `store.CreateProject`'s own duplicate check and Ruby's
			// `field_errors: { title: [message] }` do. This pre-check runs first
			// and would otherwise SHADOW the store's richer refusal with a
			// thinner one, so an HTTP 422 carried empty details for the one
			// refusal a client can actually act on. It still writes nothing.
			message := "a project or area named " + inspect(title) + " already exists"
			return Outcome{MutationResult: store.MutationResult{
				Status: store.MutationInvalid, Errors: []string{message},
				FieldErrors: map[string][]string{"title": {message}},
			}}
		}
	}
	return Outcome{MutationResult: writer.CreateProjectAt(title, operation.expectedProjectRevision())}
}

// SetProjectNote replaces the note of a project or area section, the text
// shown under its title. An empty note removes it. The Inbox and the
// Projects heading refuse it, as they refuse a rename. Writing the note it
// already has succeeds and touches nothing.
func (a *Application) SetProjectNote(id, note string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("set a project note")
	}
	noter, ok := target.(SectionNoter)
	if !ok {
		return unsupported("set a project note")
	}
	if refusal := a.sectionRefusal(id, "note", operation); refusal != nil {
		return *refusal
	}
	result := noter.SetSectionBodyResult(id, note, operation.expectedProjectRevision())
	if result.Status != store.MutationOK {
		if len(result.Errors) > 0 {
			return Outcome{MutationResult: result}
		}
		return projectFailure(writer, result.Status)
	}
	return Outcome{MutationResult: result}
}

// RenameProject renames a project or area section. A blank title is invalid; a
// missing section is not_found; the Inbox and the Projects heading are a
// conflict (see taskquery.SectionActionRefusal), as they are for complete, drop
// and archive.
func (a *Application) RenameProject(id, title string, operation *OperationContext) Outcome {
	title = strings.TrimSpace(title)
	if title == "" {
		return invalid("title cannot be blank")
	}
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	if refusal := a.sectionRefusal(id, "rename", operation); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("rename a project")
	}
	result := writer.RenameSectionResult(id, title, operation.expectedProjectRevision())
	if result.Status != store.MutationOK {
		if len(result.Errors) > 0 {
			return Outcome{MutationResult: result}
		}
		return projectFailure(writer, result.Status)
	}
	return Outcome{MutationResult: store.MutationResult{
		Status: store.MutationOK, TouchedIDs: result.TouchedIDs,
	}}
}

// CompleteProject closes a project's open tasks and reports how many.
//
// Zero closed is a CLEAN result for a project that was already fully closed —
// and the same zero the store returns after a rollback. Only the latter records
// a rollback, so asking for one is what keeps a reverted write from
// masquerading as a no-op success, with its stage intact so a failed write is
// not reported as a validation failure.
func (a *Application) CompleteProject(id string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	before, found, err := a.getSection(id, operation)
	if err != nil {
		return Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{store.UnavailableMessage(err)},
		}}
	}
	if !found {
		return Outcome{MutationResult: store.MutationResult{Status: store.MutationNotFound}}
	}
	if refusal := a.sectionRefusal(id, "complete", operation); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("complete a project")
	}
	closed, status := writer.CompleteProjectAt(id, a.today(operation), operation.expectedProjectRevision())
	if status != store.MutationOK {
		return projectFailure(writer, status)
	}
	if closed == 0 {
		if rollback := rollbackOutcome(target); rollback != nil {
			return *rollback
		}
	}
	state, closedAt := "DONE", a.today(operation)
	if before.HasClosed {
		state, closedAt = before.State, before.Closed
	}
	return Outcome{
		MutationResult: store.MutationResult{Status: store.MutationOK},
		Project:        &ProjectSummary{Closed: closed, State: state, ClosedAt: closedAt},
	}
}

// DropProject cancels a project's open tasks and stamps the section CANCELLED.
func (a *Application) DropProject(id string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	before, found, err := a.getSection(id, operation)
	if err != nil {
		return Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{store.UnavailableMessage(err)},
		}}
	}
	if !found {
		return Outcome{MutationResult: store.MutationResult{Status: store.MutationNotFound}}
	}
	if refusal := a.sectionRefusal(id, "drop", operation); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("drop a project")
	}
	closed, status := writer.DropProjectAt(id, a.today(operation), operation.expectedProjectRevision())
	if status != store.MutationOK {
		return projectFailure(writer, status)
	}
	if closed == 0 {
		if rollback := rollbackOutcome(target); rollback != nil {
			return *rollback
		}
	}
	state, closedAt := "CANCELLED", a.today(operation)
	if before.HasClosed {
		state, closedAt = before.State, before.Closed
	}
	return Outcome{
		MutationResult: store.MutationResult{Status: store.MutationOK},
		Project:        &ProjectSummary{Closed: closed, State: state, ClosedAt: closedAt},
	}
}

// ReopenProject clears the lifecycle stamps from a section, leaving its tasks
// untouched.
func (a *Application) ReopenProject(id string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	if _, found, err := a.getSection(id, operation); err != nil {
		return Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{store.UnavailableMessage(err)},
		}}
	} else if !found {
		return Outcome{MutationResult: store.MutationResult{Status: store.MutationNotFound}}
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("reopen a project")
	}
	reopened, status := writer.ReopenProjectAt(id, operation.expectedProjectRevision())
	if status != store.MutationOK {
		return projectFailure(writer, status)
	}
	if !reopened {
		if rollback := rollbackOutcome(target); rollback != nil {
			return *rollback
		}
	}
	return Outcome{MutationResult: store.MutationResult{Status: store.MutationOK}}
}

// sectionRefusal is the shared structural refusal for one section action: the
// Inbox and the Projects heading hold the file together, so a rename, close or
// archive of either is a conflict whichever surface asked. It is nil when the
// action may proceed, including when the id is not a live section at all —
// the mutation's own not_found answers that.
func (a *Application) sectionRefusal(id, action string, operation *OperationContext) *Outcome {
	queries, err := a.Queries(false, operation)
	if err != nil {
		return &Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{store.UnavailableMessage(err)},
		}}
	}
	role, found := queries.SectionKind(id)
	if !found {
		return nil
	}
	if (action == "archive" || action == "complete" || action == "drop") && queries.Snapshot().ContainsFollowups(id) {
		return &Outcome{MutationResult: store.MutationResult{
			Status: store.MutationConflict, Errors: []string{"clear task chains, flows and weather holds before closing or archiving this project"},
		}}
	}
	if refusal := taskquery.SectionActionRefusal(role, action); refusal != "" {
		return &Outcome{MutationResult: store.MutationResult{
			Status: store.MutationConflict, Errors: []string{refusal},
		}}
	}
	return nil
}

// SectionTarget is what a section action — rename, complete, drop, reopen,
// archive — acts on: the rolled-up view a response reports, and the section's
// structural role (taskquery.Section*), which decides whether the action is
// allowed at all.
type SectionTarget struct {
	View taskquery.ProjectView
	Role string
}

// Refusal is why this target cannot take the action, or "" when it can.
func (t SectionTarget) Refusal(action string) string {
	return taskquery.SectionActionRefusal(t.Role, action)
}

// SectionTargetResult resolves a section action's target with the change
// token. It accepts every live section the Outline shows as a row — nested
// sub-sections, saved lists, and areas with no open work today, as well as the
// projects and areas the Projects listing admits — so an HTTP client can act on
// exactly the sections the TUI can. A section the listing admits reads through
// ProjectView, so a project's kind and rollups are the same through either
// route; everything else reads through SectionView.
//
// Resolution is not permission: the Inbox and the Projects heading resolve, and
// Refusal is what turns an action on them away.
func (a *Application) SectionTargetResult(id string, operation *OperationContext) ReadResult[SectionTarget] {
	return checkedQuery(a, operation, func(queries *taskquery.Queries) (SectionTarget, bool) {
		role, found := queries.SectionKind(id)
		if !found {
			return SectionTarget{}, false
		}
		view, found := queries.ProjectView(id)
		if !found {
			view, found = queries.SectionView(id)
		}
		return SectionTarget{View: view, Role: role}, found
	})
}

// getSection validates the shared lifecycle target without imposing an
// adapter's narrower vocabulary. CLI and HTTP project routes resolve only
// projects, areas, and saved lists before they call this boundary; the Outline
// also exposes nested section rows, which have always used the same lifecycle
// mutations. Keeping that distinction here preserves one core without making
// the TUI's valid section rows disappear behind a project-only lookup.
func (a *Application) getSection(id string, operation *OperationContext) (taskquery.ProjectView, bool, error) {
	queries, err := a.Queries(false, operation)
	if err != nil {
		return taskquery.ProjectView{}, false, err
	}
	view, found := queries.SectionView(id)
	return view, found, nil
}

// ArchiveProject sweeps a project's subtree into the archive and reports the
// moved stable ids. Undecided proposals block the sweep: a proposal archived
// without a decision is a decision nobody made.
func (a *Application) ArchiveProject(id string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	if refusal := a.sectionRefusal(id, "archive", operation); refusal != nil {
		return *refusal
	}
	writer, ok := target.(ProjectWriter)
	if !ok {
		return unsupported("archive a project")
	}
	result := writer.ArchiveProjectResult(id, a.today(operation), operation.expectedProjectRevision())
	if result.Status == store.MutationConflict {
		// An undecided proposal, or an area still holding projects.
		return Outcome{MutationResult: result}
	}
	if result.Status != store.MutationOK {
		return projectFailure(writer, result.Status)
	}
	moved := result.TouchedIDs
	return Outcome{
		MutationResult: store.MutationResult{Status: store.MutationOK, TouchedIDs: moved},
		Project:        &ProjectSummary{Archived: len(moved)},
	}
}

// inspect is Ruby's String#inspect for the one use this package has: quoting a
// title back to the user inside a refusal.
func lockUnavailable(writer ProjectWriter) *Outcome {
	if message := writer.LastLockError(); message != "" {
		return &Outcome{MutationResult: store.MutationResult{
			Status: store.MutationUnavailable, Errors: []string{message},
		}}
	}
	return nil
}

func inspect(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// SectionOrganizer creates areas, removes empty sections and reorders them.
type SectionOrganizer interface {
	ProjectWriter
	CreateAreaAt(title, expected string, reserved func(string) bool) store.MutationResult
	RemoveEmptySectionAt(id, expected string) store.MutationResult
	MoveSectionAt(id, targetID string, after bool, expected string) store.MutationResult
}

// CreateArea creates a top-level area, appended after the existing sections.
// Its title follows the project rules: not blank, not a duplicate of a project
// or area, and not one of the built-in lists.
func (a *Application) CreateArea(title string, operation *OperationContext) Outcome {
	if strings.TrimSpace(title) == "" {
		return invalid("title cannot be blank")
	}
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	organizer, ok := target.(SectionOrganizer)
	if !ok {
		return unsupported("create an area")
	}
	return Outcome{MutationResult: organizer.CreateAreaAt(title, operation.expectedProjectRevision(), taskquery.ReservedListTitle)}
}

// RemoveSection deletes an empty project or area. The Inbox and the Projects
// heading are refused like any other section action on them; a section that
// still holds tasks or sub-sections, open or closed, is a conflict.
func (a *Application) RemoveSection(id string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	if refusal := a.sectionRefusal(id, "remove", operation); refusal != nil {
		return *refusal
	}
	organizer, ok := target.(SectionOrganizer)
	if !ok {
		return unsupported("remove a project")
	}
	return Outcome{MutationResult: organizer.RemoveEmptySectionAt(id, operation.expectedProjectRevision())}
}

// MoveSection puts a project or area just before or after a sibling, which is
// how a person orders their projects and areas: the sidebar lists them in file
// order.
func (a *Application) MoveSection(id, targetID string, after bool, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	if refusal := a.sectionRefusal(id, "move", operation); refusal != nil {
		return *refusal
	}
	organizer, ok := target.(SectionOrganizer)
	if !ok {
		return unsupported("move a project")
	}
	return Outcome{MutationResult: organizer.MoveSectionAt(id, targetID, after, operation.expectedProjectRevision())}
}

// ChecklistMigrator moves legacy Markdown checklists into the field.
type ChecklistMigrator interface {
	MigrateChecklists() store.MutationResult
	MigrateCancelledChecklistItems() store.MutationResult
}

// MigrateChecklists moves every task's "- [ ]" body lines into its structured
// checklist (ADR 0018), in one undoable write, or reports no change.
func (a *Application) MigrateChecklists(operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	migrator, ok := target.(ChecklistMigrator)
	if !ok {
		return unsupported("migrate checklists")
	}
	return Outcome{MutationResult: migrator.MigrateChecklists()}
}

// MigrateCancelledChecklistItems converts checklist entries stored as done
// with a "(canceled)" suffix into cancelled entries (daymark GH #36).
func (a *Application) MigrateCancelledChecklistItems(operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	migrator, ok := target.(ChecklistMigrator)
	if !ok {
		return unsupported("convert cancelled checklist items")
	}
	return Outcome{MutationResult: migrator.MigrateCancelledChecklistItems()}
}
