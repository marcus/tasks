package store

import (
	"encoding/json"
	"github.com/marcus/tasks/internal/checklist"
	"maps"
	"slices"
	"strings"

	"github.com/marcus/tasks/internal/journal"
	"github.com/marcus/tasks/internal/merge"
	"github.com/marcus/tasks/internal/ranks"
	"github.com/marcus/tasks/internal/record"
)

// A task's source is a third value beside its fields and location. A move
// into the archive on one side and a delete on the other both remove the
// live row. Resolving the files independently would silently resurrect it.
func (lib syncLibrary) sources() map[string]Source {
	out := map[string]Source{}
	for _, id := range idsOf(lib.live) {
		out[id] = SourceLive
	}
	for _, id := range idsOf(lib.archive) {
		out[id] = SourceArchive
	}
	return out
}

func reconcileLibrary(base, local, remote syncLibrary) (journal.Snapshot, bool) {
	var empty journal.Snapshot
	// A stable id must identify the same kind of record on every side.
	kinds := map[string]string{}
	for _, lib := range []syncLibrary{base, local, remote} {
		for _, rows := range [][]record.Record{lib.live, lib.archive} {
			for _, row := range rows {
				id, kind := row.String("id"), row.String("type")
				if existing, ok := kinds[id]; ok && existing != kind {
					return empty, false
				}
				kinds[id] = kind
			}
		}
	}
	if !unifyStarterHeadings(base, local, remote) {
		return empty, false
	}
	b, l, r := base.sources(), local.sources(), remote.sources()
	all := maps.Clone(b)
	maps.Copy(all, l)
	maps.Copy(all, r)
	expected := map[string]Source{}
	toArchive, toLive := false, false
	for id := range all {
		dest := l[id]
		switch {
		case l[id] == r[id], r[id] == b[id]:
		case l[id] == b[id]:
			dest = r[id]
		default:
			return empty, false
		}
		if dest != "" {
			expected[id] = dest
		}
		if l[id] == SourceLive && dest == SourceArchive {
			toArchive = true
		}
		if l[id] == SourceArchive && dest == SourceLive {
			toLive = true
		}
	}
	if toArchive && toLive {
		return empty, false
	}

	live, ok := syncMergeFile(base.live, local.live, remote.live)
	if !ok {
		return empty, false
	}
	after := journal.Snapshot{Org: &live}
	result := syncLibrary{live: record.Parse([]byte(live)).Records}
	if local.archive != nil || remote.archive != nil {
		archive, ok := syncMergeFile(base.archive, local.archive, remote.archive)
		if !ok {
			return empty, false
		}
		after.Archive = &archive
		result.archive = record.Parse([]byte(archive)).Records
	}
	return after, result.validFiles() && maps.Equal(result.sources(), expected)
}

// Use the regular merger for records, dates, delegation and DFS layout.
// Automatic sync cannot ask a person to examine a Git decision log, so it
// rejects any tie-break and verifies that every edited field survived.
func syncMergeFile(base, local, remote []record.Record) (string, bool) {
	text := func(rows []record.Record) string {
		if len(rows) == 0 {
			rows = []record.Record{metaRecord()}
		}
		body, _ := record.Dump(rows)
		return body
	}
	b, l, r := text(base), text(local), text(remote)
	if b == "" || l == "" || r == "" {
		return "", false
	}
	if l == r || b == r {
		return l, true
	}
	if b == l {
		return r, true
	}

	merged := merge.Merge(b, r, l)
	if !merged.OK() {
		return "", false
	}
	for _, e := range merged.Events {
		if len(e.Conflicts) > 0 || len(e.LowConfidence) > 0 {
			return "", false
		}
		switch e.Decision {
		case merge.DecisionDeleted, merge.DecisionDeletedByOurs, merge.DecisionDeletedByTheirs,
			merge.DecisionAddedOurs, merge.DecisionAddedTheirs, merge.DecisionMergedFields:
		default:
			return "", false
		}
	}
	rows := record.Parse([]byte(merged.Text)).Records
	if !preservesSyncEdits(base, local, remote, rows) {
		return "", false
	}
	if movedMissingSibling(base, local, rows) || movedMissingSibling(base, remote, rows) {
		return "", false
	}
	return reconcileOrder(base, local, remote, rows)
}

func preservesSyncEdits(base, local, remote, merged []record.Record) bool {
	// Include the schema header in the same comparison under the empty id.
	index := func(rows []record.Record) map[string]record.Record {
		m := recordsByID(rows)
		if len(rows) > 0 {
			m[""] = rows[0]
		} else {
			m[""] = metaRecord()
		}
		return m
	}
	b, l, r := index(base), index(local), index(remote)
	for _, row := range merged {
		id := row.String("id")
		old, here, there := b[id], l[id], r[id]
		before, ok := comparableFields(old)
		if !ok {
			return false
		}
		left, ok := comparableFields(here)
		if !ok {
			return false
		}
		right, ok := comparableFields(there)
		if !ok {
			return false
		}
		got, ok := comparableFields(row)
		if !ok {
			return false
		}
		// Two separate completions may each have spawned children. Even when
		// the resulting source state agrees, those children must not double.
		if old.Has("flow") && here.String("state") == "DONE" && there.String("state") == "DONE" {
			return false
		}
		// A valid checklist compares in its canonical form (ADR 0018): the
		// merged file is canonical even where a side's spelling wasn't.
		for _, fields := range []map[string]string{before, left, right, got} {
			canonicalChecklistField(fields)
			canonicalRanksField(fields)
		}
		keys := maps.Clone(before)
		maps.Copy(keys, left)
		maps.Copy(keys, right)
		maps.Copy(keys, got)
		for key := range keys {
			if key == record.LineKey || key == "updated" {
				continue
			}
			if key == DelegationField {
				side := func(row record.Record) merge.DelegationSide {
					return merge.DelegationSide{State: row.String("state"), Marker: fieldRaw(row, key)}
				}
				if !merge.DelegationSettled(side(old), side(here), side(there), fieldRaw(row, key)) {
					return false
				}
				continue
			}
			want := left[key]
			switch {
			// The rolled side's next occurrence keeps its own checklist, even
			// where its bytes didn't change (an all-open list); checked first.
			case key == "checklist" && merge.RolledFields(before, left) && !merge.RolledFields(before, right):
			case key == "checklist" && merge.RolledFields(before, right) && !merge.RolledFields(before, left):
				want = right[key]
			case left[key] == right[key], right[key] == before[key]:
			case left[key] == before[key]:
				want = right[key]
			case key == "checklist":
				// Independent ticks on two devices merge item by item (ADR
				// 0018); anything else is still a conflict here.
				combined, ok := merge.ChecklistItemwise(json.RawMessage(before[key]), json.RawMessage(left[key]), json.RawMessage(right[key]))
				if !ok {
					return false
				}
				form, err := canonical(combined)
				if err != nil {
					return false
				}
				want = string(form)
			case key == ranks.Field:
				// Orders merge view by view, and one view moved on both sides
				// keeps either side's rank: the merge takes the newer one
				// (ADR 0019).
				if !merge.RanksSettled(json.RawMessage(before[key]), json.RawMessage(left[key]), json.RawMessage(right[key]), json.RawMessage(got[key])) {
					return false
				}
				want = got[key]
			default:
				return false
			}
			if got[key] != want {
				return false
			}
		}
	}
	return true
}

// A reorder changes no record fields. If the other side removed the row or
// changed its parent, detect whether this side moved it past a stable sibling.
// Count only siblings present under the same parent on both base and side.
func movedMissingSibling(base, side, merged []record.Record) bool {
	onSide, out := recordsByID(side), recordsByID(merged)
	rank, counts := map[string]int{}, map[string]int{}
	for _, row := range base {
		id, parent := row.String("id"), row.String("parent")
		if peer, found := onSide[id]; found && peer.String("parent") == parent {
			counts[parent]++
			rank[id] = counts[parent]
		}
	}
	clear(counts)
	highest := map[string]int{}
	for _, row := range side {
		id, parent := row.String("id"), row.String("parent")
		position := rank[id]
		if position == 0 {
			continue
		}
		counts[parent]++
		target, found := out[id]
		if (!found || target.String("parent") != parent) && (counts[parent] != position || highest[parent] > position) {
			return true
		}
		highest[parent] = max(highest[parent], position)
	}
	return false
}

// The Git driver prefers its first input on insertion order. Offline peers
// can both insert before a shared anchor. Weave those runs per parent and
// refuse a contradictory order instead of silently moving one run to the end.
func reconcileOrder(base, local, remote, merged []record.Record) (string, bool) {
	output := recordsByID(merged)
	project := func(rows []record.Record) map[string][]string {
		groups := map[string][]string{}
		for _, row := range rows {
			id, parent := row.String("id"), row.String("parent")
			if dest, ok := output[id]; ok && dest.String("parent") == parent {
				groups[parent] = append(groups[parent], id)
			}
		}
		return groups
	}
	b, l, r := project(base), project(local), project(remote)
	order := []record.Record{merged[0]}
	var visit func(string) bool
	visit = func(parent string) bool {
		ids, ok := weaveSiblings(b[parent], l[parent], r[parent])
		if !ok {
			return false
		}
		for _, id := range ids {
			order = append(order, output[id])
			if !visit(id) {
				return false
			}
		}
		return true
	}
	if !visit("") || len(order) != len(merged) {
		return "", false
	}
	text, err := record.Dump(order)
	return text, err == nil
}

func weaveSiblings(base, left, right []string) ([]string, bool) {
	if slices.Equal(left, base) || slices.Equal(left, right) {
		return right, true
	}
	if slices.Equal(right, base) {
		return left, true
	}
	onLeft, onRight := map[string]bool{}, map[string]bool{}
	for _, id := range left {
		onLeft[id] = true
	}
	for _, id := range right {
		onRight[id] = true
	}
	var order []string
	for len(left) > 0 || len(right) > 0 {
		switch {
		case len(right) > 0 && !onLeft[right[0]]:
			order = append(order, right[0])
			right = right[1:]
		case len(left) > 0 && !onRight[left[0]]:
			order = append(order, left[0])
			left = left[1:]
		case len(left) > 0 && len(right) > 0 && left[0] == right[0]:
			order = append(order, left[0])
			left, right = left[1:], right[1:]
		default:
			return nil, false
		}
	}
	return order, true
}

// Only a plain, newly seeded Inbox or Projects heading may give up its id.
// Task identities are never remapped, even for identical titles.
func unifyStarterHeadings(base, local, remote syncLibrary) bool {
	for _, name := range []string{"Inbox", "Projects"} {
		find := func(rows []record.Record) (int, bool) {
			found := -1
			for i, row := range rows {
				if row.String("type") == "section" && !row.Truthy("parent") && strings.EqualFold(row.String("title"), name) {
					if found >= 0 {
						return -1, false
					}
					found = i
				}
			}
			return found, true
		}
		i, ok := find(local.live)
		if !ok {
			return false
		}
		j, ok := find(remote.live)
		if !ok {
			return false
		}
		if i < 0 || j < 0 {
			continue
		}
		plain := func(row record.Record) bool {
			for _, field := range row.Fields {
				switch field.Key {
				case "type", "title", "id", record.LineKey:
				default:
					return false
				}
			}
			return true
		}
		from, other, at, chosen := local, remote, i, remote.live[j]
		if !plain(local.live[i]) {
			from, other, at, chosen = remote, local, j, local.live[i]
		}
		oldID, newID := from.live[at].String("id"), chosen.String("id")
		original := base.sources()
		if oldID == newID {
			// The same app seed may already carry the same heading id.
			// Keep metadata added on the established side during first link.
			if original[oldID] == "" && plain(from.live[at]) && !plain(chosen) {
				from.live[at] = record.Clone(chosen)
			}
			continue
		}
		if original[oldID] != "" || original[newID] != "" || !plain(from.live[at]) || from.sources()[newID] != "" || other.sources()[oldID] != "" {
			return false
		}
		from.live[at] = record.Clone(chosen)
		for _, rows := range [][]record.Record{from.live, from.archive} {
			for k := range rows {
				for _, field := range []string{"parent", "archived_parent"} {
					if rows[k].String(field) == oldID {
						rows[k].SetString(field, newID)
					}
				}
			}
		}
	}
	return true
}

// canonicalChecklistField rewrites a field map's valid checklist in the form
// record emission writes, so spelling alone never looks like an edit.
func canonicalChecklistField(fields map[string]string) {
	raw, present := fields["checklist"]
	if !present {
		return
	}
	items, problems := checklist.Parse(json.RawMessage(raw))
	if len(problems.Errors) > 0 {
		return
	}
	if encoded := checklist.Encode(items); encoded != nil {
		if form, err := canonical(encoded); err == nil {
			fields["checklist"] = string(form)
		}
	} else {
		delete(fields, "checklist")
	}
}

// canonicalRanksField compares valid ranks in their canonical form (ADR
// 0019), sorted by view, as checklists are compared above.
func canonicalRanksField(fields map[string]string) {
	raw, present := fields[ranks.Field]
	if !present {
		return
	}
	values, problems := ranks.Parse(json.RawMessage(raw))
	if len(problems) > 0 {
		return
	}
	if encoded := ranks.Encode(values); encoded != nil {
		if form, err := canonical(encoded); err == nil {
			fields[ranks.Field] = string(form)
		}
	} else {
		delete(fields, ranks.Field)
	}
}
