package application

import "github.com/marcus/tasks/internal/store"

// Import previews or applies a bulk import. It is the same call for every
// surface: the caller supplies the file's bytes, and the reader's day and
// zone come from the application's own clock so a proposal and its apply are
// judged against the same "today" whichever surface made them.
func (a *Application) Import(request store.ImportRequest) store.ImportResult {
	importer, ok := a.store().(interface {
		Import(store.ImportRequest) store.ImportResult
	})
	if !ok {
		return store.ImportResult{MutationResult: unsupported("import tasks").MutationResult}
	}
	context := a.contextFor(nil)
	request.Today = context.LocalDate()
	request.Timezone = context.TimezoneID
	return importer.Import(request)
}
