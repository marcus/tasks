package application

import "github.com/marcus/tasks/internal/store"

// RestoreArchived is the same preview and revision-guarded transfer for
// every caller. A backend without paired writes cannot safely approximate it.
func (a *Application) RestoreArchived(request store.RestoreRequest) store.RestoreResult {
	writer, ok := a.store().(interface {
		RestoreArchived(store.RestoreRequest) store.RestoreResult
	})
	if !ok {
		return store.RestoreResult{MutationResult: unsupported("restore an archived task").MutationResult}
	}
	return writer.RestoreArchived(request)
}
