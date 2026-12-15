package taskquery

import (
	"reflect"
	"sync"
	"testing"

	"github.com/marcus/tasks/internal/store"
)

// Items a query hands out are copies: editing one never changes a later
// answer, the tree, or what LiveItems reports.
func TestQueryResultsAreDetached(t *testing.T) {
	queries := buildQueries(t, "valid", "small-gtd")
	found, ok := queries.FindLive("1a2b3c04")
	if !ok || len(found.Contexts) == 0 {
		t.Fatal("fixture task missing or without a context")
	}
	before := queries.LiveItems()
	found.Contexts[0] = "@changed"
	found.AllTags[0] = "@changed"
	for _, list := range [][]store.Item{queries.NextItems(), queries.AgendaItems(), queries.QuadrantItems(), queries.InboxItems()} {
		for index := range list {
			for at := range list[index].AllTags {
				list[index].AllTags[at] = "@changed"
			}
		}
	}
	for _, name := range NamedViews {
		view, _ := queries.NamedView(name, NamedViewOptions{})
		for index := range view.Items {
			for at := range view.Items[index].AllTags {
				view.Items[index].AllTags[at] = "@changed"
			}
		}
	}
	again, _ := queries.FindLive("1a2b3c04")
	if again.Contexts[0] == "@changed" || !reflect.DeepEqual(before, queries.LiveItems()) {
		t.Fatal("an edit to a returned item reached the read model")
	}
	if node := queries.NodeFor(again); node == nil || node.Item.AllTags[0] == "@changed" {
		t.Fatal("an edit to a returned item reached the tree")
	}
}

// The lazily built project ranks and per-source id indexes are safe to build
// from concurrent queries.
func TestLazyIndexesAreSafeConcurrently(t *testing.T) {
	queries := buildQueries(t, "valid", "archive-pair")
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ViewQuery{View: ViewInbox, Queries: queries}.projectRanks()
			for _, item := range queries.ArchiveItems() {
				queries.recordByID(item.Source, item.ID)
			}
		}()
	}
	wait.Wait()
}
