package application

import "github.com/marcus/tasks/internal/store"

// ChangeFollowups modifies one task's template or releases its weather hold.
// Clear removes future rules only. It never edits tasks already created.
func (a *Application) ChangeFollowups(id, revision, action string, graph []byte) Outcome {
	if revision == "" {
		return invalid("a task revision is required")
	}
	placer, ok := a.store().(Placer)
	if !ok {
		return unsupported("edit follow-ups")
	}
	change := store.Change{Field: store.FieldFlow, Value: store.NoValue()}
	switch action {
	case "set":
		change.Value = store.TextValue(string(graph))
	case "clear":
	case "weather-ready":
		change.Field = store.FieldWeatherReady
	default:
		return invalid("unknown follow-up operation")
	}
	context := a.contextFor(nil)
	return Outcome{MutationResult: placer.ApplyChangeset(store.Changeset{
		ID: id, Changes: []store.Change{change}, ExpectedRevision: revision, Today: context.LocalDate().ISO(), Context: context,
	})}
}
