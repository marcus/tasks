package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

// proposalDecisionsPath is the batch form of the single-task decision routes:
// one request that approves, approves and completes, or rejects several
// proposals in ONE write.
const proposalDecisionsPath = "/api/v1/proposals/decisions"

var proposalDecisionsFields = []string{"action", "complete", "items", "notes", "delegate"}

// decideProposals makes one decision about several proposals.
//
// It is `POST /tasks/{id}/approve` or `/reject` said once about a list, and it
// borrows their vocabulary rather than inventing one: `action` is the verb the
// single routes carry in the path, `complete` is approve's `?complete=true`,
// and `notes` is the reject body's member with the same two spellings.
//
// What differs is where the precondition lives. `If-Match` holds one revision
// and a batch has one per proposal, so each item carries the `revision` its
// task resource was read with, and that member is as mandatory as `If-Match`
// is on the single routes. A header would be ignored here, and a precondition
// a client set and the server dropped is the failure this adapter refuses to
// have, so an `If-Match` on this route is refused instead.
//
// The batch is all or nothing, and that is the application's rule, not this
// file's: one item that is missing, stale, not a proposal, or not yet
// decidable refuses every item and nothing is written. The refusal names each
// such item in `details`, with the reason a single decision would have given.
func (s *Server) decideProposals(request *http.Request, requestID string) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if len(request.Header.Values("If-Match")) > 0 {
		return response{}, errorWith(422, "validation_failed",
			"If-Match is not used on a batch; send each proposal's revision in items.")
	}
	body, err := jsonBody(request)
	if err != nil {
		return response{}, err
	}
	batch, err := proposalBatch(body)
	if err != nil {
		return response{}, err
	}
	if err := s.ensureStoreReady(); err != nil {
		return response{}, err
	}
	operation, err := s.operationContext(requestID)
	if err != nil {
		return response{}, err
	}
	outcome := s.options.App.DecideProposals(batch, operation)
	if err := s.proposalBatchFailure(outcome, batch); err != nil {
		return response{}, err
	}
	return s.proposalBatchResponse(outcome, batch)
}

// proposalBatch maps a body onto the typed command, refusing every shape the
// command could not mean. Whether a named task exists or can be decided is not
// asked here.
func proposalBatch(body *jsonObject) (application.ProposalBatch, error) {
	none := application.ProposalBatch{}
	if err := rejectUnknownFields(body, proposalDecisionsFields); err != nil {
		return none, err
	}
	if !body.has("action") {
		return none, validationError(reason("action", "is required"))
	}
	action, isText := body.text("action")
	if !isText || (action != store.ProposalApprove && action != store.ProposalReject) {
		return none, validationError(reason("action", "must be approve or reject"))
	}
	batch := application.ProposalBatch{Action: application.ProposalAction(action)}

	// `complete` belongs to approve alone, exactly as the query flag does on
	// the single route.
	if body.has("complete") {
		complete, isBoolean := body.boolean("complete")
		if !isBoolean || body.isNull("complete") {
			return none, validationError(reason("complete", "must be true or false"))
		}
		if complete && action != store.ProposalApprove {
			return none, validationError(reason("complete", "is only allowed when action is approve"))
		}
		batch.Complete = complete
	}

	if !body.has("items") {
		return none, validationError(reason("items", "is required"))
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(body.raw("items"), &entries); err != nil || entries == nil {
		return none, validationError(reason("items", "must be a list of proposals"))
	}
	if len(entries) == 0 {
		return none, validationError(reason("items", "must list at least one proposal"))
	}
	if len(entries) > store.MaxProposalBatch {
		return none, validationError(reason("items",
			"must list at most "+strconv.Itoa(store.MaxProposalBatch)+" proposals"))
	}
	// Every malformed item is named by its place in the list, in one answer: a
	// client that built two hundred items wants to hear which ones are wrong,
	// not that one of them is.
	malformed := []fieldError{}
	for position, raw := range entries {
		at := "items[" + strconv.Itoa(position) + "]"
		entry, err := parseJSONObject(raw)
		if err != nil {
			malformed = append(malformed, reason(at, "must be an object with id and revision"))
			continue
		}
		unknown := []string{}
		for _, key := range entry.keys {
			if key != "id" && key != "revision" {
				unknown = append(unknown, "unknown request field "+key)
			}
		}
		if len(unknown) > 0 {
			malformed = append(malformed, fieldError{Field: at, Reasons: unknown})
		}
		id, _ := entry.text("id")
		if !taskIDPattern.MatchString(id) {
			malformed = append(malformed, reason(at+".id", "must be a stable task id"))
		}
		// The revision is this route's If-Match, and as mandatory: an item
		// without one would be an unguarded write hidden inside a guarded batch.
		// One that is not a task revision at all could never match, which is a
		// mistake in the request rather than a stale read.
		revision, isText := entry.text("revision")
		switch {
		case !isText || strings.TrimSpace(revision) == "":
			malformed = append(malformed, reason(at+".revision", "must be the revision the task was read at"))
		case !store.WellFormedTaskRevision(revision):
			malformed = append(malformed, reason(at+".revision", "is not a well-formed task revision"))
		}
		batch.Items = append(batch.Items, application.ProposalBatchItem{ID: id, ExpectedRevision: revision})
	}
	if len(malformed) > 0 {
		return none, validationError(malformed...)
	}

	notes, err := notesMember(body)
	if err != nil {
		return none, err
	}
	// An empty note is no note on an approval, as null and an empty list are,
	// so it is not a reason to refuse one. A reject passes its notes on exactly
	// as sent, so it writes what the single route and the CLI write for them.
	if action != store.ProposalReject {
		for _, note := range notes {
			if note != "" {
				return none, validationError(reason("notes", "are only allowed when action is reject"))
			}
		}
		notes = nil
	}
	batch.Notes = notes

	// `delegate` approves AND delegates every root of the batch in the same
	// write. It is the delegate route's body and belongs to approve alone.
	delegation, err := delegationMember(body)
	if err != nil {
		return none, err
	}
	if delegation != nil {
		if action != store.ProposalApprove {
			return none, validationError(reason("delegate", "is only allowed when action is approve"))
		}
		if batch.Complete {
			return none, validationError(reason("delegate",
				"cannot be combined with complete: a completed task cannot be delegated"))
		}
		batch.Delegate = delegation
	}
	return batch, nil
}

// proposalBatchResponse is the batch's 200: every decided task as the single
// routes would have returned it, in the order the request listed them, from
// the snapshot the write itself produced.
//
// Each task carries its own new `revision`, which is the ETag a single route
// would have answered with. The response's `ETag` is the store revision, as on
// the other writes that return more than one task.
func (s *Server) proposalBatchResponse(outcome application.Outcome, batch application.ProposalBatch) (response, error) {
	queries, revision, err := s.queriesAfter(outcome)
	if err != nil {
		return response{}, err
	}
	resources := newResourceContext(queries)
	items := make([]store.Item, 0, len(batch.Items))
	for _, entry := range batch.Items {
		item, found := findInSource(queries, entry.ID, store.SourceLive)
		if !found {
			return response{}, errorOf(404, "not_found")
		}
		items = append(items, item)
	}
	// A completion cascades DONE over accepted open descendants, which are
	// tasks this response does not return; `meta.effects` is where a write says
	// it changed more than it shows.
	effects := application.Effects{}
	if len(outcome.TouchedIDs) > len(batch.Items) {
		effects.TouchedIDs = outcome.TouchedIDs
	}
	w := jsonout.New()
	writeSuccessWithEffects(w, func(w *jsonout.Writer) {
		w.BeginObject()
		w.Key("tasks")
		w.BeginArray()
		for _, item := range items {
			resources.writeTask(w, item)
		}
		w.EndArray()
		w.EndObject()
	}, revision, outcome.Changed(), effects)
	return response{
		status:  200,
		headers: map[string]string{"etag": etag(revision)},
		body:    w.Bytes(),
	}, nil
}

// proposalBatchFailure maps a refused batch onto HTTP.
//
// A refusal that names items answers with the status of the most fundamental
// failure among them — the application ranks that — and lists EVERY refused
// item in `details`: `ids` for a client that only needs to know which rows to
// flag, and `items` for one that wants to say why, each with the code and the
// sentence a single decision about that task would have answered with. A stale
// item also carries the task as it stands now, which is what the single
// routes' 412 attaches as `details.current`.
//
// A refusal of the batch that no one item accounts for keeps that shape with
// both lists empty, and says in `message` what the store said and that nothing
// was written, so a client reads every refusal of a decision the same way.
//
// A refusal that is not about the decision at all — the store's health, a
// lock, a capability this build lacks — takes the shared mapping every other
// write uses.
func (s *Server) proposalBatchFailure(outcome application.Outcome, batch application.ProposalBatch) error {
	if outcome.OK() {
		return nil
	}
	refusals := outcome.Summary.Refusals
	status, known := proposalRefusalStatus[outcome.Status]
	if !known || capabilityRefusal(outcome) {
		return s.mutationFailure(outcome, mutationRefusal{SemanticInvalid: true})
	}

	ids := make([]string, 0, len(refusals))
	stale := false
	for _, refusal := range refusals {
		ids = append(ids, refusal.ID)
		stale = stale || refusal.Status == store.MutationStale
	}
	// One read serves every stale item. It is taken after the refusal, so it
	// is the state the client should decide against next.
	var resources *resourceContext
	if stale {
		if read, err := s.options.Read(); err == nil && read.OK() {
			resources = newResourceContext(read.Queries)
		}
	}
	return errorWith(status, proposalRefusalCode(outcome.Status), proposalBatchMessage(outcome, batch)).
		withDetails(func(w *jsonout.Writer) {
			w.Key("ids")
			w.Strings(ids)
			w.Key("items")
			w.BeginArray()
			for _, refusal := range refusals {
				w.BeginObject()
				w.KeyStr("id", refusal.ID)
				w.KeyStr("code", proposalRefusalCode(refusal.Status))
				w.KeyStr("message", refusal.Message)
				if len(refusal.ProposedDescendantIDs) > 0 {
					w.Key("proposed_descendant_ids")
					w.Strings(refusal.ProposedDescendantIDs)
				}
				if resources != nil && refusal.Status == store.MutationStale {
					if item, found := findInSource(resources.queries, refusal.ID, store.SourceLive); found {
						w.Key("current")
						resources.writeTask(w, item)
					}
				}
				w.EndObject()
			}
			w.EndArray()
		})
}

// proposalRefusalStatus is the HTTP status of each batch refusal the
// application can rank first.
var proposalRefusalStatus = map[store.MutationStatus]int{
	store.MutationNotFound: 404,
	store.MutationStale:    412,
	store.MutationInvalid:  422,
	store.MutationConflict: 409,
}

// proposalRefusalCode spells a mutation status as the error code the single
// routes answer it with, so a client branches on one vocabulary whether it is
// reading the envelope or one item inside it.
func proposalRefusalCode(status store.MutationStatus) string {
	switch status {
	case store.MutationNotFound:
		return "not_found"
	case store.MutationStale:
		return "stale_revision"
	case store.MutationConflict:
		return "conflict"
	}
	return "validation_failed"
}

// proposalBatchMessage is the sentence a client can show for the whole batch.
// The per-item reasons are in `details.items`; this one says what kind of
// thing went wrong and that nothing was written, which is the fact a person
// needs before deciding whether to retry.
//
// A refusal that names no item has only this sentence to explain itself, so it
// carries the store's own.
func proposalBatchMessage(outcome application.Outcome, batch application.ProposalBatch) string {
	const nothing = " Nothing was written."
	verb := "approved"
	if batch.Action == application.ProposalReject {
		verb = "rejected"
	}
	if len(outcome.Summary.Refusals) == 0 {
		sentence := strings.TrimSuffix(strings.TrimSpace(outcome.FirstError()), ".")
		if sentence == "" {
			sentence = "These proposals cannot be " + verb + " together"
		}
		return sentence + "." + nothing
	}
	switch outcome.Status {
	case store.MutationNotFound:
		return "One or more of these tasks do not exist." + nothing
	case store.MutationStale:
		return "One or more of these proposals changed after they were loaded." + nothing
	case store.MutationConflict:
		leavesFirst := true
		for _, refusal := range outcome.Summary.Refusals {
			if refusal.Status == store.MutationConflict && len(refusal.ProposedDescendantIDs) == 0 {
				leavesFirst = false
			}
		}
		if leavesFirst {
			return "One or more of these proposals have undecided proposals beneath them; " +
				"decide those first or include them." + nothing
		}
	}
	return "One or more of these tasks cannot be " + verb + "." + nothing
}
