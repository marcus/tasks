package application

import "github.com/marcus/tasks/internal/store"

// SyncLibrary is the private host's only access to the pair transaction.
func (a *Application) SyncLibrary(request *store.SyncMerge) store.SyncResult {
	writer, ok := a.store().(interface {
		SyncLibrary(*store.SyncMerge) store.SyncResult
	})
	if !ok {
		return store.SyncResult{Status: store.MutationUnavailable}
	}
	return writer.SyncLibrary(request)
}
