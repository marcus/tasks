package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/importer"
	"github.com/marcus/tasks/internal/jsonout"
	"github.com/marcus/tasks/internal/store"
)

// The two import routes. Both take the source file's text in the body, so a
// preview keeps nothing on the server and an apply is checked against the
// proposal's token rather than against state a client cannot see.
const (
	importPreviewPath = "/api/v1/imports/preview"
	importApplyPath   = "/api/v1/imports"
)

// importBodyLimit is the largest import request. The source itself is capped
// at 8 MiB by the import core; JSON string escaping can make the body larger
// than the text it carries, so the transport allows twice that and leaves the
// real limit, with its real explanation, to the core.
const importBodyLimit = 2*importer.MaxSourceBytes + bodyLimit

// ImportPath reports whether a request path is one of the import routes. The
// stdio transport uses it to let an import frame exceed the ordinary line
// limit, which was sized for a 64 KiB mutation body.
func ImportPath(path string) bool {
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	return path == importPreviewPath || path == importApplyPath
}

var importFields = []string{"source", "format", "into", "columns", "date_order", "select"}

// defaultImportLimit is how many import requests are read at once. Each may
// carry a body of sixteen megabytes and is held whole while it is parsed, so
// without a bound a handful of slow or simultaneous requests would hold
// several times that. Two is enough for one person and one tool; a third is
// told to come back in a moment instead of being queued behind them.
const defaultImportLimit = 2

// importSlots is the budget of import requests being read or worked on.
type importSlots struct {
	mu    sync.Mutex
	limit int
	open  int
}

func newImportSlots(limit int) *importSlots {
	if limit <= 0 {
		limit = defaultImportLimit
	}
	return &importSlots{limit: limit}
}

// acquire takes a slot before any of the body is read, or refuses.
func (i *importSlots) acquire() (func(), error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.open >= i.limit {
		return nil, errorWith(503, "unavailable",
			"Too many imports are being read at once; try again in a moment.").
			withDetails(pairDetails(
				detailPair{Key: "reason", Value: "import_limit"},
				detailPair{Key: "limit", Value: i.limit},
			)).
			withHeader("retry-after", "1")
	}
	i.open++
	var once sync.Once
	return func() {
		once.Do(func() {
			i.mu.Lock()
			i.open--
			i.mu.Unlock()
		})
	}, nil
}

func (s *Server) importTasks(request *http.Request, apply bool) (response, error) {
	if _, err := queryParams(request); err != nil {
		return response{}, err
	}
	if mediaType(request) != "application/json" {
		return response{}, errorOf(415, "unsupported_media_type")
	}
	// The slot is taken before the body is read: the body is the memory.
	release, err := s.imports.acquire()
	if err != nil {
		return response{}, err
	}
	defer release()
	raw, err := readBodyWithin(request, importBodyLimit)
	if err != nil {
		return response{}, err
	}
	if raw == nil {
		return response{}, errorWith(400, "malformed_request", "The request body is not valid JSON.")
	}
	body, err := parseJSONObject(raw)
	if err != nil {
		return response{}, err
	}
	allowed := importFields
	if apply {
		allowed = append(append([]string{}, importFields...), "token")
	}
	if err := rejectUnknownFields(body, allowed); err != nil {
		return response{}, err
	}
	command := store.ImportRequest{Apply: apply, Options: importer.Options{DateOrder: s.options.DateOrder}}
	source, ok := body.text("source")
	if !ok {
		return response{}, validationError(reason("source", "must be the text of the file to import"))
	}
	command.Source = []byte(source)
	for _, field := range []struct {
		name   string
		target *string
	}{{"format", &command.Options.Format}, {"into", &command.Options.Into}, {"date_order", &command.Options.DateOrder}} {
		if !body.has(field.name) || body.isNull(field.name) {
			continue
		}
		value, ok := body.text(field.name)
		if !ok {
			return response{}, validationError(reason(field.name, "must be a string"))
		}
		*field.target = value
	}
	if body.has("columns") && !body.isNull("columns") {
		if json.Unmarshal(body.raw("columns"), &command.Options.Columns) != nil {
			return response{}, validationError(reason("columns", "must be an object mapping an import field to a column header"))
		}
	}
	if apply {
		token, ok := body.text("token")
		if !ok || strings.TrimSpace(token) == "" {
			return response{}, validationError(reason("token", "must be the token of the proposal being applied"))
		}
		command.Token = token
	}
	// The selection is read for a preview as well: a preview states what
	// applying that selection would do with every item.
	if body.has("select") && !body.isNull("select") {
		selection, ok := body.object("select")
		if !ok {
			return response{}, validationError(reason("select", "must be an object"))
		}
		if err := rejectUnknownFields(selection, []string{"refs", "duplicates", "completed", "ancestors"}); err != nil {
			return response{}, err
		}
		if selection.has("refs") && !selection.isNull("refs") {
			refs, ok := selection.stringList("refs")
			if !ok {
				return response{}, validationError(reason("select.refs", "must be a list of proposal refs"))
			}
			command.Selection.Refs = refs
		}
		for _, field := range []struct {
			name   string
			target *string
		}{{"duplicates", &command.Selection.Duplicates}, {"completed", &command.Selection.Completed}, {"ancestors", &command.Selection.Ancestors}} {
			if !selection.has(field.name) || selection.isNull(field.name) {
				continue
			}
			value, ok := selection.text(field.name)
			if !ok {
				return response{}, validationError(reason("select."+field.name, "must be a string"))
			}
			*field.target = value
		}
	}

	result := s.options.App.Import(command)
	if result.Refusal != nil {
		return response{}, s.importRefusal(result.Refusal)
	}
	if result.Status == store.MutationStale {
		return response{}, errorWith(412, "stale_revision",
			"The library, the file or the options changed since the preview. Preview the import again.")
	}
	if err := s.mutationFailure(application.Outcome{MutationResult: result.MutationResult}, mutationRefusal{SemanticInvalid: true}); err != nil {
		return response{}, err
	}
	var data any = result.Proposal
	changed := false
	if apply {
		changed = result.Changed()
		data = application.ImportApplied(result)
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return response{}, errorOf(503, "unavailable")
	}
	w := jsonout.New()
	w.BeginObject()
	w.Key("data")
	w.Raw(encoded)
	w.Key("meta")
	w.BeginObject()
	w.KeyStrOrNull("store_revision", result.StoreRevision)
	if apply {
		w.KeyBool("changed", changed)
	}
	w.EndObject()
	w.EndObject()
	return response{status: 200, headers: map[string]string{"etag": etag(result.StoreRevision)}, body: w.Bytes()}, nil
}

// importRefusal maps a refusal about the file onto the status a client can
// act on. Each keeps the core's own sentence and names its reason, so a
// client can tell "ask for the format" from "this file is too big".
func (s *Server) importRefusal(refusal *importer.Refusal) error {
	details := []detailPair{{Key: "reason", Value: refusal.Code}}
	if refusal.Line > 0 {
		details = append(details, detailPair{Key: "line", Value: refusal.Line})
	}
	status, code := 422, "import_refused"
	switch refusal.Code {
	case importer.RefusalTooLarge:
		status, code = 413, "payload_too_large"
	case importer.RefusalTooDeep:
		status, code = 409, "too_deep"
		details = append(details, detailPair{Key: "max_depth", Value: s.options.MaxDepth})
	case importer.RefusalUnknownDestination:
		status, code = 404, "not_found"
	}
	return errorWith(status, code, refusal.Message).withDetails(pairDetails(details...))
}
