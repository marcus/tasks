package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
)

// delegateUsage quotes the mode vocabulary the store will actually enforce, so
// a configured set reaches the usage line without a second literal here.
func delegateUsage(modes record.ModeVocabulary) string {
	return "usage: tasks delegate <ref> <" + strings.Join(record.Modes(modes).Modes(), "|") + ">" +
		" [--agent <name|any>] [--note <text>|--note-file <path|->]  |  " +
		"tasks delegate <ref> --to <email> [<mode>] [--note …] [--keep-state]  |  " +
		"tasks delegate <ref> --note <text|off>"
}

// noteInput resolves the briefing from the two spellings that can carry one.
//
// --note-file exists because a note is a BRIEFING — how to work on the task,
// where the work should land, what to avoid — and the agent writing one should
// not have to fight shell quoting to send a paragraph with newlines and quotes
// in it. `-` reads standard input, which is the spelling every other Unix tool
// uses for the same idea.
//
// The two are mutually exclusive rather than merged: a caller that passed both
// meant one of them, and picking for it would silently discard a briefing.
func noteInput(args []string) (text string, rest []string, given bool, err error) {
	inline, rest, hasInline := extractValue(args, "--note")
	fromFile, rest, hasFile := extractValue(rest, "--note-file")
	switch {
	case hasInline && hasFile:
		return "", rest, false, fmt.Errorf("delegate takes --note or --note-file, not both")
	case hasInline:
		if err := refuseFlagAsValue("--note", inline); err != nil {
			return "", rest, false, err
		}
		return inline, rest, true, nil
	case !hasFile:
		return "", rest, false, nil
	}
	if err := refuseFlagAsValue("--note-file", fromFile); err != nil {
		return "", rest, false, err
	}
	if fromFile == "-" {
		content, readErr := io.ReadAll(os.Stdin)
		if readErr != nil {
			return "", rest, false, fmt.Errorf("cannot read the note from stdin: %v", readErr)
		}
		return normalizeNoteLineEndings(string(content)), rest, true, nil
	}
	content, readErr := os.ReadFile(fromFile)
	if readErr != nil {
		return "", rest, false, fmt.Errorf("cannot read the note file %q: %v", fromFile, readErr)
	}
	return normalizeNoteLineEndings(string(content)), rest, true, nil
}

// refuseFlagAsValue catches the option that ate the next flag.
//
// `--note --keep-state` is `extractValue` doing exactly what it is told: it
// takes the next argv element whatever it is. For every other option in this
// CLI that misfire is loud, because the swallowed word then fails the option's
// own validation. A note is FREE TEXT, so `--keep-state` is a perfectly valid
// briefing — the task would be delegated with a flag name as its instructions
// and the flag's intent silently dropped, exit 0. A value that begins with
// `--` is refused instead. A note legitimately starting with a single dash
// ("-x is dangerous") is untouched, because it is not a flag spelling.
func refuseFlagAsValue(option, value string) error {
	if !strings.HasPrefix(value, "--") {
		return nil
	}
	return fmt.Errorf("%s expects a value, but got the flag %q — "+
		"put the flag before %s, or pass the text after -- if it really starts with dashes",
		option, value, option)
}

// normalizeNoteLineEndings converts a file's line endings to the one the schema
// allows.
//
// The note schema permits `\n` precisely so a briefing can have paragraphs, and
// refuses every other control character. `\r` is one of those, so a file
// written on Windows — or pasted through an editor that preserves CRLF —
// would be refused for a character the user cannot see, by the one flag that
// exists to carry multi-paragraph prose. Normalizing at this input boundary is
// the fix; the schema itself stays exactly as strict as it was, because it also
// guards bytes that never came through here.
func normalizeNoteLineEndings(text string) string {
	if !strings.ContainsRune(text, '\r') {
		return text
	}
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// clearsNote reports the clearing spelling. It is the SAME two words a work
// reference clears with, and they are reserved mode names, so a clear
// instruction can never be mistaken for a mode. An empty --note clears too:
// there is nothing else "" could mean.
func clearsNote(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	for _, word := range workRefClearWords {
		if strings.EqualFold(trimmed, word) {
			return true
		}
	}
	return false
}

const workerHint = "pass --worker <id> or set TASKS_WORKER_ID"

// delegate hands a task to the agent pool or to a named person.
//
// Refs resolve across proposed and closed tasks on purpose, so an ineligible
// target reports the STATE that refuses it rather than a bare no-match: "task
// is DONE" is actionable, "no match" for a task the user can see is not.
func (s *surfaceContext) delegate(args []string) int {
	usage := delegateUsage(s.writeStore().Modes())
	to, rest, _ := extractValue(args, "--to")
	agent, rest, hasAgent := extractValue(rest, "--agent")
	note, rest, hasNote, err := noteInput(rest)
	if err != nil {
		return abort(err.Error())
	}
	flags, rest, err := takeFlags(rest, "--json", "--keep-state")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return abort(usage)
	}
	ref := rest[0]
	mode := joinPositional(rest[1:])
	// A mode is valid alongside --to: who holds the work and what KIND of
	// delegation it is are orthogonal facts, and a person can be asked to
	// review just as an agent can.
	if to == "" && mode == "" && !hasNote && !hasAgent {
		return abort(usage)
	}
	if hasAgent {
		if to != "" {
			return abort("a named agent belongs to an agent delegation, not a person (--agent with --to)")
		}
		if err := refuseFlagAsValue("--agent", agent); err != nil {
			return abort(err.Error())
		}
	}
	if !utf8.ValidString(note) {
		// argv and a file both hand over bytes; there is nothing to re-tag, so
		// the refusal is the whole rule.
		return abort("delegation note is not valid UTF-8 text")
	}
	queries, status := s.readQueries(args, "delegate")
	if status != 0 {
		return status
	}
	item, code := resolveRef(queries, ref, refScope{includeDone: true})
	if code != 0 {
		return code
	}

	// A note with no assignee and no mode is a briefing REWRITE on the
	// delegation that already exists: an owner correcting instructions should
	// not have to restate who holds the work and in what mode.
	if to == "" && mode == "" && !hasAgent {
		return s.delegationNote(args, item, note, flags["--json"])
	}

	kind, assignee := "agent", ""
	if to != "" {
		kind, assignee = "human", to
	}
	// A named agent may be sent no mode: it then decides how far to go. The
	// pool needs one, so moving a reservation back to it with no mode keeps
	// the task's current agent mode.
	if hasAgent {
		current := ""
		if marker := delegationFields(item.Delegation); marker != nil && marker["kind"] == "agent" {
			current = marker["mode"]
		}
		mode = application.PoolMode(kind, mode, agent, true, current)
	}

	// The marker this write will REPLACE, read before the write. Whether an
	// inherited WAITING is cleared depends on what the marker was at the moment
	// it changed, and the store does not report it.
	previous := delegationFields(item.Delegation)

	coalesceKey := s.delegationCoalesceKey("delegate")
	writer := s.writeStore()
	// One store call carries who, in what mode, and the briefing — so the
	// three-part delegation is ONE write and therefore one undo step. Composing
	// it out of a delegate followed by a note write would cost two undos and
	// could half-apply.
	stored := ""
	if hasNote && !clearsNote(note) {
		stored = note
	}
	result := writer.WriteDelegation(store.DelegationRequest{
		ID: item.ID, Verb: store.VerbDelegate, Kind: kind, Mode: mode, Assignee: assignee,
		Note: stored, SetNote: hasNote, CoalesceKey: coalesceKey,
		Agent: application.NormalizeAgentName(agent), SetAgent: hasAgent,
	})
	if status := s.delegationFailed(result, args, "delegate"); status != 0 {
		return status
	}

	// The state follow-up, and its exact inverse. Handing a task to a person
	// moves it to WAITING: the next action really is outside the owner's
	// control. Replacing that person with the agent pool undoes exactly that —
	// agent-ready work is actionable again. Only a WAITING INHERITED from the
	// human delegation is cleared; a WAITING the owner set for their own reasons
	// is theirs to keep. Both land in the SAME undo step as the delegation.
	stateChanged := false
	if !flags["--keep-state"] {
		stateChanged = s.delegateStateFollowUp(writer, item, kind, mode, assignee,
			previous, coalesceKey, &result)
	}

	if flags["--json"] {
		return s.reportTouchedSnapshot(s.delegationSnapshot(result), []string{item.ID}, true, nil)
	}
	return s.printDelegationHeadlineChanged(result, item.ID, stateChanged)
}

// delegationSnapshot is the read a delegation report renders from: the write's
// own snapshot when it wrote, and a fresh read when it deliberately did not.
//
// An idempotent repeat is the case that matters. It carries no snapshot because
// it changed nothing, and reporting "task store unavailable" for a call that
// succeeded would be the wrong answer to the right question.
func (s *surfaceContext) delegationSnapshot(result store.MutationResult) *store.Snapshot {
	if result.ReadSnapshot != nil {
		return result.ReadSnapshot
	}
	snapshot, err := s.store.ReadSnapshot(false)
	if err != nil {
		return nil
	}
	return snapshot
}

// delegateStateFollowUp performs the WAITING default, or its inverse, and
// reports whether it wrote. A failed follow-up never turns a successful
// delegation into a failure: the composed fact is simply false.
func (s *surfaceContext) delegateStateFollowUp(writer *store.Store, item store.Item,
	kind, mode, assignee string, previous map[string]string, coalesceKey string,
	result *store.MutationResult) bool {

	replacingHuman := previous != nil && previous["kind"] == "human"
	if kind != "human" && !replacingHuman {
		return false
	}
	current, found := s.delegationItem(*result, item.ID)
	if !found {
		return false
	}

	target, label := "", ""
	if kind == "human" {
		if current.State == "WAITING" {
			return false
		}
		target = "WAITING"
		label = "delegate → " + assignee + ": " + current.Title
	} else {
		if current.State != "WAITING" {
			return false
		}
		target = "TODO"
		label = "agent-ready" + record.DelegationModeLabel(mode) + ": " + current.Title
	}

	today, status := s.today()
	if status != 0 {
		return false
	}
	patched := writer.PatchTaskCoalesced(item.ID, store.FieldState, target,
		patchBaseline(writer, item.ID, store.FieldState), label, today, coalesceKey)
	if !patched.Changed() {
		return false
	}
	if patched.ReadSnapshot != nil {
		result.ReadSnapshot = patched.ReadSnapshot
	}
	return true
}

// delegationNote rewrites the briefing on a delegation that already exists.
//
// It is deliberately reachable only through `delegate`: the note is one of the
// delegation's three parts, not a thing of its own, and a separate command
// would invite the reading that a note can exist without a delegation.
func (s *surfaceContext) delegationNote(args []string, item store.Item, note string, asJSON bool) int {
	text := note
	if clearsNote(text) {
		text = ""
	}
	result := s.writeStore().WriteDelegation(store.DelegationRequest{
		ID: item.ID, Verb: store.VerbDelegationNote, Note: text, SetNote: true,
	})
	if status := s.delegationFailed(result, args, "delegation_note"); status != 0 {
		return status
	}
	if asJSON {
		return s.reportTouchedSnapshot(s.delegationSnapshot(result), []string{item.ID}, true, nil)
	}
	title := s.delegationTitle(result, item)
	if text == "" {
		out("delegation note cleared: " + title)
		return 0
	}
	out("delegation note set: " + title)
	return 0
}

// claim takes an agent-pool task for one worker.
func (s *surfaceContext) claim(args []string) int {
	workerFlag, rest, _ := extractValue(args, "--worker")
	flags, rest, err := takeFlags(rest, "--json")
	if err != nil {
		return abort(err.Error())
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return abort("usage: tasks claim <ref> --worker <id> [--json]")
	}
	worker := strings.TrimSpace(workerFlag)
	if worker == "" {
		worker = strings.TrimSpace(env.Get("TASKS_WORKER_ID"))
	}
	if worker == "" {
		return abort("missing worker id — " + workerHint)
	}

	queries, status := s.readQueries(args, "claim")
	if status != 0 {
		return status
	}
	item, code := resolveRef(queries, rest[0], refScope{includeDone: true})
	if code != 0 {
		return code
	}

	// The key is minted even though `claim` does not pass one to the store: the
	// mint is per-OPERATION and shared with the other delegation verbs, so
	// skipping the draw would shift every later key by one.
	s.delegationCoalesceKey("claim")
	result := s.writeStore().Claim(item.ID, worker, "")
	if status := s.delegationFailed(result, args, "claim"); status != 0 {
		return status
	}
	return s.claimResource(result, item.ID, flags["--json"])
}

// delegationFailed is the delegation-shaped refusal, and it differs from every
// other mutation refusal in exactly one way: a CONFLICT names who holds the
// work and since when.
//
// That is the whole content of the answer for an agent that lost a race. A
// message alone would make it re-parse prose to learn whether to back off, so
// the holder and the instant are their own fields.
func (s *surfaceContext) delegationFailed(result store.MutationResult, args []string, action string) int {
	if result.OK() {
		return 0
	}
	if result.Status == store.MutationConflict {
		// Two spellings of one refusal: `message` quotes the stored UTC instant
		// for the JSON envelope, `human` speaks the reader's clock on stderr.
		message := "conflict: " + defaultText(result.FirstError(), "delegation conflict")
		human := s.localizedStamps(message, result.Summary.At)
		if action == "claim" && result.Summary.ReservedFor != "" {
			message = "conflict: reserved for " + result.Summary.ReservedFor
			human = message
		} else if action == "claim" && result.Summary.Holder != "" {
			// Composed from the STRUCTURED holder and instant rather than
			// rewritten out of prose: a worker id is free-form enough to be
			// spelled like a timestamp, and a substring swap would translate
			// the holder's name into a time.
			message = fmt.Sprintf("conflict: already claimed by %s at %s",
				result.Summary.Holder, result.Summary.At)
			human = fmt.Sprintf("conflict: already claimed by %s at %s",
				result.Summary.Holder, s.readerContext().StampLabel(result.Summary.At))
		}
		if jsonRequested(args) {
			w := jsonWriter()
			w.BeginObject()
			w.KeyStr("error", "conflict")
			w.KeyStr("action", result.Summary.Action)
			w.KeyStrOrNull("id", result.Summary.TaskID)
			w.KeyStrOrNull("holder", result.Summary.Holder)
			w.KeyStrOrNull("at", result.Summary.At)
			if result.Summary.ReservedFor != "" {
				w.KeyStr("reserved_for", result.Summary.ReservedFor)
			}
			w.KeyStr("message", message)
			w.EndObject()
			out(w.String())
		}
		// stdout is the machine's copy and keeps the stored UTC instant in both
		// `at` and the sentence that quotes it. stderr is the person's copy, so
		// the same instant is spoken in the zone they read every other date in.
		fmt.Fprintln(os.Stderr, human)
		return result.ExitCode()
	}
	// An `invalid` refusal already carries the sentence that explains it, and
	// it is printed bare — not wrapped in the generic summary, and without a
	// JSON envelope, which is the recorded Ruby behaviour.
	if result.Status == store.MutationInvalid && result.FirstError() != "" {
		return abort(result.FirstError())
	}
	return mutationResultFailed(result, args, action, "failed to update delegation")
}

// claimResource prints the WHOLE canonical resource, not just the marker: a
// worker claims the task and reads the authority it is working under in one
// step. That is why it carries the four members the standard row omits — the
// closed date, the notes, the project and the links.
func (s *surfaceContext) claimResource(result store.MutationResult, id string, asJSON bool) int {
	if !asJSON {
		return s.printDelegationHeadline(result, id)
	}
	queries, status := s.readQueries(nil, "claim")
	if status != 0 {
		return status
	}
	item, found := s.delegationItem(result, id)
	if !found {
		return abort("task store unavailable")
	}
	links := queries.Links(item)
	notes := taskNotes(queries, item)

	w := jsonWriter()
	writeItemJSONWith(w, queries, item, func(w *jsonout.Writer) {
		w.KeyStrOrNull("closed", item.Closed)
		w.Key("notes")
		w.Strings(notes)
		// `project` is deliberately not written again: the standard row already
		// carries it, and Ruby's merge overwrites in place rather than appending.
		w.Key("links")
		w.BeginArray()
		for _, link := range links {
			w.BeginObject()
			writeLinkMembers(w, link)
			w.EndObject()
		}
		w.EndArray()
	})
	if err := w.Err(); err != nil {
		return abort(err.Error())
	}
	out(w.String())
	return 0
}

// printDelegationHeadline prints the DELEGATION line, not the task headline:
// who holds the task and in what capacity, which is the question the verb was
// asked. `delegate`, `claim`, `release` and `list --delegated` all print through
// the same function so the four surfaces cannot drift apart.
func (s *surfaceContext) printDelegationHeadline(result store.MutationResult, id string) int {
	return s.printDelegationHeadlineChanged(result, id, false)
}

// printDelegationHeadlineChanged is the same line with the state appended when
// THIS write moved it. Replacing a person with the agent pool leaves WAITING
// alone, and printing a state change that did not happen would surprise.
func (s *surfaceContext) printDelegationHeadlineChanged(result store.MutationResult, id string,
	stateChanged bool) int {

	queries, status := s.readQueries(nil, "delegate")
	if status != 0 {
		return status
	}
	item, found := s.delegationItem(result, id)
	if !found {
		return abort("task store unavailable")
	}
	headline := delegationHeadline(queries, item)
	if stateChanged {
		marker := delegationFields(item.Delegation)
		if marker != nil && marker["status"] == "ready" {
			headline = "agent-ready" + record.DelegationModeLabel(marker["mode"]) + agentSuffix(marker) +
				" → " + item.State + ": " + item.Title
		}
	}
	out(headline)
	return 0
}

// delegationCoalesceKey mints one key per operation, so only this operation's
// own follow-up write can merge into its journal entry — never an unrelated
// neighbouring edit.
func (s *surfaceContext) delegationCoalesceKey(action string) string {
	return "delegation-" + action + "-" + s.mintDelegationKey()
}

// agentSuffix names the agent a ready delegation is reserved for: " for clara".
func agentSuffix(marker map[string]string) string {
	if agent := marker["agent"]; agent != "" {
		return " for " + agent
	}
	return ""
}

func defaultText(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func init() {
	register("delegate", (*surfaceContext).delegate)
	register("claim", (*surfaceContext).claim)
}
