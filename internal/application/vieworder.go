package application

import "github.com/marcus/tasks/internal/store"

// ViewOrderer keeps each task's own place in views ordered apart from the file
// (ADR 0019).
type ViewOrderer interface {
	OrderViewAt(view string, ids []string, expected string) store.MutationResult
	ClearViewOrderAt(view, expected string) store.MutationResult
}

// OrderView ranks the listed tasks in a view so that they sort in the listed
// order, rewriting as few as it can. storeRevision, when given, refuses the
// write as stale if the store changed since the caller read the order it
// lists. The CLI and HTTP share this one command.
func (a *Application) OrderView(view string, ids []string, storeRevision string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	orderer, ok := target.(ViewOrderer)
	if !ok {
		return unsupported("order a view")
	}
	return Outcome{MutationResult: orderer.OrderViewAt(view, ids, storeRevision)}
}

// ClearViewOrder removes a view's ranks from every live task.
func (a *Application) ClearViewOrder(view, storeRevision string, operation *OperationContext) Outcome {
	target := a.store()
	if refusal := unsupportedSchemaRefusal(target); refusal != nil {
		return *refusal
	}
	orderer, ok := target.(ViewOrderer)
	if !ok {
		return unsupported("clear a view's order")
	}
	return Outcome{MutationResult: orderer.ClearViewOrderAt(view, storeRevision)}
}
