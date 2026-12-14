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

type rejoinWriter interface {
	RejoinReview(store.RejoinRequest) store.RejoinResult
	RejoinJoin(store.RejoinRequest) store.RejoinResult
	RejoinRestore(id, expectedRevision string) store.RejoinResult
	RejoinRecord() (store.RejoinRecordInfo, store.MutationStatus)
}

func (a *Application) rejoin() (rejoinWriter, bool) {
	writer, ok := a.store().(rejoinWriter)
	return writer, ok
}

// RejoinReview classifies both libraries and plans a reviewed join (read-only).
func (a *Application) RejoinReview(request store.RejoinRequest) store.RejoinResult {
	if writer, ok := a.rejoin(); ok {
		return writer.RejoinReview(request)
	}
	return store.RejoinResult{Status: store.MutationUnavailable}
}

// RejoinJoin installs a reviewed join with the person's choices.
func (a *Application) RejoinJoin(request store.RejoinRequest) store.RejoinResult {
	if writer, ok := a.rejoin(); ok {
		return writer.RejoinJoin(request)
	}
	return store.RejoinResult{Status: store.MutationUnavailable}
}

// RejoinRestore undoes the latest reviewed join on this device only.
func (a *Application) RejoinRestore(id, expectedRevision string) store.RejoinResult {
	if writer, ok := a.rejoin(); ok {
		return writer.RejoinRestore(id, expectedRevision)
	}
	return store.RejoinResult{Status: store.MutationUnavailable}
}

// RejoinRecord describes the latest recovery record and whether Undo applies.
func (a *Application) RejoinRecord() (store.RejoinRecordInfo, store.MutationStatus) {
	if writer, ok := a.rejoin(); ok {
		return writer.RejoinRecord()
	}
	return store.RejoinRecordInfo{}, store.MutationUnavailable
}
