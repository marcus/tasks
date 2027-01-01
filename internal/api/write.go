package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/record"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/temporal"
)

// The write surface.
//
// Two things are worth stating up front, because they explain most of what is
// here and every refusal that is not.
//
// First, an adapter validates SHAPE and nothing else. Whether a state
// transition is legal, whether a claim may be taken, whether a schedule can
// ever fire — all of that belongs to the store and reaches this file as a
// status in the shared vocabulary. What this file owns is the mapping from that
// vocabulary onto HTTP, and the message a client reads.
//
// Second, where the Go store cannot perform an operation AT ALL, the route
// answers 501 with a stated reason rather than approximating it. A half-working
// write against a task store is the one failure mode the user cannot recover
// from, and an endpoint that silently ignored an If-Match or dropped a field
// would be exactly that. Every such refusal names the missing capability.

// createFields is App::CREATE_FIELDS.
var createFields = []string{
	"title", "priority", "tags", "contexts", "deferred", "scheduled", "scheduled_time",
	"deadline", "deadline_time", "state", "project", "parent_id", "recurrence", "recur_anchor", "lead",
	"body", "apply_host_context", "links", "checklist", "proposed_by",
}

// patchFields is App::PATCH_FIELDS.
var patchFields = []string{
	"title", "priority", "body", "formal_links", "contexts", "tags", "deferred", "scheduled", "scheduled_time",
	"deadline", "deadline_time", "recurrence", "recur_anchor", "lead", "parent_id", "placement", "state", "checklist",
}

var placementFields = []string{"parent_id", "before_id", "store_revision"}

// rejectFields is App::REJECT_FIELDS: the one member a reject body may carry.
var rejectFields = []string{"notes"}

func (s *Server) createTask(request *http.Request, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, createFields); err != nil {
		return response{}, err
	}
	if err := validateCreateBody(body, s.expandLink); err != nil {
		return response{}, err
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}

	command, err := s.createCommand(body)
	if err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.CreateTask(command, operation)
	parentID, _ := body.text("parent_id")
	if err := s.mutationFailure(outcome, mutationRefusal{ParentID: parentID}); err != nil {
		return response{}, err
	}
	if len(outcome.TouchedIDs) == 0 {
		return response{}, errorOf(503, "unavailable")
	}
	id := outcome.TouchedIDs[0]
	item, resources, revision, err := s.resourceAfter(outcome, id)
	if err != nil {
		return response{}, err
	}
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) { resources.writeTask(w, item) }, revision)
	return response{
		status: 201,
		headers: map[string]string{
			"location": "/api/v1/tasks/" + id,
			"etag":     etag(resources.revisionFor(item)),
		},
		body: w.Bytes(),
	}, nil
}

// createCommand maps a validated body onto the application's typed command.
func (s *Server) createCommand(body *jsonObject) (application.CreateCommand, error) {
	title, _ := body.text("title")
	priority := ""
	if body.has("priority") && !body.isNull("priority") {
		priority, _ = body.text("priority")
	}
	// Ruby's order, and it reaches the file: `Array(body["tags"]) +
	// Array(body["contexts"])`. The store preserves stored tag order, so
	// swapping these two writes different bytes for the same request.
	tags := []string{}
	if ordinary, ok := body.stringList("tags"); ok {
		tags = append(tags, ordinary...)
	}
	if contexts, ok := body.stringList("contexts"); ok {
		tags = append(tags, contexts...)
	}
	deferred := false
	if value, ok := body.boolean("deferred"); ok {
		deferred = value
	}
	// Absent leaves the shared default (accepted creates take the host
	// context, proposals do not); a boolean is an explicit choice either way.
	hostContext := application.HostContextDefault
	if value, ok := body.boolean("apply_host_context"); ok {
		hostContext = application.HostContextSkip
		if value {
			hostContext = application.HostContextApply
		}
	}
	command := application.CreateCommand{
		Title: title, Priority: priority, Tags: tags, Deferred: deferred,
		HostContext: hostContext,
	}
	if body.has("state") {
		command.State, _ = body.text("state")
	}
	if body.has("project") && !body.isNull("project") {
		command.Project, _ = body.text("project")
	}
	if body.has("parent_id") && !body.isNull("parent_id") {
		command.ParentID, _ = body.text("parent_id")
	}
	// The date, and then the COMPLETE value when the request named a time of day.
	// Ruby's `temporal_input` does exactly this — build the value, and resolve a
	// floating one against the reader's zone so an unresolvable wall time is a
	// client error rather than a stored one.
	for _, field := range []string{"scheduled", "deadline"} {
		if !body.has(field) || body.isNull(field) {
			continue
		}
		text, _ := body.text(field)
		if field == "scheduled" {
			command.Scheduled = text
		} else {
			command.Deadline = text
		}
		timeKey := field + "_time"
		if !body.has(timeKey) || body.isNull(timeKey) {
			continue
		}
		date, ok := temporal.ParseDate(text)
		if !ok {
			// validateCommonBody already refused an unparseable date, so this is
			// unreachable; refusing again rather than silently dropping the time
			// is the cheaper of the two ways to be wrong here.
			return application.CreateCommand{}, validationError(reason(field, "must be a real calendar date"))
		}
		value, err := s.createTemporalValue(body, field, date)
		if err != nil {
			return application.CreateCommand{}, err
		}
		if field == "scheduled" {
			command.ScheduledValue = &value
		} else {
			command.DeadlineValue = &value
		}
	}
	if body.has("recur_anchor") && !body.isNull("recur_anchor") {
		command.RecurAnchor, _ = body.text("recur_anchor")
	}
	if body.has("recurrence") && !body.isNull("recurrence") {
		canonical, err := normalizeRecurrence(body, false)
		if err != nil {
			return application.CreateCommand{}, err
		}
		command.Recurrence = canonical
	}
	if body.has("lead") && !body.isNull("lead") {
		canonical, err := normalizeLead(body, false)
		if err != nil {
			return application.CreateCommand{}, err
		}
		command.Lead = canonical
	}
	// `links` is the create spelling of PATCH's `formal_links`, and it is the
	// SAME parser and therefore the same refusals — an array of
	// `{url, label?}`, in order, deduplicated, capped. The name follows the
	// CLI's `--link` rather than the patch field because a create names what it
	// is adding; the value shape is identical, which is what parity requires.
	if body.has("links") && !body.isNull("links") {
		values, err := formalLinks(body.raw("links"), s.expandLink)
		if err != nil {
			return application.CreateCommand{}, validationError(reason("links", err.Error()))
		}
		command.Links = values
	}
	if body.has("checklist") && !body.isNull("checklist") {
		items, err := checklistInput(body.raw("checklist"))
		if err != nil {
			return application.CreateCommand{}, validationError(reason("checklist", err.Error()))
		}
		command.Checklist = items
	}
	if body.has("proposed_by") && !body.isNull("proposed_by") {
		proposer, err := proposerInput(body.raw("proposed_by"))
		if err != nil {
			return application.CreateCommand{}, err
		}
		command.ProposedBy = &proposer
	}
	if body.has("body") && !body.isNull("body") {
		if lines, ok := body.stringList("body"); ok {
			command.Notes = lines
		} else {
			text, _ := body.text("body")
			command.Body = text
		}
	}
	return command, nil
}

// proposerInput reads a create's `proposed_by: {name, kind?}`. A writer names
// only the members it knows; unknown ones are for a newer engine's records, not
// for requests, so they are refused rather than stored silently.
func proposerInput(raw json.RawMessage) (record.Proposer, error) {
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return record.Proposer{}, validationError(reason("proposed_by", "must be an object or null"))
	}
	for key := range object {
		if key != "name" && key != "kind" {
			return record.Proposer{}, validationError(reason("proposed_by", "has unknown member "+key))
		}
	}
	if kind, present := object["kind"]; present && kind == nil {
		delete(object, "kind")
	}
	if problems := record.ProposedByErrors(object); len(problems) > 0 {
		return record.Proposer{}, validationError(reason("proposed_by", problems[0]))
	}
	proposer := record.Proposer{Name: object["name"].(string)}
	if kind, ok := object["kind"].(string); ok {
		proposer.Kind = kind
	}
	return proposer, nil
}

// createTemporalValue builds the complete value behind a create's
// `{ local, timezone, fold }`, and is App#temporal_input for the create half.
//
// It is the twin of validate.go's `temporalInput`, which serves PATCH. The two
// are not one function because that one answers in `store.PatchValue`, whose
// temporal half has no accessor — a create needs the `temporal.Value` itself, to
// hand to the application command. `TestCreateAndPatchAgreeOnATimedValue` is
// what keeps the pair from drifting apart, because a one-line disagreement here
// would store a different instant depending on which verb a client used.
func (s *Server) createTemporalValue(body *jsonObject, field string, date temporal.Date) (temporal.Value, error) {
	timeKey := field + "_time"
	object, ok := body.object(timeKey)
	if !ok {
		return temporal.Value{}, validationError(reason(timeKey, "must be an object or null"))
	}
	local, _ := object.text("local")
	zone := ""
	if object.has("timezone") && !object.isNull("timezone") {
		zone, _ = object.text("timezone")
	}
	fold := 0
	if object.has("fold") {
		fold, _ = foldValue(object)
	}
	value, err := temporal.NewValue(date, local, zone, fold, true)
	if err != nil {
		return temporal.Value{}, validationError(reason(timeKey, err.Error()))
	}
	// A floating wall time names no zone of its own, so it is the READER's zone
	// that decides whether it exists at all.
	if value.Floating() {
		if _, err := value.Instant(s.options.TemporalContext()); err != nil {
			return temporal.Value{}, validationError(reason(timeKey, err.Error()))
		}
	}
	return value, nil
}

// -- PATCH --------------------------------------------------------------------

func (s *Server) updateTask(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	expected, wildcard, err := patchPrecondition(request)
	if err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, append(append([]string{}, patchFields...), deltaFields...)); err != nil {
		return response{}, err
	}
	if body.empty() {
		return response{}, validationError(reason("changes", "must contain at least one field"))
	}
	// `If-Match: *` reaches the store as NO precondition, which is sound only
	// because every member is a delta the store composes under its own lock.
	if wildcard && !deltaOnly(body) {
		return response{}, wildcardRefusal()
	}

	var placement bool
	outcome, err := s.options.App.PrepareUpdate(func(snapshot *store.Snapshot) (store.Changeset, error) {
		current, found := snapshot.LiveItem(id)
		if !found {
			return store.Changeset{}, errorWith(404, "not_found", "No live task with that id.").
				withDetails(pairDetails(detailPair{Key: "field", Value: "id"}, detailPair{Key: "id", Value: id}))
		}
		if err := validatePatchBody(body, current, s.expandLink); err != nil {
			return store.Changeset{}, err
		}
		if err := validatePatchDeltas(body); err != nil {
			return store.Changeset{}, err
		}
		changes, err := s.patchChanges(body, current)
		if err != nil {
			return store.Changeset{}, err
		}
		placement = placementOf(changes)
		context := s.options.TemporalContext()
		return store.Changeset{ID: id, Changes: changes, ExpectedRevision: expected, Today: context.LocalDate().ISO(), Context: context}, nil
	})
	if err != nil {
		return response{}, err
	}
	if err := s.mutationFailure(outcome, mutationRefusal{ID: id, SemanticInvalid: true, Placement: placement}); err != nil {
		return response{}, err
	}
	return s.taskWriteResponse(outcome, id)
}

func placementOf(changes []store.Change) bool {
	for _, change := range changes {
		if change.Field == store.FieldLocation {
			return true
		}
	}
	return false
}

// -- routes this build refuses ------------------------------------------------
//
// Each of these exists in the contract and in the Ruby server, and the Go store
// has no operation behind it. Answering 501 with the missing capability named is
// the only response that cannot mislead a client into believing a write landed.

// deleteTask is the undoable hard delete.
//
// A plain delete removes one leaf and answers 204: the request named the one
// task that is gone, so there is nothing further to say. `cascade=true` answers
// 200 with `{deleted: [...]}` — every task the subtree removed, root first, as
// it stood just before the write — because a client showing that subtree
// cannot otherwise learn which rows went, and that is the shape
// `tasks delete --json` reports. The refusals carry the counts instead.
//
// The If-Match is MANDATORY here and reaches the store as the precondition it
// guards the whole subtree with, so unlike the delegation routes there is no
// precondition this adapter would have to drop.
func (s *Server) deleteTask(request *http.Request, id, requestID string) (response, error) {
	if err := rejectBody(request, "DELETE requests"); err != nil {
		return response{}, err
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	params, err := queryParams(request, "cascade", "store_revision")
	if err != nil {
		return response{}, err
	}
	no := false
	cascade, err := booleanQuery(params, "cascade", &no)
	if err != nil {
		return response{}, err
	}
	pin := params.Get("store_revision")
	if params.Has("store_revision") && strings.TrimSpace(pin) == "" {
		return response{}, validationError(reason("store_revision", "must be a non-empty revision"))
	}
	// The readiness read doubles as the cascade's description of what it is
	// about to remove: once the write lands there is nothing left to render.
	// If-Match guards the parent, structure and lifecycle. A library pin
	// additionally protects descendant content such as body text.
	before, readErr := s.options.Read()
	if readErr != nil || !before.OK() {
		return response{}, readFailure(before, readErr)
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.DeleteTask(application.DeleteCommand{
		ID: id, Cascade: *cascade, ExpectedRevision: expected, ExpectedStoreRevision: pin,
	}, operation)
	if err := s.mutationFailure(outcome, mutationRefusal{ID: id, SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	if !*cascade {
		return response{status: 204}, nil
	}
	return deletedResponse(before, outcome), nil
}

// deletedResponse is the cascade's 200: the removed tasks, in the store's
// removal order (the root, then its subtree in file order), each rendered from
// the pre-delete read. The ids come from the store's own report of what it
// removed rather than from that read, so the list can never name a task the
// write did not take; in the one interleaving where the read predates a change
// the client's If-Match already reflected, an id the read never saw is left out
// rather than invented.
func deletedResponse(before CheckedRead, outcome application.Outcome) response {
	resources := newResourceContext(before.Queries)
	removed := outcome.TouchedIDs
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.Key("deleted")
		w.BeginArray()
		for _, id := range removed {
			if item, found := findInSource(before.Queries, id, store.SourceLive); found {
				resources.writeTask(w, item)
			}
		}
		w.EndArray()
		w.EndObject()
	}, outcome.StoreRevision)
	return response{status: 200, body: w.Bytes()}
}

// decideProposal accepts or declines one proposal.
//
// Approve takes no body; reject may carry withdrawal notes, which are the CLI's
// repeatable `--note` and are appended to the body in the SAME write. Both carry
// the domain's own sentence on a refusal — "task is TODO; only proposals can be
// approved" is the only useful thing to say, and the generic "one or more fields
// are invalid" would hide it.
func (s *Server) decideProposal(request *http.Request, id, action, requestID string) (response, error) {
	var notes []string
	var delegation *application.DelegationIntent
	switch action {
	case "reject":
		parsed, err := rejectNotes(request)
		if err != nil {
			return response{}, err
		}
		notes = parsed
	case "approve":
		// Approve may carry `{"delegate": {…}}`, the body the delegate route
		// takes, which approves AND delegates in one write and one undo step.
		parsed, err := approveDelegation(request)
		if err != nil {
			return response{}, err
		}
		delegation = parsed
	default:
		if err := rejectBody(request, "Task proposal action requests"); err != nil {
			return response{}, err
		}
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	// `complete=true` belongs to approve alone: it accepts the proposal AND
	// completes the accepted task in the same write, which is the CLI's
	// `approve --done` and the TUI's `c` on a proposal.
	//
	// The precondition is read FIRST, as every other write route does, so a
	// request that is missing `If-Match` gets the same 428 whatever else is
	// wrong with it.
	var allowed []string
	if action == "approve" {
		allowed = append(allowed, "complete")
	}
	params, err := queryParams(request, allowed...)
	if err != nil {
		return response{}, err
	}
	no := false
	complete, err := booleanQuery(params, "complete", &no)
	if err != nil {
		return response{}, err
	}
	if *complete && delegation != nil {
		return response{}, validationError(reason("delegate",
			"cannot be combined with complete=true: a completed task cannot be delegated"))
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	// `unreject` is the restore verb, not a third decision: it takes no notes and
	// goes through its own application seam, which refuses anything that is not a
	// live declined proposal.
	outcome := application.Outcome{}
	if action == "unreject" {
		outcome = s.options.App.UnrejectTask(id, expected, operation)
	} else if *complete {
		outcome = s.options.App.ApproveAndCompleteTask(id, expected, operation)
	} else {
		outcome = s.options.App.DecideProposal(application.ProposalDecision{
			ID: id, Action: application.ProposalAction(action),
			ExpectedRevision: expected, Notes: notes, Delegate: delegation,
		}, operation)
	}
	if err := s.mutationFailure(outcome, mutationRefusal{ID: id, SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	// `complete=true` cascades DONE over accepted open descendants, which
	// `meta.effects` reports like any other completion.
	return s.taskWriteResponse(outcome, id)
}

// approveDelegation reads an approve body: absent keeps the historical
// no-body contract, and a present one may carry only `delegate`.
func approveDelegation(request *http.Request) (*application.DelegationIntent, error) {
	body, err := optionalBody(request)
	if err != nil {
		return nil, err
	}
	if body == nil {
		return nil, nil
	}
	if err := rejectUnknownFields(body, []string{"delegate"}); err != nil {
		return nil, err
	}
	return delegationMember(body)
}

// delegationMember reads the `delegate` member an approval carries, on the
// single route and on a batch of decisions alike. It is the delegate route's
// own body, read by the delegate route's own parser, so the two cannot accept
// different shapes. Absent and null are "no delegation".
func delegationMember(body *jsonObject) (*application.DelegationIntent, error) {
	if !body.has("delegate") || body.isNull("delegate") {
		return nil, nil
	}
	nested, ok := body.object("delegate")
	if !ok {
		return nil, validationError(reason("delegate", "must be an object like the delegate route's body"))
	}
	if err := rejectUnknownFields(nested, delegateFields); err != nil {
		return nil, err
	}
	command := application.DelegationCommand{}
	if err := delegateCommandFrom(nested, &command); err != nil {
		return nil, err
	}
	intent := &application.DelegationIntent{
		Kind: command.Kind, Mode: command.Mode, Assignee: command.Assignee,
		Agent: command.AgentName, KeepState: command.KeepState,
	}
	if command.SetNote {
		intent.Note = command.Note
	}
	return intent, nil
}

// rejectNotes is App#optional_reject_notes!: an absent body keeps the historical
// no-body contract, and a present one may supply only `notes`, as one string or
// an ordered list of them. An empty list is the same as none.
func rejectNotes(request *http.Request) ([]string, error) {
	body, err := optionalBody(request)
	if err != nil {
		return nil, err
	}
	if body == nil {
		return nil, nil
	}
	if err := rejectUnknownFields(body, rejectFields); err != nil {
		return nil, err
	}
	return notesMember(body)
}

// notesMember reads the `notes` member a reject carries — on the single route
// and on a batch of decisions alike — as one string or an ordered list of
// them. Absent, null and an empty list are all "no notes".
func notesMember(body *jsonObject) ([]string, error) {
	if !body.has("notes") || body.isNull("notes") {
		return nil, nil
	}
	if text, isText := body.text("notes"); isText {
		return []string{text}, nil
	}
	notes, isList := body.stringList("notes")
	if !isList {
		return nil, validationError(reason("notes", "must be text or an ordered list of text"))
	}
	if len(notes) == 0 {
		return nil, nil
	}
	return notes, nil
}

// The delegation write routes.
//
// These used to answer 501, and the reason was real: the HTTP contract makes
// If-Match MANDATORY on a delegation, the store did not compare a revision
// inside its delegation transaction, and dropping a precondition a client set
// is worse than refusing. The store now compares it under the same lock the
// write runs in, so the precondition is honoured rather than approximated and
// these routes do the work.
//
// Field vocabularies are declared per verb so an unknown member is refused by
// name. A body that names `mode` where the caller meant `assignee` is a bug the
// client wants told about, not one the server should quietly drop.

var (
	delegateFields       = []string{"kind", "mode", "assignee", "note", "keep_state", "agent"}
	claimFields          = []string{"worker"}
	releaseFields        = []string{"worker", "force", "note"}
	workRefFields        = []string{"work_ref", "worker"}
	delegationNoteFields = []string{"note"}
	sendBackFields       = []string{"note"}
	progressFields       = []string{"text", "worker", "claimed_at"}
	resultFields         = []string{"summary", "work_ref", "worker", "claimed_at"}
)

func (s *Server) delegationAction(request *http.Request, id, action, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	var body *jsonObject
	if action == "undelegate" {
		// Undelegate takes no input at all: the marker is cleared whatever it
		// said. A body would have to be either ignored or invented meaning for.
		if err := rejectBody(request, "Undelegate requests"); err != nil {
			return response{}, err
		}
		body = &jsonObject{values: map[string]json.RawMessage{}}
	} else {
		parsed, err := jsonBody(request)
		if err != nil {
			return response{}, err
		}
		body = parsed
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}

	command := application.DelegationCommand{ID: id, ExpectedRevision: expected}
	switch action {
	case "delegate":
		if err := rejectUnknownFields(body, delegateFields); err != nil {
			return response{}, err
		}
		if err := s.delegateCommand(body, &command); err != nil {
			return response{}, err
		}
	case "claim":
		if err := rejectUnknownFields(body, claimFields); err != nil {
			return response{}, err
		}
		worker, ok := body.text("worker")
		if !ok || strings.TrimSpace(worker) == "" {
			return response{}, validationError(reason("worker", "must be a worker id"))
		}
		command.Worker = worker
	case "release":
		if err := rejectUnknownFields(body, releaseFields); err != nil {
			return response{}, err
		}
		if body.has("worker") {
			worker, ok := body.text("worker")
			if !ok {
				return response{}, validationError(reason("worker", "must be text"))
			}
			command.Worker = worker
		}
		if body.has("force") {
			force, ok := body.boolean("force")
			if !ok {
				return response{}, validationError(reason("force", "must be true or false"))
			}
			command.Force = force
		}
		// On a release the note is the BLOCKER line appended to the task body,
		// not the marker's briefing — the same field name carrying the same
		// user-typed text, in the meaning this verb gives it.
		if body.has("note") && !body.isNull("note") {
			note, ok := body.text("note")
			if !ok {
				return response{}, validationError(reason("note", "must be text"))
			}
			command.Note = note
		}
	case "send_back":
		if err := rejectUnknownFields(body, sendBackFields); err != nil {
			return response{}, err
		}
		note, ok := body.text("note")
		if !ok {
			return response{}, validationError(reason("note", "must be text"))
		}
		command.Note = note
	}

	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	var outcome application.Outcome
	switch action {
	case "delegate":
		outcome = s.options.App.DelegateTask(command, operation)
	case "undelegate":
		outcome = s.options.App.UndelegateTask(command, operation)
	case "claim":
		outcome = s.options.App.ClaimTask(command, operation)
	case "release":
		outcome = s.options.App.ReleaseTask(command, operation)
	case "send_back":
		outcome = s.options.App.SendBack(command, operation)
	}
	return s.delegationResponse(outcome, id)
}

// delegateCommand maps a delegate body onto the typed command.
//
// `kind` is inferred rather than demanded when the body is unambiguous: a body
// with an assignee is a human delegation and one with only a mode is an agent
// delegation, which is the same inference the CLI's `--to` makes. An explicit
// kind still wins, so a client that states it is never second-guessed.
func (s *Server) delegateCommand(body *jsonObject, command *application.DelegationCommand) error {
	return delegateCommandFrom(body, command)
}

// delegateCommandFrom is delegateCommand without the server, so an approval's
// `delegate` member is read by exactly the same rules.
func delegateCommandFrom(body *jsonObject, command *application.DelegationCommand) error {
	if body.has("kind") {
		kind, ok := body.text("kind")
		if !ok {
			return validationError(reason("kind", "must be text"))
		}
		command.Kind = kind
	}
	if body.has("assignee") && !body.isNull("assignee") {
		assignee, ok := body.text("assignee")
		if !ok {
			return validationError(reason("assignee", "must be an email address"))
		}
		command.Assignee = assignee
	}
	if body.has("mode") && !body.isNull("mode") {
		mode, ok := body.text("mode")
		if !ok {
			return validationError(reason("mode", "must be text"))
		}
		command.Mode = mode
	}
	if command.Kind == "" {
		command.Kind = "agent"
		if command.Assignee != "" {
			command.Kind = "human"
		}
	}
	if body.has("keep_state") {
		keep, ok := body.boolean("keep_state")
		if !ok {
			return validationError(reason("keep_state", "must be true or false"))
		}
		command.KeepState = keep
	}
	// `agent` follows the note's three cases: absent leaves an existing
	// reservation alone, null (or "any", "none", "off", "pool") clears it back
	// to the pool, and a name reserves the task for that agent.
	if body.has("agent") {
		command.SetAgent = true
		if !body.isNull("agent") {
			agent, ok := body.text("agent")
			if !ok {
				return validationError(reason("agent", "must be an agent name or null"))
			}
			command.AgentName = agent
		}
	}
	return noteFromBody(body, command)
}

// noteFromBody reads the STORED briefing, distinguishing three cases a single
// string cannot: absent means leave the existing note alone, null or empty
// means clear it, and text means write it. That distinction is why a delegate
// that only changes the mode cannot silently erase a briefing.
func noteFromBody(body *jsonObject, command *application.DelegationCommand) error {
	if !body.has("note") {
		return nil
	}
	command.SetNote = true
	if body.isNull("note") {
		return nil
	}
	note, ok := body.text("note")
	if !ok {
		return validationError(reason("note", "must be text or null"))
	}
	command.Note = note
	return nil
}

// putWorkRef records where the work lives, or clears it.
func (s *Server) putWorkRef(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, workRefFields); err != nil {
		return response{}, err
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	command := application.DelegationCommand{ID: id, ExpectedRevision: expected}
	if body.has("work_ref") && !body.isNull("work_ref") {
		reference, ok := body.text("work_ref")
		if !ok {
			return response{}, validationError(reason("work_ref", "must be text or null"))
		}
		command.WorkRef = reference
	}
	// A worker writing the reference must prove its claim still stands; an
	// absent worker means the owner, which is always permitted on a delegation.
	if body.has("worker") && !body.isNull("worker") {
		worker, ok := body.text("worker")
		if !ok {
			return response{}, validationError(reason("worker", "must be a worker id"))
		}
		command.Worker = worker
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	return s.delegationResponse(s.options.App.SetWorkRef(command, operation), id)
}

// putHandover is what the worker holding a task says about it: the line it is
// on, or its result.
//
// Both accept `If-Match: *`. The matching claim is the precondition, checked
// under the write lock, and a worker that had to re-read the task before every
// line would race its owner's edits for no gain.
func (s *Server) putHandover(request *http.Request, id, member, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	name, fields := "text", progressFields
	if member == "result" {
		name, fields = "summary", resultFields
	}
	if err := rejectUnknownFields(body, fields); err != nil {
		return response{}, err
	}
	expected, _, err := patchPrecondition(request)
	if err != nil {
		return response{}, err
	}
	command := application.DelegationCommand{ID: id, ExpectedRevision: expected}
	text, ok := body.text(name)
	if !ok {
		return response{}, validationError(reason(name, "must be text"))
	}
	command.Note = text
	worker, ok := body.text("worker")
	if !ok || strings.TrimSpace(worker) == "" {
		return response{}, validationError(reason("worker", "must be a worker id"))
	}
	command.Worker = worker
	claimedAt, ok := body.text("claimed_at")
	if !ok || !record.DelegationTimestamp(claimedAt) {
		return response{}, validationError(reason("claimed_at", "must be the delegation.at your claim returned"))
	}
	command.ClaimedAt = claimedAt
	if body.has("work_ref") && !body.isNull("work_ref") {
		reference, ok := body.text("work_ref")
		if !ok {
			return response{}, validationError(reason("work_ref", "must be text or null"))
		}
		command.WorkRef = reference
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	if member == "result" {
		return s.delegationResponse(s.options.App.SubmitResult(command, operation), id)
	}
	return s.delegationResponse(s.options.App.ReportProgress(command, operation), id)
}

// putDelegationNote rewrites the receiver-facing briefing on a delegation that
// already exists. It is the note's own route for the same reason work_ref has
// one: /delegate is a REPLACEMENT verb — it rebuilds the whole marker from the
// body it was given — so folding a briefing correction into it would re-state
// an intent that has not changed, and would drop the work reference outright
// on any body that named the other kind.
//
// This route restamps `at` on a delegated or ready marker exactly as /delegate
// would, and for Packet C's reason: there `at` is when the owner last stated
// their intent, a briefing IS that intent, and the multi-device merge resolves
// competing intent by later `at`. What it avoids is not the restamp but the
// replacement. On a CLAIMED marker it leaves `at` alone, because there the
// stamp is claim time and the merge ranks two claims by the earlier one.
func (s *Server) putDelegationNote(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, delegationNoteFields); err != nil {
		return response{}, err
	}
	expected, err := ifMatch(request)
	if err != nil {
		return response{}, err
	}
	if !body.has("note") {
		return response{}, validationError(reason("note", "must be text or null"))
	}
	command := application.DelegationCommand{ID: id, ExpectedRevision: expected}
	if err := noteFromBody(body, &command); err != nil {
		return response{}, err
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	return s.delegationResponse(s.options.App.SetDelegationNote(command, operation), id)
}

// delegationResponse is the one success and refusal shape all nine delegation
// routes share: the whole canonical task plus its ETag, so a worker that
// claimed a task reads the authority it is working under without a second
// round trip.
func (s *Server) delegationResponse(outcome application.Outcome, id string) (response, error) {
	if err := s.mutationFailure(outcome, mutationRefusal{
		ID: id, SemanticInvalid: true, Delegation: outcome.Delegation,
	}); err != nil {
		return response{}, err
	}
	return s.taskWriteResponse(outcome, id)
}

// notImplemented is the honest refusal: 501, the operation, and the reason.
func notImplemented(operation, why string) error {
	return errorWith(501, "not_implemented",
		"This build cannot "+operation+" — "+why+".")
}

// -- project writes -----------------------------------------------------------
//
// Projects and areas are rolled-up SECTIONS, so three things about this group
// differ from the task writes above, and all three come straight from Ruby.
//
// First, project resources have no per-section revision. Clients can
// supply the revision of both files to guard the entire subtree. The store
// compares it again under the exclusive lock immediately before mutation.
//
// Second, rename, complete and archive PRE-VALIDATE the id through the project
// read model before writing. The store's section operations are mechanical —
// `RenameSection` retitles any section it can find, `CompleteProject` closes any
// section's descendants — so without the pre-read, a PATCH aimed at Inbox or at
// the "Projects" root would retitle it and then answer 404 about the write it
// had just performed.
//
// Third, a successful complete or rename may leave the section OUTSIDE the read
// model: a completed area holds no open work and drops out, and an area retitled
// "Inbox" is excluded by name. The write committed, so a post-write 404 would be
// a lie about durable state. Those two cases synthesize the response from the
// pre-read with the post-state applied.

// projectFields is the one-member body the create and rename routes accept.
var projectFields = []string{"title"}

func staleProjectRevision() error {
	return errorWith(412, "stale_revision", "The task list changed. Review the project before trying again.")
}

// Check the optional pin before resolving the project or testing for open
// work. A stale preview can refer to a section that no longer exists.
func (s *Server) projectOperation(request *http.Request, requestID string) (*application.OperationContext, error) {
	read, err := s.options.Read()
	if err != nil || !read.OK() {
		return nil, readFailure(read, err)
	}
	headers := request.Header.Values("If-Match")
	if len(headers) == 0 {
		return s.operationContext(requestID)
	}
	if len(headers) == 1 && strings.TrimSpace(headers[0]) == ifMatchAny {
		return nil, errorWith(428, "missing_precondition", "Use a store revision to guard a project write. A wildcard cannot protect the project contents.")
	}
	match := etagPattern.FindStringSubmatch(headers[0])
	if len(headers) != 1 || match == nil {
		return nil, errorWith(422, "validation_failed", "If-Match must contain one quoted store revision.")
	}
	if match[1] != read.Revision && !s.options.App.StoreRevisionHolds(match[1]) {
		return nil, staleProjectRevision()
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return nil, err
	}
	return operation.WithProjectRevision(match[1]), nil
}

// createProject creates a new empty project section under the top-level
// "Projects" root, which the domain bootstraps when it is absent.
//
// A blank or missing title is 422 at the adapter; a duplicate title (an existing
// project or area) is the domain's `invalid`, mapped to 422 below. The 201 body
// is the new project re-read from the committed store, which is also what makes
// its counts real rather than assumed.
func (s *Server) createProject(request *http.Request, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	kind := "project"
	if body.has("kind") {
		value, isText := body.text("kind")
		if !isText || (value != "project" && value != "area") {
			return response{}, validationError(reason("kind", "must be project or area"))
		}
		kind = value
	}
	title, err := projectTitleFrom(body, createProjectFields)
	if err != nil {
		return response{}, err
	}
	areaID := ""
	if body.has("area_id") && !body.isNull("area_id") {
		text, isText := body.text("area_id")
		if !isText {
			return response{}, validationError(reason("area_id", "must be an area id or null"))
		}
		if areaID, err = validTaskID(text); err != nil {
			return response{}, validationError(reason("area_id", "must be an area id or null"))
		}
		if kind == "area" {
			return response{}, validationError(reason("area_id", "an area is top-level; area_id is for a project"))
		}
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	var outcome application.Outcome
	switch {
	case areaID != "":
		outcome = s.options.App.CreateProjectInArea(title, areaID, operation)
	case kind == "area":
		outcome = s.options.App.CreateArea(title, operation)
	default:
		outcome = s.options.App.CreateProject(title, operation)
	}
	if err := s.projectMutationFailure(outcome, ""); err != nil {
		return response{}, err
	}
	id := outcome.Summary.CreatedID
	if id == "" {
		// Ruby's `result.summary.fetch(:created_id)` raises here and its rescue
		// turns that into a 503. A create that reported OK and named no id is a
		// store defect either way; answering 201 without a resource is worse.
		return response{}, errorOf(503, "unavailable")
	}
	view, revision, found := s.projectFromOutcome(outcome, id)
	if !found {
		read := s.options.App.ProjectResult(id, operation)
		if !read.OK() {
			return response{}, projectReadFailure(read.Status, firstReadMessage(read.Errors))
		}
		view, revision = read.Data, read.StoreRevision
	}
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) { writeProject(w, view) }, revision)
	return response{
		status: 201,
		headers: map[string]string{
			"location": "/api/v1/projects/" + id,
			"etag":     etag(revision),
		},
		body: w.Bytes(),
	}, nil
}

// projectFromOutcome reads a section from the snapshot the write itself
// produced, so the response and its revision can't describe a later writer's
// state (an undo pinned to that revision would revert their change).
func (s *Server) projectFromOutcome(outcome application.Outcome, id string) (taskquery.ProjectView, string, bool) {
	if outcome.ReadSnapshot == nil || outcome.StoreRevision == "" {
		return taskquery.ProjectView{}, "", false
	}
	queries := taskquery.New(outcome.ReadSnapshot, s.options.TemporalContext(), s.options.QueryOptions...)
	view, found := queries.ProjectView(id)
	if !found {
		view, found = queries.SectionView(id)
	}
	return view, outcome.StoreRevision, found
}

// renameProject replaces a project or area section's title.
func (s *Server) renameProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	title, err := projectTitle(body)
	if err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	before, err := s.sectionTarget(id, "rename", operation)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.RenameProject(id, title, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	// The domain trims the stored title, so the synthesized fallback has to name
	// the trimmed one — otherwise the out-of-scope response would report a title
	// no store holds.
	renamed := strings.TrimSpace(title)
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView {
		return renamedProjectView(before, renamed)
	})
}

// noteProject replaces a project or area's note: {"body": "text"}, where an
// empty string or null removes it.
func (s *Server) noteProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, []string{"body"}); err != nil {
		return response{}, err
	}
	if !body.has("body") {
		return response{}, validationError(reason("body", "is required"))
	}
	note := ""
	if !body.isNull("body") {
		text, isText := body.text("body")
		if !isText {
			return response{}, validationError(reason("body", "must be text or null"))
		}
		note = text
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	before, err := s.sectionTarget(id, "note", operation)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.SetProjectNote(id, note, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	// The stored note is trimmed at its ends, as the store writes it.
	stored := strings.TrimSpace(note)
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView {
		before.Body, before.HasBody = stored, stored != ""
		return before
	})
}

// completeProject closes every open descendant task of the project.
func (s *Server) completeProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if err := rejectBody(request, "Project action requests"); err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	before, err := s.sectionTarget(id, "complete", operation)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.CompleteProject(id, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView {
		return completedProjectView(before, outcome)
	})
}

// dropProject cancels every open descendant task of the project.
func (s *Server) dropProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if err := rejectBody(request, "Project action requests"); err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	before, err := s.sectionTarget(id, "drop", operation)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.DropProject(id, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView {
		return droppedProjectView(before, outcome)
	})
}

// reopenProject clears the lifecycle stamps from the project.
func (s *Server) reopenProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if err := rejectBody(request, "Project action requests"); err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	before, err := s.sectionTarget(id, "reopen", operation)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.ReopenProject(id, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView {
		return reopenedProjectView(before)
	})
}

// archiveProject sweeps the project's whole subtree into the archive.
//
// The refusal is the CLI's: a sweep that would carry live open work needs an
// explicit force. Deferred and held tasks are open work too, so a parked project
// refuses as well — parity with complete's cascade, which closes them. The store
// sweep itself is mechanical, so this policy lives in the adapter, exactly as it
// does in Ruby.
func (s *Server) archiveProject(request *http.Request, id, requestID string) (response, error) {
	params, err := queryParams(request, "force")
	if err != nil {
		return response{}, err
	}
	no := false
	force, err := booleanQuery(params, "force", &no)
	if err != nil {
		return response{}, err
	}
	if err := rejectBody(request, "Project action requests"); err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	view, err := s.sectionTarget(id, "archive", operation)
	if err != nil {
		return response{}, err
	}
	if refusal := s.options.App.ArchiveBlocked(id, operation); refusal != "" {
		return response{}, errorWith(409, "conflict", refusal).withDetails(pairDetails(
			detailPair{Key: "id", Value: id},
			detailPair{Key: "kind", Value: view.Kind},
		))
	}
	openCount, heldCount := view.OpenCount, view.HeldCount
	if openCount+heldCount > 0 && !*force {
		return response{}, errorWith(409, "conflict",
			"The project still has open tasks; retry with force=true to archive them.").
			withDetails(pairDetails(
				detailPair{Key: "open_count", Value: openCount},
				detailPair{Key: "held_count", Value: heldCount},
			))
	}
	outcome := s.options.App.ArchiveProject(id, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	// The project resource is gone after this, so the answer is a small archive
	// summary tagged with the store's revision AFTER the sweep. Ruby reads the
	// status without gating on it, and so does this: the write already landed,
	// and refusing to describe it because a follow-up read failed would lose the
	// moved ids the client needs.
	status := s.options.App.ReadStatusResult(operation)
	archived := len(outcome.TouchedIDs)
	if outcome.Project != nil {
		archived = outcome.Project.Archived
	}
	moved := outcome.TouchedIDs
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.KeyStr("id", id)
		w.KeyInt("archived", archived)
		w.Key("moved_ids")
		w.Strings(moved)
		w.EndObject()
	}, status.StoreRevision)
	return response{
		status:  200,
		headers: map[string]string{"etag": etag(status.StoreRevision)},
		body:    w.Bytes(),
	}, nil
}

// projectTitle is the shared body validation of create and rename: exactly one
// member, present, a string, and not blank.
func projectTitle(body *jsonObject) (string, error) {
	return projectTitleFrom(body, projectFields)
}

// createProjectFields adds the kind a new section is: a project under the
// Projects heading, or a top-level area; and area_id, an open area a new
// project is created inside.
var createProjectFields = []string{"title", "kind", "area_id"}

func projectTitleFrom(body *jsonObject, fields []string) (string, error) {
	if err := rejectUnknownFields(body, fields); err != nil {
		return "", err
	}
	if !body.has("title") {
		return "", validationError(reason("title", "is required"))
	}
	title, isText := body.text("title")
	if !isText || strings.TrimSpace(title) == "" {
		return "", validationError(reason("title", "must be non-empty text"))
	}
	return title, nil
}

// projectAfterMutation shapes a successful complete or rename.
//
// The post-mutation re-read is preferred: a project stays in the read model, so
// its refreshed counts come from a coherent checked snapshot. When the section no
// longer surfaces there the write has ALREADY committed, so the synthesized
// pre-read stands in rather than a 404 that would misdescribe the store.
func (s *Server) projectAfterMutation(id string, operation *application.OperationContext,
	synthesize func() taskquery.ProjectView) (response, error) {
	read := s.options.App.SectionTargetResult(id, operation)
	if read.OK() {
		return projectResponse(read.Data.View, read.StoreRevision), nil
	}
	status := s.options.App.ReadStatusResult(operation)
	if !status.OK() {
		return response{}, projectReadFailure(status.Status, firstReadMessage(status.Errors))
	}
	return projectResponse(synthesize(), status.StoreRevision), nil
}

// sectionTarget resolves the section a project route acts on and applies the
// shared refusal for that action.
//
// The routes are named for projects, but they act on any live section the
// Outline shows — the same set the TUI's section rows act on — so a nested
// sub-section or an area with no open work is no longer a 404 over HTTP while
// the terminal can rename it. The Inbox and the Projects heading resolve and
// are then refused by taskquery.SectionActionRefusal, which is a conflict with
// what the section is for rather than a missing id.
func (s *Server) sectionTarget(id, action string, operation *application.OperationContext) (taskquery.ProjectView, error) {
	target := s.options.App.SectionTargetResult(id, operation)
	if !target.OK() {
		return taskquery.ProjectView{}, projectReadFailure(target.Status, firstReadMessage(target.Errors))
	}
	if refusal := target.Data.Refusal(action); refusal != "" {
		return taskquery.ProjectView{}, errorWith(409, "conflict", refusal).withDetails(pairDetails(
			detailPair{Key: "id", Value: id},
			detailPair{Key: "kind", Value: target.Data.Role},
		))
	}
	return target.Data.View, nil
}

func projectResponse(view taskquery.ProjectView, revision string) response {
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) { writeProject(w, view) }, revision)
	return response{
		status:  200,
		headers: map[string]string{"etag": etag(revision)},
		body:    w.Bytes(),
	}
}

// completedProjectView is the pre-read project as it stands after a completing
// cascade: every open task, deferred included, is closed, so the rollups are zero.
// A closed project is never stuck; an area with no NEXT still reads stuck.
func completedProjectView(view taskquery.ProjectView, outcome application.Outcome) taskquery.ProjectView {
	state := "DONE"
	closed := ""
	if outcome.Project != nil && outcome.Project.ClosedAt != "" {
		closed = outcome.Project.ClosedAt
	}
	if outcome.Project != nil && outcome.Project.State != "" {
		state = outcome.Project.State
	}
	stuck := view.Kind != "project"
	if view.Kind == "project" {
		stuck = false
	}
	return taskquery.ProjectView{
		ID: view.ID, Title: view.Title,
		ParentID: view.ParentID, HasParentID: view.HasParentID,
		Kind: view.Kind, Line: view.Line,
		OpenCount: 0, NextCount: 0, Stuck: stuck, HeldCount: 0,
		Body: view.Body, HasBody: view.HasBody, TaskIDs: []string{},
		State: state, Closed: closed, HasClosed: closed != "",
	}
}

func droppedProjectView(view taskquery.ProjectView, outcome application.Outcome) taskquery.ProjectView {
	state := "CANCELLED"
	closed := ""
	if outcome.Project != nil && outcome.Project.ClosedAt != "" {
		closed = outcome.Project.ClosedAt
	}
	if outcome.Project != nil && outcome.Project.State != "" {
		state = outcome.Project.State
	}
	stuck := view.Kind != "project"
	if view.Kind == "project" {
		stuck = false
	}
	return taskquery.ProjectView{
		ID: view.ID, Title: view.Title,
		ParentID: view.ParentID, HasParentID: view.HasParentID,
		Kind: view.Kind, Line: view.Line,
		OpenCount: 0, NextCount: 0, Stuck: stuck, HeldCount: 0,
		Body: view.Body, HasBody: view.HasBody, TaskIDs: []string{},
		State: state, Closed: closed, HasClosed: closed != "",
	}
}

func reopenedProjectView(view taskquery.ProjectView) taskquery.ProjectView {
	view.State = ""
	view.Closed = ""
	view.HasClosed = false
	return view
}

// renamedProjectView is the pre-read project with only its title replaced: a
// retitle moves no task, so every rollup — including the timed `next_time` and
// `next_at` pair — is the one the pre-read observed.
func renamedProjectView(view taskquery.ProjectView, title string) taskquery.ProjectView {
	renamed := view
	renamed.Title = title
	return renamed
}

// projectMutationFailure is App#project_mutation_failure!: the shared outcome
// vocabulary mapped onto HTTP for the section operations.
//
// It is deliberately not mutationFailure: a project refusal names no parent id,
// carries no placement, uses a store revision if supplied, and says "project"
// rather than "task" in its 404.
func (s *Server) projectMutationFailure(outcome application.Outcome, id string) error {
	if outcome.OK() {
		return nil
	}
	// A capability this build does not have is a 501 whatever status the
	// application dressed it in, for the reason mutationFailure states.
	if capabilityRefusal(outcome) {
		return errorWith(501, "not_implemented", outcome.FirstError())
	}
	// Ruby's create passes no id, so its refusal details carry an explicit null.
	var subject any
	if id != "" {
		subject = id
	}
	switch outcome.Status {
	case store.MutationStale:
		return staleProjectRevision()
	case store.MutationNotFound:
		return errorWith(404, "not_found", "No project with that id.").
			withDetails(pairDetails(detailPair{Key: "id", Value: subject}))
	case store.MutationInvalid:
		if len(outcome.FieldErrors) == 0 {
			return errorOf(422, "validation_failed")
		}
		return errorOf(422, "validation_failed").withDetails(fieldDetails(sortedFieldErrors(outcome.FieldErrors)))
	case store.MutationConflict:
		text := outcome.FirstError()
		if text == "" {
			text = message("conflict")
		}
		return errorWith(409, "conflict", text).
			withDetails(pairDetails(detailPair{Key: "id", Value: subject}))
	case store.MutationUnsupportedSchema:
		return errorOf(503, "unsupported_schema_version").
			withDetails(pairDetails(detailPair{Key: "supported_version", Value: schemaVersion}))
	case store.MutationStoreInvalid:
		return errorOf(503, "store_invalid")
	}
	return unavailableError(outcome.FirstError())
}

// sortedFieldErrors orders a refusal's per-field reasons by field name.
//
// Ruby's Hash preserves insertion order and a Go map has none, so an unsorted
// walk would emit the members of a multi-field refusal in a DIFFERENT order on
// every run — the same defect that once randomized `check`'s rows. Sorting is
// stable and agrees with Ruby wherever a refusal names one field, which is every
// project refusal today.
func sortedFieldErrors(fields map[string][]string) []fieldError {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	errors := make([]fieldError, 0, len(names))
	for _, name := range names {
		errors = append(errors, fieldError{Field: name, Reasons: fields[name]})
	}
	return errors
}

// projectReadFailure is App#read_failure! over the application's read
// vocabulary. The project writes pre-read through Application rather than
// through the api.Reader seam, so they need the same mapping over the other
// status type — including the 404 that says "task", because a pre-read refusal
// is a READ refusal and Ruby answers it with the shared not_found sentence.
func projectReadFailure(status application.ReadStatus, message string) error {
	switch status {
	case application.ReadNotFound:
		return errorWith(404, "not_found", "No project with that id.")
	case application.ReadUnsupportedSchema:
		return errorOf(503, "unsupported_schema_version").
			withDetails(pairDetails(detailPair{Key: "supported_version", Value: schemaVersion}))
	case application.ReadStoreInvalid:
		return errorOf(503, "store_invalid")
	}
	return unavailableError(message)
}

func firstReadMessage(errors []store.Entry) string {
	if len(errors) == 0 {
		return ""
	}
	return errors[0].Message
}

// -- shared write plumbing ----------------------------------------------------

func (s *Server) operationContext(requestID string) (*application.OperationContext, error) {
	context, err := application.NewOperationContext(requestID, application.SourceAPI, "")
	if err != nil {
		return nil, errorOf(503, "unavailable")
	}
	return context.WithTemporalContext(s.options.TemporalContext()), nil
}

// ensureStoreReady is App#ensure_store_ready!: a multi-step write asks the
// store's health BEFORE it starts, so an unreadable schema is refused with the
// diagnostic that names it rather than by whichever step happens to fail first.
func (s *Server) ensureStoreReady() error {
	ready := s.options.Ready
	if ready == nil {
		ready = s.options.Read
	}
	read, err := ready()
	if err != nil || !read.OK() {
		return readFailure(read, err)
	}
	return nil
}

// resourceAfter builds the canonical post-write resource from the snapshot the
// write ITSELF produced, so the response cannot show a neighbouring writer's
// later state and its ETag is the revision this request created.
func (s *Server) resourceAfter(outcome application.Outcome, id string) (store.Item, *resourceContext, string, error) {
	if outcome.ReadSnapshot != nil {
		outcome.ReadSnapshot = outcome.ReadSnapshot.LiveTaskContext(id)
	}
	queries, revision, err := s.queriesAfter(outcome)
	if err != nil {
		return store.Item{}, nil, "", err
	}
	item, found := findInSource(queries, id, store.SourceLive)
	if !found {
		return store.Item{}, nil, "", errorOf(404, "not_found")
	}
	return item, newResourceContext(queries), revision, nil
}

// queriesAfter is the read model a write response is rendered from, and the
// store revision that goes with it: the snapshot the write produced where
// there is one.
func (s *Server) queriesAfter(outcome application.Outcome) (*taskquery.Queries, string, error) {
	if outcome.ReadSnapshot == nil || outcome.StoreRevision == "" {
		// An idempotent repeat writes nothing and so carries no snapshot. A
		// fresh read is the only way to answer, and it is correct precisely
		// because nothing was written.
		read, err := s.options.Read()
		if err != nil || !read.OK() {
			return nil, "", readFailure(read, err)
		}
		return read.Queries, read.Revision, nil
	}
	queries := taskquery.New(outcome.ReadSnapshot, s.options.TemporalContext(), s.options.QueryOptions...)
	return queries, outcome.StoreRevision, nil
}

// mutationRefusal is the context mutationFailure needs to shape a refusal.
type mutationRefusal struct {
	ID              string
	ParentID        string
	Placement       bool
	SemanticInvalid bool
	// Delegation carries the losing side of a claim race. Who holds the work
	// and since when is the whole content of that answer for an agent deciding
	// whether to back off, and prose it would have to re-parse is not an
	// acceptable substitute.
	Delegation *application.DelegationSummary
}

// mutationFailure is App#mutation_failure!: the shared outcome vocabulary
// mapped onto HTTP, with the domain's own sentence preserved where it is the
// only useful information.
func (s *Server) mutationFailure(outcome application.Outcome, refusal mutationRefusal) error {
	if outcome.OK() {
		return nil
	}
	// A capability this build does not have is a 501 whatever status the
	// application dressed it in, because retrying cannot help and a 503 invites
	// exactly that.
	if capabilityRefusal(outcome) {
		return errorWith(501, "not_implemented", outcome.FirstError())
	}
	switch outcome.Status {
	case store.MutationNotFound:
		if refusal.ParentID != "" {
			return errorWith(404, "not_found", "parent_id does not identify a live task.").
				withDetails(pairDetails(detailPair{Key: "parent_id", Value: refusal.ParentID}))
		}
		return errorOf(404, "not_found")
	case store.MutationStale:
		return s.staleRefusal(refusal, outcome.ReadSnapshot)
	case store.MutationInvalid:
		message := message("validation_failed")
		if refusal.SemanticInvalid && outcome.FirstError() != "" {
			message = outcome.FirstError()
		}
		return errorWith(422, "validation_failed", message)
	case store.MutationConflict:
		// A delete refused for descendants is the one conflict that carries
		// counts, and they are the whole content of the refusal: they tell the
		// caller what cascade=true would actually remove. Every other conflict
		// keeps the canonical sentence — Ruby hands back its untyped summary Hash
		// there, and the typed Go summary has no member to render for them.
		// A claim refused because the task waits for a named agent says which
		// one, so a worker can tell "someone beat me to it" from "not mine".
		if refusal.Delegation != nil && refusal.Delegation.ReservedFor != "" {
			return errorWith(409, "conflict", delegationConflictMessage(outcome.FirstError())).
				withDetails(pairDetails(
					detailPair{Key: "reserved_for", Value: refusal.Delegation.ReservedFor},
				))
		}
		if refusal.Delegation != nil && refusal.Delegation.Holder != "" {
			return errorWith(409, "conflict", delegationConflictMessage(outcome.FirstError())).
				withDetails(pairDetails(
					detailPair{Key: "holder", Value: refusal.Delegation.Holder},
					detailPair{Key: "at", Value: refusal.Delegation.At},
				))
		}
		if outcome.Summary.Descendants > 0 {
			return errorWith(409, "conflict",
				"The task has descendants; retry with cascade=true to delete them.").
				withDetails(pairDetails(
					detailPair{Key: "descendants", Value: outcome.Summary.Descendants},
					detailPair{Key: "open_descendants", Value: outcome.Summary.OpenDescendants},
				))
		}
		return errorOf(409, "conflict")
	case store.MutationCycle:
		return errorOf(409, "cycle")
	case store.MutationTooDeep:
		return errorOf(409, "too_deep").
			withDetails(pairDetails(detailPair{Key: "max_depth", Value: s.options.MaxDepth}))
	case store.MutationUnsupportedSchema:
		return errorOf(503, "unsupported_schema_version").
			withDetails(pairDetails(detailPair{Key: "supported_version", Value: schemaVersion}))
	case store.MutationStoreInvalid:
		return errorOf(503, "store_invalid")
	}
	return unavailableError(outcome.FirstError())
}

// delegationConflictMessage keeps the store's own sentence — "already claimed
// by w-2 at 2026-08-18T09:00:00Z" is more useful to a worker deciding whether
// to back off than the canonical one — and falls back when there is none.
func delegationConflictMessage(sentence string) string {
	if strings.TrimSpace(sentence) == "" {
		return message("conflict")
	}
	return sentence
}

// staleRefusal is the 412 with the CURRENT resource attached, which is what
// lets a client decide again without a second round trip.
func (s *Server) staleRefusal(refusal mutationRefusal, snapshot *store.Snapshot) error {
	id := refusal.ID
	failure := errorOf(412, "stale_revision")
	if refusal.Placement {
		failure.Message = "The task list changed. Review the order before moving this task."
	}
	if id == "" {
		return failure
	}
	var queries *taskquery.Queries
	if snapshot != nil {
		queries = taskquery.New(snapshot, s.options.TemporalContext(), s.options.QueryOptions...)
	} else {
		read, err := s.options.Read()
		if err != nil || !read.OK() {
			return failure
		}
		queries = read.Queries
	}
	item, found := findInSource(queries, id, store.SourceLive)
	if !found {
		return failure
	}
	resources := newResourceContext(queries)
	return failure.
		withDetails(pairDetails(detailPair{Key: "current", Value: func(w *jsonout.Writer) {
			resources.writeTask(w, item)
		}})).
		withHeader("etag", etag(resources.revisionFor(item)))
}

// capabilityRefusal recognizes the application layer's own "this build cannot …"
// refusals, which are statements about the BUILD rather than about the request.
func capabilityRefusal(outcome application.Outcome) bool {
	for _, message := range outcome.Errors {
		if strings.HasPrefix(message, "this build cannot") {
			return true
		}
	}
	return false
}

// removeProject deletes an empty project or area. Anything inside it is a
// conflict, since removing it would delete someone's tasks.
func (s *Server) removeProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if err := rejectBody(request, "Project removal requests"); err != nil {
		return response{}, err
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	if _, err := s.sectionTarget(id, "remove", operation); err != nil {
		return response{}, err
	}
	outcome := s.options.App.RemoveSection(id, operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	return response{status: 204}, nil
}

// moveProject puts a project or area just before or after a sibling, given
// as {"before": id} or {"after": id}.
func (s *Server) moveProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, []string{"before", "after"}); err != nil {
		return response{}, err
	}
	if body.has("before") == body.has("after") {
		return response{}, validationError(reason("before", "give exactly one of before or after"))
	}
	field := "before"
	if body.has("after") {
		field = "after"
	}
	targetText, isText := body.text(field)
	if !isText {
		return response{}, validationError(reason(field, "must be a section id"))
	}
	target, err := validTaskID(targetText)
	if err != nil {
		return response{}, validationError(reason(field, "must be a section id"))
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	if _, err := s.sectionTarget(id, "move", operation); err != nil {
		return response{}, err
	}
	outcome := s.options.App.MoveSection(id, target, field == "after", operation)
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	if view, revision, found := s.projectFromOutcome(outcome, id); found {
		return projectResponse(view, revision), nil
	}
	// An unchanged move wrote nothing, so a fresh read describes it exactly.
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView { return taskquery.ProjectView{ID: id} })
}

// placeProject puts a project, or a plain list directly inside an area, at the
// end of an area ({"area_id": id}) or under the Projects heading
// ({"area_id": null}). The key is required: an omitted area_id would be a
// guess between the two.
func (s *Server) placeProject(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, []string{"area_id"}); err != nil {
		return response{}, err
	}
	if !body.has("area_id") {
		return response{}, errorWith(400, "malformed_request",
			"area_id is required: an area id, or null for the Projects heading.")
	}
	areaID := ""
	if !body.isNull("area_id") {
		text, isText := body.text("area_id")
		if !isText {
			return response{}, validationError(reason("area_id", "must be an area id or null"))
		}
		if areaID, err = validTaskID(text); err != nil {
			return response{}, validationError(reason("area_id", "must be an area id or null"))
		}
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	if _, err := s.sectionTarget(id, "place", operation); err != nil {
		return response{}, err
	}
	outcome := s.options.App.PlaceProject(id, areaID, operation)
	if outcome.Status == store.MutationNoChange {
		return s.projectAfterMutation(id, operation, func() taskquery.ProjectView { return taskquery.ProjectView{ID: id} })
	}
	if err := s.projectMutationFailure(outcome, id); err != nil {
		return response{}, err
	}
	if view, revision, found := s.projectFromOutcome(outcome, id); found {
		return projectResponse(view, revision), nil
	}
	return s.projectAfterMutation(id, operation, func() taskquery.ProjectView { return taskquery.ProjectView{ID: id} })
}

// placeAllInArea marks every plain list directly inside an area as a project
// in one write. {"dry_run": true} reports the lists without writing. The
// answer names the area and the placed lists' ids.
func (s *Server) placeAllInArea(request *http.Request, id, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	if err := rejectUnknownFields(body, []string{"dry_run"}); err != nil {
		return response{}, err
	}
	dryRun := false
	if body.has("dry_run") {
		value, isBool := body.boolean("dry_run")
		if !isBool {
			return response{}, validationError(reason("dry_run", "must be true or false"))
		}
		dryRun = value
	}
	operation, err := s.projectOperation(request, requestID)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.PlaceAllInArea(id, dryRun, operation)
	if outcome.Status != store.MutationNoChange {
		if err := s.projectMutationFailure(outcome, id); err != nil {
			return response{}, err
		}
	}
	revision := outcome.StoreRevision
	if revision == "" {
		status := s.options.App.ReadStatusResult(operation)
		if !status.OK() {
			return response{}, projectReadFailure(status.Status, firstReadMessage(status.Errors))
		}
		revision = status.StoreRevision
	}
	placed := outcome.TouchedIDs
	if placed == nil {
		placed = []string{}
	}
	w := jsonout.New()
	writeSuccess(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.KeyStr("area_id", id)
		w.KeyBool("dry_run", dryRun)
		w.Key("placed_ids")
		w.Strings(placed)
		w.EndObject()
	}, revision)
	return response{
		status:  200,
		headers: map[string]string{"etag": etag(revision)},
		body:    w.Bytes(),
	}, nil
}
