package main

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/temporal"
)

const projectUsage = "usage: tasks project <create|show|complete|drop|reopen|archive|rename|note|move|place|remove> <title|ref> [...]"

// projectSubcommands is CliCommands.subcommands_of("project"): every accepted
// sub-verb spelling mapped to its canonical command.
//
// The sub-verbs go through a table for the same reason the top-level commands
// do — `project` cannot grow a verb nobody stated — and the aliases read
// "project new", never a bare "new" that would look like a top-level command.
var projectSubcommands = map[string]string{
	"create": "project create", "new": "project create",
	"show":     "project show",
	"complete": "project complete", "done": "project complete",
	"drop": "project drop", "cancel": "project drop",
	"reopen":  "project reopen",
	"archive": "project archive",
	"rename":  "project rename",
	"note":    "project note",
	"move":    "project move",
	"place":   "project place",
	"remove":  "project remove", "rm": "project remove",
}

// project dispatches the five project lifecycle sub-verbs.
//
// It is ONE canonical command whose subcommand is its own argument, which is
// why the registry holds `project` rather than five entries: the bare word is
// what the alias table resolves, and everything after it belongs to the handler.
func (s *surfaceContext) project(args []string) int {
	if len(args) == 0 {
		return abort(projectUsage)
	}
	verb, rest := args[0], args[1:]
	canonical, known := projectSubcommands[verb]
	if !known {
		return abort("unknown project command: " + rubyInspectQuote(verb) + "\n" + projectUsage)
	}
	switch canonical {
	case "project create":
		return s.projectCreate(rest)
	case "project show":
		return s.projectShow(rest)
	case "project rename":
		return s.projectRename(rest)
	case "project note":
		return s.projectNote(rest)
	case "project complete":
		return s.projectComplete(rest)
	case "project drop":
		return s.projectDrop(rest)
	case "project reopen":
		return s.projectReopen(rest)
	case "project move":
		return s.projectMove(rest)
	case "project place":
		return s.projectPlace(rest)
	case "project remove":
		return s.projectRemove(rest)
	default:
		return s.projectArchive(rest)
	}
}

// projectCreate creates a new empty project section under the top-level
// "Projects" root, bootstrapping that root when it is absent.
func (s *surfaceContext) projectCreate(args []string) int {
	areaRef, remaining, inArea, status := takeFlagValue(args, "--in-area")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(remaining, "--dry-run", "--json", "--area")
	if err != nil {
		return abort(err.Error())
	}
	title := joinPositional(rest)
	if title == "" {
		return abort("usage: tasks project create <title> [--area | --in-area <area>]")
	}
	if inArea && flags["--area"] {
		return abort("--area creates a new area and --in-area creates a project inside one; give one of them")
	}
	if status := s.refuseUnsupportedSchema(args, "project create"); status != 0 {
		return status
	}
	kind := "project"
	if flags["--area"] {
		kind = "area"
	}
	area := taskquery.ProjectView{}
	if inArea {
		area, status = s.resolveArea(args, "project create", areaRef)
		if status != 0 {
			return status
		}
	}
	if flags["--dry-run"] {
		if inArea {
			out(`would create project "` + title + `" in area "` + area.Title + `"`)
			return 0
		}
		out(`would create ` + kind + ` "` + title + `"`)
		return 0
	}

	// Every kind goes through the application, which checks the title against
	// every project and area, as HTTP does.
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	var result store.MutationResult
	switch {
	case inArea:
		result = app.CreateProjectInArea(title, area.ID, nil).MutationResult
	case flags["--area"]:
		result = app.CreateArea(title, nil).MutationResult
	default:
		result = app.CreateProject(title, nil).MutationResult
	}
	if result.Status == store.MutationInvalid || result.Status == store.MutationConflict {
		fmt.Fprintln(os.Stderr, defaultText(result.FirstError(), "invalid project title"))
		return result.ExitCode()
	}
	if status := mutationResultFailed(result, args, "project create",
		"failed to create project"); status != 0 {
		return status
	}
	return s.emitProject(args, result.Summary.CreatedID, flags["--json"],
		`created "`+title+`"`)
}

// resolveArea resolves an area <ref> among the projects and areas, and refuses
// anything that is not an area.
func (s *surfaceContext) resolveArea(args []string, action, ref string) (taskquery.ProjectView, int) {
	view, status := s.resolveProject(args, action, ref)
	if status != 0 {
		return view, status
	}
	if view.Kind != "area" {
		return taskquery.ProjectView{}, projectRefFailed(args, action, "not_an_area",
			`"`+view.Title+`" is a `+view.Kind+`, not an area`, nil)
	}
	return view, 0
}

// projectShow renders one project's rollup.
func (s *surfaceContext) projectShow(args []string) int {
	flags, rest, err := takeFlags(args, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project show <ref> [--json]")
	}
	view, status := s.resolveProject(args, "project show", rest[0])
	if status != 0 {
		return status
	}
	if flags["--json"] {
		w := jsonWriter()
		writeProjectJSON(w, view)
		if err := w.Err(); err != nil {
			return abort(err.Error())
		}
		out(w.String())
		return 0
	}
	out(bold(view.Title) + "  " + dim("["+view.Kind+"]"))
	out("  id:        " + view.ID)
	out("  " + projectSummary(view))
	if view.HasBody && view.Body != "" {
		out("  " + view.Body)
	}
	return 0
}

// projectRename retitles a project or area section.
func (s *surfaceContext) projectRename(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project rename <ref> <new title>")
	}
	ref := rest[0]
	title := joinPositional(rest[1:])
	if title == "" {
		return abort("usage: tasks project rename <ref> <new title>")
	}
	view, status := s.resolveProject(args, "project rename", ref)
	if status != 0 {
		return status
	}
	if flags["--dry-run"] {
		out(`would rename "` + view.Title + `" → "` + title + `"`)
		return 0
	}

	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.RenameProject(view.ID, title, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project rename",
		defaultText(outcome.FirstError(), "failed to rename project")); status != 0 {
		return status
	}
	return s.emitProject(args, view.ID, flags["--json"],
		`renamed "`+view.Title+`" → "`+title+`"`)
}

// projectNote replaces, or with --clear removes, a project or area's note.
// Text that is only spaces clears it too.
func (s *surfaceContext) projectNote(args []string) int {
	const usage = "usage: tasks project note <ref> <text> | --clear"
	flags, rest, err := takeFlags(args, "--clear", "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return abort(usage)
	}
	ref := rest[0]
	// Whether text was given is decided before trimming: "   " is a clear.
	if flags["--clear"] == (len(rest) > 1) {
		return abort(usage)
	}
	note := joinPositional(rest[1:])
	view, status := s.resolveProject(args, "project note", ref)
	if status != 0 {
		return status
	}
	if flags["--dry-run"] {
		if flags["--json"] {
			w := jsonWriter()
			w.BeginObject()
			w.KeyStr("id", view.ID)
			w.KeyStr("title", view.Title)
			w.KeyBool("dry_run", true)
			w.Key("body")
			if note == "" {
				w.Null()
			} else {
				w.Str(note)
			}
			w.EndObject()
			if err := w.Err(); err != nil {
				return abort(err.Error())
			}
			out(w.String())
			return 0
		}
		if note == "" {
			out(`would clear the note of "` + view.Title + `"`)
		} else {
			out(`would set the note of "` + view.Title + `"`)
		}
		return 0
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.SetProjectNote(view.ID, note, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project note",
		defaultText(outcome.FirstError(), "failed to set the project note")); status != 0 {
		return status
	}
	message := `set the note of "` + view.Title + `"`
	switch {
	case len(outcome.TouchedIDs) == 0:
		message = `"` + view.Title + `" already has that note`
	case note == "":
		message = `cleared the note of "` + view.Title + `"`
	}
	return s.emitProject(args, view.ID, flags["--json"], message)
}

// projectComplete closes a project's open descendant tasks and stamps the
// section DONE.
//
// The touched ids are captured BEFORE the cascade, because afterwards the tasks
// are closed and "which ones did this close" is no longer derivable from the
// file — every open task under the project is now a DONE one.
func (s *surfaceContext) projectComplete(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project complete <ref>")
	}
	view, status := s.resolveProject(args, "project complete", rest[0])
	if status != 0 {
		return status
	}
	queries, status := s.readQueries(args, "project complete")
	if status != 0 {
		return status
	}
	touched := openDescendantIDs(queries, view.ID)

	if flags["--dry-run"] {
		out(fmt.Sprintf(`would complete "%s": close %s and stamp DONE`, view.Title,
			pluralize(len(touched), "open task")))
		return 0
	}

	app, today, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.CompleteProject(view.ID, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project complete",
		"failed to complete project"); status != 0 {
		return status
	}
	closed := 0
	if outcome.Project != nil {
		closed = outcome.Project.Closed
	}
	if !flags["--json"] {
		state, date, action := "DONE", today, "stamped"
		if view.HasClosed {
			state, date, action = view.State, view.Closed, "remains"
		}
		out(fmt.Sprintf(`completed "%s" (closed %d) — project %s %s %s`,
			view.Title, closed, action, state, date))
	}
	fresh, status := s.readQueries(args, "project complete")
	if status != 0 {
		return status
	}
	return s.reportTouchedSnapshot(fresh.Snapshot(), touched, flags["--json"], nil)
}

// projectDrop cancels a project's open tasks and stamps the section CANCELLED.
func (s *surfaceContext) projectDrop(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project drop <ref> (alias: tasks project cancel <ref>)")
	}
	view, status := s.resolveProject(args, "project drop", rest[0])
	if status != 0 {
		return status
	}
	queries, status := s.readQueries(args, "project drop")
	if status != 0 {
		return status
	}
	touched := openDescendantIDs(queries, view.ID)
	if flags["--dry-run"] {
		out(fmt.Sprintf(`would drop "%s": cancel %s and stamp CANCELLED`, view.Title,
			pluralize(len(touched), "open task")))
		return 0
	}
	app, today, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.DropProject(view.ID, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project drop",
		"failed to drop project"); status != 0 {
		return status
	}
	closed := 0
	if outcome.Project != nil {
		closed = outcome.Project.Closed
	}
	if !flags["--json"] {
		state, date, action := "CANCELLED", today, "stamped"
		if view.HasClosed {
			state, date, action = view.State, view.Closed, "remains"
		}
		out(fmt.Sprintf(`dropped "%s" (cancelled %d) — project %s %s %s`,
			view.Title, closed, action, state, date))
	}
	fresh, status := s.readQueries(args, "project drop")
	if status != 0 {
		return status
	}
	return s.reportTouchedSnapshot(fresh.Snapshot(), touched, flags["--json"], nil)
}

// projectReopen clears the DONE/CANCELLED stamps from a project section.
func (s *surfaceContext) projectReopen(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project reopen <ref>")
	}
	view, status := s.resolveProject(args, "project reopen", rest[0])
	if status != 0 {
		return status
	}
	if flags["--dry-run"] {
		out(fmt.Sprintf(`would reopen "%s"`, view.Title))
		return 0
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.ReopenProject(view.ID, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project reopen",
		"failed to reopen project"); status != 0 {
		return status
	}
	if !flags["--json"] {
		out(fmt.Sprintf(`reopened "%s"`, view.Title))
	}
	return s.emitProject(args, view.ID, flags["--json"], `reopened "`+view.Title+`"`)
}

// projectApplication builds the shared command boundary used by every project
// lifecycle surface. Friendly ref resolution and rendering stay in the CLI;
// schema gating, rollback mapping, and lifecycle outcomes stay in application.
func (s *surfaceContext) projectApplication() (*application.Application, string, int) {
	context, status := s.temporalContext()
	if status != 0 {
		return nil, "", status
	}
	app, err := application.New(application.Options{
		Factory:         func() application.Store { return s.writeStore() },
		TemporalContext: func() temporal.Context { return context },
	})
	if err != nil {
		return nil, "", abort(err.Error())
	}
	return app, context.LocalDate().ISO(), 0
}

// projectArchive sweeps a project's subtree into the archive.
//
// Deferred and held tasks are still open work, so they block the sweep too —
// parity with `complete`'s cascade, which closes them. --force is the override.
func (s *surfaceContext) projectArchive(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json", "--force")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project archive <ref> [--force]")
	}
	view, status := s.resolveProject(args, "project archive", rest[0])
	if status != 0 {
		return status
	}

	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	if refusal := app.ArchiveBlocked(view.ID, nil); refusal != "" {
		return abort(refusal)
	}
	blocking := view.OpenCount + view.HeldCount
	if blocking > 0 && !flags["--force"] {
		held := ""
		if view.HeldCount > 0 {
			held = fmt.Sprintf(" (%d deferred)", view.HeldCount)
		}
		fmt.Fprintf(os.Stderr, "refusing to archive %q: %s%s remain. "+
			"Complete them or re-run with --force.\n",
			view.Title, pluralize(blocking, "open task"), held)
		return 1
	}
	if flags["--dry-run"] {
		out(`would archive "` + view.Title + `" and its subtree to archive.jsonl`)
		return 0
	}

	outcome := app.ArchiveProject(view.ID, nil)
	if outcome.Status == store.MutationConflict {
		// An undecided proposal, or an area still holding projects: refused
		// with --force too.
		return abort(defaultText(outcome.FirstError(), "the project can't be archived"))
	}
	if status := mutationResultFailed(outcome.MutationResult, args, "project archive",
		defaultText(outcome.FirstError(), "failed to archive project")); status != 0 {
		return status
	}
	moved := outcome.TouchedIDs

	if flags["--json"] {
		w := jsonWriter()
		w.BeginObject()
		w.KeyInt("archived", len(moved))
		w.Key("moved_ids")
		w.Strings(moved)
		w.EndObject()
		if err := w.Err(); err != nil {
			return abort(err.Error())
		}
		out(w.String())
		return 0
	}
	out(fmt.Sprintf(`archived "%s" — %s moved to archive.jsonl`,
		view.Title, pluralize(len(moved), "record")))
	return 0
}

// rollbackResult turns the store's recorded rollback into a typed result.
//
// The project lifecycle calls report failure through a bare boolean or count,
// so the recorded rollback is the ONLY evidence that a mutation wrote and
// reverted. Without it a rolled-back write is indistinguishable from a project
// that simply was not found.
func rollbackResult(writer *store.Store, fallback store.MutationStatus) store.MutationResult {
	reason, stage := writer.LastRollback()
	if reason == "" {
		return store.MutationResult{Status: fallback}
	}
	status := store.MutationStoreInvalid
	if stage == store.RollbackWrite {
		status = store.MutationUnavailable
	}
	return store.MutationResult{
		Status: status, Errors: []string{reason},
		RolledBack: true, RollbackStage: stage,
	}
}

// emitProject re-reads and renders the now-current project.
//
// The project mutations return only ids and a summary, so the fresh view comes
// from a follow-up read rather than from the write — which also means it
// describes the file as it stands, not as the write intended it.
func (s *surfaceContext) emitProject(args []string, id string, asJSON bool, human string) int {
	queries, status := s.readQueries(args, "project")
	if status != 0 {
		return status
	}
	var view taskquery.ProjectView
	found := false
	if id != "" {
		for _, candidate := range projectCandidates(queries) {
			if candidate.ID == id {
				view, found = candidate, true
				break
			}
		}
	}
	if asJSON {
		w := jsonWriter()
		if !found {
			w.BeginObject()
			w.EndObject()
		} else {
			writeProjectJSON(w, view)
		}
		if err := w.Err(); err != nil {
			return abort(err.Error())
		}
		out(w.String())
		return 0
	}
	out(human)
	if found {
		out("  " + projectRow(view, 0))
	}
	return 0
}

var projectLineRef = regexp.MustCompile(`(?i)\AL(\d+)\z`)

// resolveProject resolves a project <ref> to exactly one view, or exits 2.
//
// The precedence is task-ref precedence one level up: an exact 8-hex section id
// wins, then an L<line> section line, then a case-insensitive title substring
// across projects and areas. The `projects` listing plus the reserved GTD lists
// is the candidate set — see projectCandidates — so an empty area is not
// addressable, which matches what `projects` shows.
// projectCandidates is what a `project` verb may address: the listing, plus the
// reserved GTD lists it deliberately leaves out.
//
// The listing answers "what are my commitments", and Next Actions / Waiting For
// / Someday-Maybe are saved queries rather than commitments, so they are not on
// it. They are still real sections a human can rename or archive from the TUI,
// and a capability reachable only through a UI is a feature agents cannot use —
// so resolution admits them even though the listing does not.
func projectCandidates(queries *taskquery.Queries) []taskquery.ProjectView {
	views := queries.ProjectsIncluding(true)
	seen := map[string]bool{}
	for _, view := range views {
		seen[view.ID] = true
	}
	// Every area is named, empty or holding only finished work, so a ref
	// reaches the section a person means rather than a longer namesake.
	for _, view := range queries.ProjectsInFileOrder() {
		if !seen[view.ID] {
			seen[view.ID] = true
			views = append(views, view)
		}
	}
	for _, section := range queries.ReservedLists() {
		if !seen[section.ID] {
			views = append(views, section)
		}
	}
	return views
}

func (s *surfaceContext) resolveProject(args []string, action, ref string) (taskquery.ProjectView, int) {
	return s.resolveProjectRef(args, action, ref, false)
}

// resolveProjectRef is resolveProject; with structural set, the Inbox and the
// Projects heading resolve too, so a move or removal naming one is refused
// for what it is instead of matching a longer title such as "Projects for fall".
func (s *surfaceContext) resolveProjectRef(args []string, action, ref string, structural bool) (taskquery.ProjectView, int) {
	return s.resolveProjectAmong(args, action, ref, structural, nil)
}

// resolveProjectAmong is resolveProjectRef with extra candidates beyond the
// projects, areas and saved lists.
func (s *surfaceContext) resolveProjectAmong(args []string, action, ref string, structural bool,
	extra func(*taskquery.Queries) []taskquery.ProjectView) (taskquery.ProjectView, int) {
	if strings.TrimSpace(ref) == "" {
		return taskquery.ProjectView{}, abort("missing <ref>")
	}
	queries, status := s.readQueries(args, action)
	if status != 0 {
		return taskquery.ProjectView{}, status
	}
	if checked, err := s.store.CheckedReadSnapshot(); err != nil || !checked.OK() {
		return taskquery.ProjectView{}, abort("task file is invalid — run `tasks check`")
	}
	views := projectRefCandidates(queries, structural)
	if extra != nil {
		seen := map[string]bool{}
		for _, view := range views {
			seen[view.ID] = true
		}
		for _, view := range extra(queries) {
			if !seen[view.ID] {
				views = append(views, view)
			}
		}
	}
	match := matchSectionRef(views, ref)
	if match.found {
		return match.view, 0
	}
	return taskquery.ProjectView{}, refuseSectionRef(args, action, ref, match, "project", "no project section on line ", nil)
}

// projectRefCandidates is what a project ref may name: projectCandidates, plus
// the Inbox and the Projects heading when the caller asks for the structural
// sections too.
func projectRefCandidates(queries *taskquery.Queries, structural bool) []taskquery.ProjectView {
	views := projectCandidates(queries)
	if structural {
		for _, section := range queries.Sections() {
			if role, found := queries.SectionKind(section.ID); found &&
				(role == taskquery.SectionInbox || role == taskquery.SectionProjectsRoot) {
				if view, ok := queries.SectionView(section.ID); ok {
					views = append(views, view)
				}
			}
		}
	}
	return views
}

// sectionMatch is what a ref came to against one set of sections: the one it
// names, the several whose titles it matched, or nothing.
type sectionMatch struct {
	view  taskquery.ProjectView
	found bool
	// candidates is the titles that matched when more than one did.
	candidates []taskquery.ProjectView
	// line is the digits of an `L<line>` ref that names none of the sections.
	line string
}

// matchSectionRef resolves a ref against a set of sections by the project-ref
// precedence: an `L<line>` section line, an exact id, an exact title, then a
// title substring. It reads nothing and refuses nothing; the caller decides
// what an empty or ambiguous answer means.
func matchSectionRef(views []taskquery.ProjectView, ref string) sectionMatch {
	if match := projectLineRef.FindStringSubmatch(strings.TrimSpace(ref)); match != nil {
		line, _ := strconv.Atoi(match[1])
		for _, view := range views {
			if view.Line == line {
				return sectionMatch{view: view, found: true}
			}
		}
		return sectionMatch{line: match[1]}
	}
	for _, view := range views {
		if view.ID != "" && strings.EqualFold(view.ID, strings.TrimSpace(ref)) {
			return sectionMatch{view: view, found: true}
		}
	}

	want := strings.ToLower(strings.TrimSpace(ref))
	matches := []taskquery.ProjectView{}
	// An exact title wins over longer titles that contain it.
	for _, view := range views {
		if strings.ToLower(strings.TrimSpace(view.Title)) == want {
			matches = append(matches, view)
		}
	}
	if len(matches) == 0 {
		for _, view := range views {
			if strings.Contains(strings.ToLower(view.Title), want) {
				matches = append(matches, view)
			}
		}
	}
	if len(matches) == 1 {
		return sectionMatch{view: matches[0], found: true}
	}
	return sectionMatch{candidates: matches}
}

// refuseSectionRef is the exit-2 refusal for a ref matchSectionRef could not
// settle: no section on the line it names, no title it matches, or several.
// noun is what the candidates are called; describe, when given, adds to a
// candidate's line what its title alone does not say.
func refuseSectionRef(args []string, action, ref string, match sectionMatch, noun, noLine string,
	describe func(taskquery.ProjectView) string) int {

	switch {
	case match.line != "":
		return projectRefFailed(args, action, "not_found", noLine+match.line, nil)
	case len(match.candidates) == 0:
		return projectRefFailed(args, action, "not_found", "no match: "+ref, nil)
	}
	lines := []string{fmt.Sprintf("ambiguous: %s — matches %d %ss:", ref, len(match.candidates), noun)}
	for _, view := range match.candidates {
		line := fmt.Sprintf("  L%d: %s", view.Line, view.Title)
		if describe != nil {
			line += describe(view)
		}
		lines = append(lines, line)
	}
	return projectRefFailed(args, action, "ambiguous", strings.Join(lines, "\n"), match.candidates)
}

// refFailed is the exit-2 refusal for a ref that resolved to nothing or to too
// much. Under --json the candidates are DATA, so a caller narrows its next
// attempt without parsing the display text it would otherwise have to read.
func projectRefFailed(args []string, action, code, message string, candidates []taskquery.ProjectView) int {
	if jsonRequested(args) {
		w := jsonWriter()
		w.BeginObject()
		w.Key("candidates")
		w.BeginArray()
		for _, view := range candidates {
			w.BeginObject()
			w.KeyStr("id", view.ID)
			w.KeyInt("line", view.Line)
			w.KeyStr("kind", view.Kind)
			w.KeyStr("title", view.Title)
			w.EndObject()
		}
		w.EndArray()
		w.KeyStr("error", code)
		w.KeyStr("action", action)
		w.KeyStr("message", message)
		w.EndObject()
		out(w.String())
	}
	fmt.Fprintln(os.Stderr, message)
	return 2
}

// openDescendantIDs is every OPEN task under a section, at any depth — the tasks
// a completion cascade closes. It walks the live parent pointers; order is
// irrelevant because the report re-sorts by line before printing.
func openDescendantIDs(queries *taskquery.Queries, sectionID string) []string {
	byParent := map[string][]string{}
	state := map[string]string{}
	kind := map[string]string{}
	for _, parsed := range queries.Snapshot().LiveRecords() {
		id := parsed.String("id")
		if id == "" {
			continue
		}
		byParent[parsed.String("parent")] = append(byParent[parsed.String("parent")], id)
		state[id] = parsed.String("state")
		kind[id] = parsed.String("type")
	}
	ids := []string{}
	queue := append([]string{}, byParent[sectionID]...)
	for len(queue) > 0 {
		current := queue[0]
		queue = append(queue[1:], byParent[current]...)
		if kind[current] == "task" && contains(taskquery.OpenStates(), state[current]) {
			ids = append(ids, current)
		}
	}
	return ids
}

func init() {
	register("project", (*surfaceContext).project)
}

// projectMove puts a project or area just before or after a sibling, which is
// the order a person's sidebar lists them in.
func (s *surfaceContext) projectMove(args []string) int {
	usage := "usage: tasks project move <ref> --before <ref> | --after <ref>"
	beforeRef, remaining, hasBefore, status := takeFlagValue(args, "--before")
	if status != 0 {
		return status
	}
	afterRef, remaining, hasAfter, status := takeFlagValue(remaining, "--after")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(remaining, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || hasBefore == hasAfter {
		return abort(usage)
	}
	view, status := s.resolveProjectRef(args, "project move", rest[0], true)
	if status != 0 {
		return status
	}
	after := hasAfter
	targetRef := beforeRef
	if after {
		targetRef = afterRef
	}
	target, status := s.resolveProject(args, "project move", targetRef)
	if status != 0 {
		return status
	}
	where := "before"
	if after {
		where = "after"
	}
	if refusal := s.sectionRefusalText(args, "project move", view.ID, "move"); refusal != "" {
		fmt.Fprintln(os.Stderr, refusal)
		return 1
	}
	if target.ID == view.ID || target.ParentID != view.ParentID {
		fmt.Fprintln(os.Stderr, "a project or area moves before or after another one in the same place")
		return 1
	}
	if flags["--dry-run"] {
		out(`would move "` + view.Title + `" ` + where + ` "` + target.Title + `"`)
		return 0
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.MoveSection(view.ID, target.ID, after, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project move",
		defaultText(outcome.FirstError(), "failed to move project")); status != 0 {
		return status
	}
	return s.emitProject(args, view.ID, flags["--json"], `moved "`+view.Title+`" `+where+` "`+target.Title+`"`)
}

// projectRemove deletes an empty project or area. One that holds anything,
// open or finished, is refused: move or archive its contents first.
func (s *surfaceContext) projectRemove(args []string) int {
	flags, rest, err := takeFlags(args, "--dry-run", "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks project remove <ref>")
	}
	view, status := s.resolveProjectRef(args, "project remove", rest[0], true)
	if status != 0 {
		return status
	}
	if refusal := s.sectionRefusalText(args, "project remove", view.ID, "remove"); refusal != "" {
		fmt.Fprintln(os.Stderr, refusal)
		return 1
	}
	queries, status := s.readQueries(args, "project remove")
	if status != 0 {
		return status
	}
	if !queries.SectionEmpty(view.ID) {
		fmt.Fprintln(os.Stderr, "only an empty project or area can be removed; move or archive what it holds first")
		return 1
	}
	if flags["--dry-run"] {
		out(`would remove "` + view.Title + `"`)
		return 0
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.RemoveSection(view.ID, nil)
	if status := mutationResultFailed(outcome.MutationResult, args, "project remove",
		defaultText(outcome.FirstError(), "failed to remove project")); status != 0 {
		return status
	}
	if flags["--json"] {
		out(`{"removed":` + strconv.Quote(view.ID) + `}`)
		return 0
	}
	out(`removed "` + view.Title + `"`)
	return 0
}

// sectionRefusalText is why a section action is refused for this section's
// structural role (the Inbox, the Projects heading), or "".
func (s *surfaceContext) sectionRefusalText(args []string, action, id, verb string) string {
	queries, status := s.readQueries(args, action)
	if status != 0 {
		return "could not read the task list"
	}
	role, found := queries.SectionKind(id)
	if !found {
		return ""
	}
	return taskquery.SectionActionRefusal(role, verb)
}

// projectPlace puts a project inside an area or back under the Projects
// heading, marking it as a project. A plain list directly inside an area may
// be named too, which turns it into a project in one step; --all-in does that
// for every plain list of one area.
func (s *surfaceContext) projectPlace(args []string) int {
	usage := "usage: tasks project place <ref> --area <area> | --no-area\n       tasks project place --all-in <area> [--dry-run]"
	areaRef, remaining, toArea, status := takeFlagValue(args, "--area")
	if status != 0 {
		return status
	}
	allRef, remaining, allIn, status := takeFlagValue(remaining, "--all-in")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(remaining, "--dry-run", "--json", "--no-area")
	if err != nil {
		return abort(err.Error())
	}
	if status := s.refuseUnsupportedSchema(args, "project place"); status != 0 {
		return status
	}
	if allIn {
		if len(rest) != 0 || toArea || flags["--no-area"] {
			return abort(usage)
		}
		return s.projectPlaceAll(args, allRef, flags["--dry-run"], flags["--json"])
	}
	if len(rest) != 1 || toArea == flags["--no-area"] {
		return abort(usage)
	}
	view, status := s.resolveProjectAmong(args, "project place", rest[0], false, plainAreaLists)
	if status != 0 {
		return status
	}
	destination, where := "", "under Projects"
	if toArea {
		area, status := s.resolveArea(args, "project place", areaRef)
		if status != 0 {
			return status
		}
		destination, where = area.ID, `in area "`+area.Title+`"`
	}
	if flags["--dry-run"] {
		out(`would place "` + view.Title + `" ` + where)
		return 0
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.PlaceProject(view.ID, destination, nil)
	if outcome.Status == store.MutationNoChange {
		return s.emitProject(args, view.ID, flags["--json"], `"`+view.Title+`" is already a project `+where)
	}
	if outcome.Status == store.MutationInvalid || outcome.Status == store.MutationConflict {
		fmt.Fprintln(os.Stderr, defaultText(outcome.FirstError(), "the project can't be placed there"))
		return outcome.ExitCode()
	}
	if status := mutationResultFailed(outcome.MutationResult, args, "project place",
		defaultText(outcome.FirstError(), "failed to place project")); status != 0 {
		return status
	}
	return s.emitProject(args, view.ID, flags["--json"], `placed "`+view.Title+`" `+where)
}

// projectPlaceAll marks every plain list directly inside one area as a project.
func (s *surfaceContext) projectPlaceAll(args []string, areaRef string, dryRun, asJSON bool) int {
	area, status := s.resolveArea(args, "project place", areaRef)
	if status != 0 {
		return status
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	outcome := app.PlaceAllInArea(area.ID, dryRun, nil)
	if outcome.Status == store.MutationInvalid || outcome.Status == store.MutationConflict {
		fmt.Fprintln(os.Stderr, defaultText(outcome.FirstError(), "the lists can't be placed"))
		return outcome.ExitCode()
	}
	if outcome.Status != store.MutationNoChange {
		if status := mutationResultFailed(outcome.MutationResult, args, "project place",
			defaultText(outcome.FirstError(), "failed to place the lists")); status != 0 {
			return status
		}
	}
	ids := outcome.TouchedIDs
	if ids == nil {
		ids = []string{}
	}
	queries, status := s.readQueries(args, "project place")
	if status != 0 {
		return status
	}
	if asJSON {
		w := jsonWriter()
		w.BeginObject()
		w.KeyStr("area_id", area.ID)
		w.KeyBool("dry_run", dryRun)
		if outcome.StoreRevision != "" {
			w.KeyStr("store_revision", outcome.StoreRevision)
		}
		w.Key("placed")
		w.BeginArray()
		for _, id := range ids {
			view, _ := queries.SectionView(id)
			w.BeginObject()
			w.KeyStr("id", id)
			w.KeyStr("title", view.Title)
			w.EndObject()
		}
		w.EndArray()
		w.EndObject()
		if err := w.Err(); err != nil {
			return abort(err.Error())
		}
		out(w.String())
		return 0
	}
	verb := "placed"
	if dryRun {
		verb = "would place"
	}
	if len(ids) == 0 {
		out(`no plain lists in "` + area.Title + `" to place`)
		return 0
	}
	out(fmt.Sprintf(`%s %s in "%s" as projects:`, verb, pluralize(len(ids), "list"), area.Title))
	for _, id := range ids {
		view, _ := queries.SectionView(id)
		out("  " + view.Title)
	}
	return 0
}

// plainAreaLists is every plain list directly inside an area: what `project
// place` may name besides projects.
func plainAreaLists(queries *taskquery.Queries) []taskquery.ProjectView {
	records := queries.Snapshot().LiveRecords()
	views := []taskquery.ProjectView{}
	for _, section := range queries.Sections() {
		if kind, _ := queries.SectionKind(section.ID); kind != taskquery.SectionArea {
			continue
		}
		for _, list := range store.PlainListsInArea(records, section.ID) {
			if view, found := queries.SectionView(list.String("id")); found {
				views = append(views, view)
			}
		}
	}
	return views
}
