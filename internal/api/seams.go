package api

import (
	"github.com/marcus/tasks/internal/application"
	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/store"
	"github.com/marcus/tasks/internal/taskquery"
	"github.com/marcus/tasks/internal/temporal"
)

// The Reader seam supplies the query model and global revision from
// the same capture. PATCH uses application.PrepareUpdate for both validation
// and the conditional write under one exclusive lock.

// CheckedRead is one coherent checked read: the read model over the snapshot,
// the global revision of the exact bytes behind it, and the store's verdict on
// those bytes.
type CheckedRead struct {
	Queries  *taskquery.Queries
	Revision string
	Status   store.Status
	Errors   []store.Entry
}

// OK reports bytes this build may interpret.
func (r CheckedRead) OK() bool { return r.Status == store.StatusOK }

// Reader supplies one checked read for routes that need only the file pair.
type Reader func() (CheckedRead, error)

// NewStoreReader builds the production Reader over a store factory. The factory
// yields a FRESH store per call for the same reason application.StoreFactory
// does: a concurrent request must not be handed a neighbour's store.
func NewStoreReader(factory func() *store.Store, context func() temporal.Context,
	options ...taskquery.Option) Reader {
	return func() (CheckedRead, error) {
		checked, err := factory().CheckedReadSnapshot()
		if err != nil {
			return CheckedRead{Status: store.StatusUnavailable}, err
		}
		read := CheckedRead{
			Revision: checked.StoreRevision, Status: checked.Status, Errors: checked.Errors,
		}
		if checked.Status == store.StatusOK {
			read.Queries = taskquery.New(checked.Snapshot, context(), options...)
		}
		return read, nil
	}
}

// NewStoreReadiness is NewStoreReader without the read model: one checked
// read whose status, errors and revision are exactly NewStoreReader's.
func NewStoreReadiness(factory func() *store.Store) Reader {
	return func() (CheckedRead, error) {
		checked, err := factory().CheckedReadSnapshot()
		if err != nil {
			return CheckedRead{Status: store.StatusUnavailable}, err
		}
		return CheckedRead{Revision: checked.StoreRevision, Status: checked.Status, Errors: checked.Errors}, nil
	}
}

// LibraryOptions gives the snapshot CLI and every API transport identical
// view, metadata and store configuration. It opens no listener.
func LibraryOptions(paths config.Paths, newStore func() *store.Store, temporalContext func() temporal.Context) (Options, error) {
	queryOptions := []taskquery.Option{
		taskquery.WithLinkConfig(paths.Links, paths.LinkSystems),
		taskquery.WithDocLinkPatterns(paths.DocLinkPatterns),
		taskquery.WithUrgentDays(paths.UrgentDays),
	}

	app, err := application.New(application.Options{
		Factory:          func() application.Store { return newStore() },
		TemporalContext:  temporalContext,
		HostContext:      paths.HostContext,
		QueryOptions:     queryOptions,
		LinkShorthands:   paths.Links,
		LinkSystems:      paths.LinkSystems,
		DocLinkPatterns:  paths.DocLinkPatterns,
		DelegationAgents: paths.DelegationAgents,
	})
	if err != nil {
		return Options{}, err
	}

	return Options{
		App:             app,
		Read:            NewStoreReader(newStore, temporalContext, queryOptions...),
		Ready:           NewStoreReadiness(newStore),
		TemporalContext: temporalContext,
		QueryOptions:    queryOptions,

		MaxDepth:   paths.MaxDepth,
		Timezone:   paths.Timezone,
		TimeFormat: paths.TimeFormat,
		DateOrder:  paths.DateOrder,
	}, nil
}
