package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/importer"
	"github.com/marcus/tasks/internal/store"
)

const importUsage = "usage: tasks import preview <file|-> [--format " + importFormatList + "] [--into <section>]\n" +
	"                            [--column field=Header]... [--date-order mdy|dmy]\n" +
	"                            [--select REF,REF,...] [--duplicates skip|keep] [--completed include|exclude]\n" +
	"                            [--ancestors carry|flat] [--json]\n" +
	"       tasks import apply <file|-> --token TOKEN [the same options as the preview] [--json]\n" +
	"\n" +
	"A preview with --select says what applying that choice does with every item and where\n" +
	"each lands. A chosen item whose parent is not chosen brings the parent along as an open\n" +
	"container (--ancestors carry, the default); --ancestors flat leaves the parents out.\n" +
	"The token is the same for any choice. It stops matching when the library, the file, the\n" +
	"options or the day change. Undo puts the library back as it was, so after `tasks undo`\n" +
	"the same token applies again: undoing an import does not use the proposal up."

const importFormatList = "todoist|json|ics|csv|text"

// importStale is the one sentence every surface says when a proposal no
// longer describes what an apply would do.
const importStale = "the library, the file or the options changed since the preview. Preview the import again."

var importSectionID = regexp.MustCompile(`\A[0-9a-f]{8}\z`)

func init() { register("import", (*surfaceContext).importTasks) }

// importTasks is the adapter for `tasks import preview` and `tasks import
// apply`. It reads the file, resolves a friendly --into reference to a stable
// section id, and renders; what the file means, what is lost and what is a
// duplicate are all decided by the shared import core.
func (s *surfaceContext) importTasks(args []string) int {
	if len(args) == 0 || (args[0] != "preview" && args[0] != "apply") {
		return abort(importUsage)
	}
	apply := args[0] == "apply"
	rest := args[1:]
	values := map[string]string{}
	for _, flag := range []string{"--format", "--into", "--date-order", "--token", "--select", "--duplicates", "--completed", "--ancestors"} {
		value, remaining, present, status := takeFlagValue(rest, flag)
		if status != 0 {
			return status
		}
		rest = remaining
		if present {
			values[flag] = value
		}
	}
	columns, rest, status := takeRepeatableValue(rest, "--column")
	if status != 0 {
		return status
	}
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 {
		return abort(importUsage)
	}
	if !apply {
		if _, given := values["--token"]; given {
			return abort("--token belongs to `tasks import apply`\n" + importUsage)
		}
	} else if values["--token"] == "" {
		return abort("tasks import apply needs the --token a preview printed\n" + importUsage)
	}
	if status := s.refuseUnsupportedSchema(args, "import"); status != 0 {
		return status
	}

	options := importer.Options{Format: values["--format"], DateOrder: defaultText(values["--date-order"], s.paths.DateOrder)}
	// The options exactly as given, in a stable order, so the apply command
	// a preview prints is the one that applies this proposal.
	given := []string{}
	for _, flag := range []string{"--format", "--into", "--date-order"} {
		if value, present := values[flag]; present {
			given = append(given, flag, value)
		}
	}
	for _, pair := range columns {
		given = append(given, "--column", pair)
	}
	// The choice is part of what was previewed, so the command carries it.
	for _, flag := range []string{"--select", "--duplicates", "--completed", "--ancestors"} {
		if value, present := values[flag]; present {
			given = append(given, flag, value)
		}
	}
	for _, pair := range columns {
		field, header, found := strings.Cut(pair, "=")
		if !found || strings.TrimSpace(field) == "" {
			return abort("--column takes field=Header, for example --column title=\"Task Name\"")
		}
		if options.Columns == nil {
			options.Columns = map[string]string{}
		}
		options.Columns[strings.TrimSpace(field)] = header
	}
	if into := strings.TrimSpace(values["--into"]); into != "" {
		id, status := s.importDestination(into)
		if status != 0 {
			return status
		}
		options.Into = id
	}

	source, err := readImportSource(rest[0])
	if err != nil {
		return abort(err.Error())
	}
	app, _, status := s.projectApplication()
	if status != 0 {
		return status
	}
	request := store.ImportRequest{Source: source, Options: options, Apply: apply, Token: values["--token"]}
	if selected, given := values["--select"]; given {
		request.Selection.Refs = []string{}
		for _, ref := range strings.Split(selected, ",") {
			if ref = strings.TrimSpace(ref); ref != "" {
				request.Selection.Refs = append(request.Selection.Refs, ref)
			}
		}
	}
	request.Selection.Duplicates = values["--duplicates"]
	request.Selection.Completed = values["--completed"]
	request.Selection.Ancestors = values["--ancestors"]
	result := app.Import(request)
	if !result.OK() {
		message := defaultText(result.FirstError(), "could not import the file")
		if result.Status == store.MutationStale {
			message = importStale
		}
		if result.Refusal != nil && flags["--json"] {
			// A refusal about the file carries its own reason and line; the
			// generic mutation document has no place for either.
			document := map[string]any{
				"rolled_back": false, "error": "import_refused", "action": "import",
				"reason": result.Refusal.Code, "message": message,
			}
			if result.Refusal.Line > 0 {
				document["line"] = result.Refusal.Line
			}
			raw, _ := json.Marshal(document)
			out(string(raw))
			fmt.Fprintln(os.Stderr, importVisible(message))
			return 1
		}
		return mutationResultFailed(result.MutationResult, args, "import", importVisible(message))
	}
	if !apply {
		if flags["--json"] {
			return restoreJSON(result.Proposal, result.StoreRevision)
		}
		printImportPreview(*result.Proposal, append([]string{rest[0]}, given...))
		return 0
	}
	if flags["--json"] {
		return importAppliedJSON(result)
	}
	printImportApplied(result)
	return 0
}

// importDestination resolves --into: a section id, or a section name read
// with the same widening match a capture uses.
func (s *surfaceContext) importDestination(reference string) (string, int) {
	if importSectionID.MatchString(strings.ToLower(reference)) {
		return strings.ToLower(reference), 0
	}
	section, found := s.store.SectionNamed(reference)
	if !found {
		return "", abort("no project or section matches " + rubyInspectQuote(reference))
	}
	return section.String("id"), 0
}

// readImportSource reads the whole file, or standard input for "-". It stops
// one byte past the import limit so an enormous file is refused by the core
// with its real reason instead of being read into memory first.
func readImportSource(path string) ([]byte, error) {
	var reader io.Reader = os.Stdin
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %s", path, strings.TrimPrefix(err.Error(), "open "+path+": "))
		}
		defer file.Close()
		reader = file
	}
	source, err := io.ReadAll(io.LimitReader(reader, importer.MaxSourceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %s", path, err.Error())
	}
	return source, nil
}

func importAppliedJSON(result store.ImportResult) int {
	raw, err := json.Marshal(map[string]any{
		"data": application.ImportApplied(result),
		"meta": map[string]any{"store_revision": result.StoreRevision, "changed": result.Changed()},
	})
	if err != nil {
		return abort(err.Error())
	}
	out(string(raw))
	return 0
}

func importWhen(label string, value *importer.When) string {
	if value == nil {
		return ""
	}
	return "  " + label + " " + strings.TrimSpace(value.Date+" "+value.Time+" "+value.Timezone)
}

// printImportPreview is the human proposal: the items as an outline, then
// everything that would be lost, the warnings, the duplicates and the command
// that applies exactly this proposal.
func printImportPreview(proposal importer.Proposal, applyArgs []string) {
	detected := ""
	if proposal.FormatDetected {
		detected = " (detected)"
	}
	counts := proposal.Counts
	out(fmt.Sprintf("Import preview: %s%s, %s and %s", importer.FormatLabel(proposal.Format), detected,
		pluralize(counts.Tasks, "task"), pluralize(counts.Projects, "project")))
	place := func(target importer.Place) string {
		if target.Exists {
			return importQuoted(target.Title)
		}
		return importQuoted(target.Title) + " (created on apply)"
	}
	if proposal.Destination.Default {
		out("Into: tasks to " + place(proposal.Destination.Tasks) + ", lists and projects under " + place(proposal.Destination.Projects))
	} else {
		out("Into: " + place(proposal.Destination.Tasks))
	}
	out("")
	// A loss on most of the file (every Todoist row names its author) is said
	// once in the summary below, not under every item. --json lists them all.
	everywhere := map[string]bool{}
	for _, loss := range proposal.Losses {
		if loss.Count > 5 && loss.Count*2 > counts.Items {
			everywhere[loss.Field+"\x00"+loss.Kind] = true
		}
	}
	indents := map[string]int{}
	for _, item := range proposal.Items {
		indent := 0
		if item.ParentRef != nil {
			indent = indents[*item.ParentRef] + 1
		}
		indents[item.Ref] = indent
		line := fmt.Sprintf("%5s  %s", item.Ref, strings.Repeat("  ", indent))
		if item.Kind == "project" {
			line += importVisible(item.Title) + "/"
		} else {
			line += *item.State + " " + importVisible(item.Title)
			if item.Priority != nil {
				line += "  [" + *item.Priority + "]"
			}
			line += importWhen("start", item.Scheduled) + importWhen("due", item.Deadline)
			if item.Recurrence != nil {
				// A repeat counted from completion has no dates of its own;
				// the three shown are what on-time completion would give.
				assumed := ""
				if item.Recurrence.FromCompletion {
					assumed = " if each is completed on the day it is due"
				}
				line += "  repeats " + item.Recurrence.Rule + " (" + item.Recurrence.Description +
					"; next " + strings.Join(item.Recurrence.Next, ", ") + assumed + ")"
			}
			for _, tag := range item.Tags {
				line += " +" + importVisible(strings.TrimPrefix(tag, "+"))
			}
		}
		if item.Duplicate != nil {
			switch {
			case item.Kind == "project":
				line += "  [joins the existing project " + *item.Duplicate.MatchedID + "]"
			case item.Duplicate.Of == "library":
				line += "  [duplicate of " + *item.Duplicate.MatchedID + ": " + *item.Duplicate.MatchedIn + ", by " + strings.ReplaceAll(item.Duplicate.Reason, "_", " ") + "]"
			default:
				line += "  [duplicate of item " + *item.Duplicate.MatchedRef + " in this file]"
			}
		}
		// What applying the previewed choice does with the item, where that
		// is not simply "created where the outline shows it".
		switch outcome := item.Outcome; {
		case outcome.Action == importer.ActionCarry:
			line += "  [brought along to hold what is under it: created open, with its title only; " +
				strings.ReplaceAll(*outcome.Reason, "_", " ") + "]"
		case outcome.Action == importer.ActionSkip && item.Duplicate == nil:
			line += "  [not imported: " + strings.ReplaceAll(*outcome.Reason, "_", " ") + "]"
		case outcome.Detached && outcome.Under != nil:
			line += "  [lands under " + importQuoted(outcome.Under.Title) + ", away from its parent in the file]"
		}
		out(line)
		for _, loss := range item.Losses {
			if everywhere[loss.Field+"\x00"+loss.Kind] {
				continue
			}
			verb := "not imported"
			if loss.Kind == importer.LossChanged {
				verb = "changed"
			}
			out(fmt.Sprintf("       %s  ! %s %s (%s): %s", strings.Repeat("  ", indent), importVisible(loss.Field),
				importQuoted(loss.Value), verb, importVisible(loss.Reason)))
		}
		for _, warning := range item.Warnings {
			out(fmt.Sprintf("       %s  ? %s", strings.Repeat("  ", indent), importVisible(warning.Message)))
		}
	}
	if len(proposal.Losses) > 0 {
		out("")
		out(fmt.Sprintf("Lost or changed (%d):", counts.Losses))
		for _, loss := range proposal.Losses {
			verb := "not imported"
			if loss.Kind == importer.LossChanged {
				verb = "changed"
			}
			// One reason is said on the field's own line. Several are listed
			// beneath it, each with how often and an example of its own.
			if len(loss.Reasons) == 1 {
				out(fmt.Sprintf("  %-14s %4d× %s: %s (for example %s)", importVisible(loss.Field), loss.Count, verb,
					importVisible(loss.Reasons[0].Reason), importQuoted(loss.Reasons[0].Example)))
				continue
			}
			out(fmt.Sprintf("  %-14s %4d× %s, for %d reasons:", importVisible(loss.Field), loss.Count, verb, len(loss.Reasons)))
			for _, reason := range loss.Reasons {
				out(fmt.Sprintf("  %-14s %4d× %s (for example %s)", "", reason.Count, importVisible(reason.Reason), importQuoted(reason.Example)))
			}
		}
	}
	if len(proposal.Warnings) > 0 {
		out("")
		out("About the file:")
		for _, warning := range proposal.Warnings {
			out("  ? " + importVisible(warning.Message))
		}
	}
	out("")
	if counts.Duplicates > 0 {
		out(fmt.Sprintf("Likely duplicates: %d (%d already in the library, %d repeated in the file). Skipped unless you pass --duplicates keep.",
			counts.Duplicates, counts.DuplicatesInLibrary, counts.DuplicatesInFile))
	}
	out(fmt.Sprintf("Applying creates %d of %s. Nothing has been written.", counts.WillCreate, pluralize(counts.Items, "item")))
	if counts.WillCarry > 0 {
		out(fmt.Sprintf("%d of those %s not chosen and %s, so what was chosen keeps its place. Pass --ancestors flat to leave %s out.",
			counts.WillCarry, pluralWord(counts.WillCarry, "is a parent that was", "are parents that were"),
			pluralWord(counts.WillCarry, "is brought along as an open container", "are brought along as open containers"),
			pluralWord(counts.WillCarry, "it", "them")))
	}
	if counts.WillDetach > 0 {
		out(fmt.Sprintf("%s away from %s parent in the file, because the parent is not imported (--ancestors flat).",
			pluralWord(counts.WillDetach, "1 item lands", fmt.Sprintf("%d items land", counts.WillDetach)), pluralWord(counts.WillDetach, "its", "their")))
	}
	out("")
	words := []string{"tasks", "import", "apply"}
	for _, word := range applyArgs {
		words = append(words, importShellWord(word))
	}
	out("Apply exactly this proposal with:")
	out("  " + strings.Join(append(words, "--token", proposal.Token), " "))
}

func pluralWord(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

func printImportApplied(result store.ImportResult) {
	counts := application.ImportApplied(result)["counts"].(map[string]int)
	tasks, projects := counts["created_tasks"], counts["created_projects"]
	reasons := map[string]int{}
	order := []string{}
	for _, skipped := range result.Skipped {
		if reasons[skipped.Reason] == 0 {
			order = append(order, skipped.Reason)
		}
		reasons[skipped.Reason]++
	}
	skipped := ""
	if len(result.Skipped) > 0 {
		parts := []string{}
		for _, reason := range order {
			parts = append(parts, fmt.Sprintf("%d %s", reasons[reason], strings.ReplaceAll(reason, "_", " ")))
		}
		skipped = fmt.Sprintf("; skipped %d (%s)", len(result.Skipped), strings.Join(parts, ", "))
	}
	if !result.Changed() {
		out("nothing to import" + skipped)
		return
	}
	created := pluralize(tasks, "task")
	if projects > 0 {
		created += " and " + pluralize(projects, "project")
	}
	out(fmt.Sprintf("imported %s from %s%s. `tasks undo` reverts all of it.",
		created, importer.FormatLabel(result.Proposal.Format), skipped))
	// Where the result is not what the outline alone would suggest, say so:
	// parents that came along unasked, and items that lost their parent.
	titles := map[string]string{}
	for _, item := range result.Proposal.Items {
		titles[item.Ref] = item.Title
	}
	carried, detached := []string{}, []string{}
	for _, entry := range result.Created {
		if entry.Carried {
			carried = append(carried, importQuoted(titles[entry.Ref]))
		}
		if entry.Detached {
			detached = append(detached, importQuoted(titles[entry.Ref]))
		}
	}
	if len(carried) > 0 {
		out(fmt.Sprintf("%d of those %s not chosen and came along as %s, with the title only, to hold what was: %s.",
			len(carried), pluralWord(len(carried), "is a parent that was", "are parents that were"),
			pluralWord(len(carried), "an open container", "open containers"), importSome(carried)))
	}
	if len(detached) > 0 {
		out(fmt.Sprintf("%d landed away from %s parent in the file, because the parent was not imported: %s.",
			len(detached), pluralWord(len(detached), "its", "their"), importSome(detached)))
	}
}

// importSome lists the first few of a set of titles and counts the rest.
func importSome(titles []string) string {
	if len(titles) <= 5 {
		return strings.Join(titles, ", ")
	}
	return strings.Join(titles[:5], ", ") + fmt.Sprintf(" and %d more", len(titles)-5)
}

// importVisible makes text from someone else's file safe to print on a
// terminal, on one line. The engine already removes control characters from
// what it stores, but a loss quotes the original value, and a title may still
// hold characters that reorder or hide text. Each of those is shown as an
// escape such as \u{202e}, and a line break or a tab as \n or \t: a value
// that could start a line of its own could pass for the preview's own words.
// Joiners that emoji and many scripts need are left alone.
func importVisible(text string) string {
	var out strings.Builder
	for _, char := range text {
		importEscape(&out, char)
	}
	return out.String()
}

// importQuoted is importVisible inside double quotes, for a value shown as
// the file spelled it.
func importQuoted(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range text {
		switch char {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		default:
			importEscape(&out, char)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func importEscape(out *strings.Builder, char rune) {
	switch {
	case char == '\n':
		out.WriteString(`\n`)
	case char == '\t':
		out.WriteString(`\t`)
	case unicode.IsControl(char), importer.Hidden(char), char == 0x2028, char == 0x2029:
		fmt.Fprintf(out, "\\u{%x}", char)
	default:
		out.WriteRune(char)
	}
}

// importShellWord quotes one word of a printed command for a POSIX shell.
func importShellWord(word string) string {
	if word != "" && strings.Trim(word, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:@%+=,-") == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
