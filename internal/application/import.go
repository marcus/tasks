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

// ImportApplied is the document every surface returns for an applied import:
// what was created and where, what was skipped and why, and the selection it
// was applied with. Carried counts the parents created as open containers
// for the items under them, detached the items filed away from their parent
// in the file, and filled the containers an earlier import brought along that
// this one gave the rest of their item.
func ImportApplied(result store.ImportResult) map[string]any {
	ids := []string{}
	counts := map[string]int{"created": len(result.Created), "skipped": len(result.Skipped),
		"created_tasks": 0, "created_projects": 0, "carried": 0, "detached": 0, "filled": len(result.Filled)}
	for _, created := range result.Created {
		ids = append(ids, created.ID)
		if created.Kind == "project" {
			counts["created_projects"]++
		} else {
			counts["created_tasks"]++
		}
		if created.Carried {
			counts["carried"]++
		}
		if created.Detached {
			counts["detached"]++
		}
	}
	return map[string]any{
		"format":           result.Proposal.Format,
		"selection":        result.Proposal.Selection,
		"created":          result.Created,
		"created_ids":      ids,
		"created_headings": result.Headings,
		"filled":           result.Filled,
		"skipped":          result.Skipped,
		"counts":           counts,
	}
}
