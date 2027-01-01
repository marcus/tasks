package merge

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/marcus/tasks/internal/record"
)

// Work handed to an agent and back (ADR 0021), as two and three devices see it.

const handed = "10000002"

func stampAt(minute int) string {
	return fmt.Sprintf("2026-07-27T%02d:%02d:00Z", 10+minute/60, minute%60)
}

// said is a progress line or a result of the claim `worker` took at minute
// `claimed`.
func said(key, text string, minute int, worker string, claimed int) map[string]any {
	name := map[string]string{"progress": "text", "result": "summary"}[key]
	return map[string]any{name: text, "at": stampAt(minute), "worker": worker, "claimed_at": stampAt(claimed)}
}

func sentBack(note string, minute int) map[string]any {
	return map[string]any{"note": note, "at": stampAt(minute)}
}

// task is one task as a device sees it: its state, notes and marker.
type task struct {
	state, body, title string
	marker             map[string]any
}

func (s task) doc(base doc, stamp string) doc {
	fields := map[string]any{"state": s.state, "body": nil, "delegation": nil, "updated": stamp, "title": s.title}
	if s.body != "" {
		fields["body"] = s.body
	}
	if s.marker != nil {
		fields["delegation"] = s.marker
	}
	if s.state == "DONE" {
		fields["closed"] = "2026-07-27"
	}
	return base.change(handed, fields)
}

func (s task) with(edit func(*task)) task {
	s.marker = maps.Clone(s.marker)
	edit(&s)
	return s
}

func (s task) note(entry string) string {
	if s.body == "" {
		return entry
	}
	return s.body + "\n" + entry
}

const resultNote = "- Result from clara: Two"

// The table in docs/cli-spec.md, each row from both sides.
func TestHandingBackMergesByTheTable(t *testing.T) {
	held := claim("clara/1", stampAt(1), map[string]any{"note": "Brief", "result": said("result", "Two", 5, "clara/1", 1)})
	start := task{state: "NEXT", title: "Book Sixt car", marker: held}
	accept := start.with(func(s *task) { s.state = "DONE" })
	sendBack := start.with(func(s *task) {
		s.marker = ready(map[string]any{"at": stampAt(8), "note": "Brief", "agent": "clara", "sent_back": sentBack("More", 8), "round": 1})
		s.body = resultNote + "\n- Sent back: More"
	})
	sendBackLater := start.with(func(s *task) {
		s.marker = ready(map[string]any{"at": stampAt(9), "note": "Brief", "agent": "clara", "sent_back": sentBack("Less", 9), "round": 1})
		s.body = resultNote + "\n- Sent back: Less"
	})
	keepOpen := start.with(func(s *task) { s.marker, s.body = nil, resultNote })
	progress := start.with(func(s *task) { s.marker["progress"] = said("progress", "Late line", 4, "clara/1", 1) })
	working := start.with(func(s *task) { delete(s.marker, "result") })
	finished := working.with(func(s *task) { s.state = "DONE" })
	title := start.with(func(s *task) { s.title = "Book a car" })
	brief := start.with(func(s *task) { s.marker["note"] = "New brief" })
	reference := start.with(func(s *task) { s.marker["work_ref"] = "pr/1" })
	claimedAgain := start.with(func(s *task) {
		s.marker = claim("wren/1", stampAt(9), map[string]any{"note": "Brief", "result": said("result", "Three", 10, "wren/1", 9)})
		s.body = resultNote
	})
	released := start.with(func(s *task) {
		s.marker, s.body = ready(map[string]any{"at": stampAt(8), "note": "Brief"}), resultNote
	})

	for _, c := range []struct {
		name         string
		left, right  task
		state        string
		marker       map[string]any
		inNotes      []string
		conflict     bool
		reason, from string
	}{
		{"accept, progress", accept, progress, "DONE", progress.marker, nil, false, "", ""},
		{"accept, other fields", accept, title, "DONE", held, nil, false, "", ""},
		{"accept, work reference", accept, reference, "DONE", reference.marker, nil, false, "", ""},
		{"accept, sent back", accept, sendBack, "DONE", held, []string{resultNote}, true, ReasonCompleted, "clara/1"},
		{"accept, released", accept, released, "DONE", held, []string{resultNote}, true, ReasonCompleted, "clara/1"},
		{"accept, another result", accept, claimedAgain, "DONE", held, []string{"- Result from wren: Three"}, true, ReasonCompleted, "clara/1"},
		{"accept, keep open", accept, keepOpen, "DONE", nil, []string{resultNote}, true, ReasonRemovalWins, ""},
		{"completed without a result, a result", finished, start, "DONE", working.marker, []string{resultNote}, true, ReasonCompleted, "clara/1"},
		{"send back, progress", sendBack, progress, "NEXT", sendBack.marker, []string{resultNote}, false, "", ""},
		{"send back, other fields", sendBack, title, "NEXT", sendBack.marker, []string{resultNote}, false, "", ""},
		{"send back, briefing", sendBack, brief, "NEXT", sendBack.marker, []string{resultNote}, true, ReasonLaterRound, ""},
		{"send back, work reference", sendBack, reference, "NEXT", sendBack.marker, []string{resultNote}, true, ReasonLaterRound, ""},
		{"two send backs", sendBack, sendBackLater, "NEXT", sendBackLater.marker, []string{resultNote}, true, ReasonLaterIntent, ""},
		{"send back, released", sendBack, released, "NEXT", sendBack.marker, []string{resultNote}, true, ReasonLaterRound, ""},
		{"send back, claimed again", sendBack, claimedAgain, "NEXT", sendBack.marker, []string{resultNote, "- Result from wren: Three"}, true, ReasonLaterRound, ""},
		{"keep open, progress", keepOpen, progress, "NEXT", nil, []string{resultNote}, false, "", ""},
		{"keep open, other fields", keepOpen, title, "NEXT", nil, []string{resultNote}, false, "", ""},
		{"keep open, send back", keepOpen, sendBack, "NEXT", nil, []string{resultNote}, true, ReasonRemovalWins, ""},
		{"one claim, two members", brief, reference, "NEXT",
			brief.with(func(s *task) { s.marker["work_ref"] = "pr/1" }).marker, nil, false, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			from := start
			if c.left.marker != nil && c.left.marker["result"] == nil && c.left.state == "DONE" {
				from = working
			}
			base := from.doc(baseRecords(), homeStamp)
			left, right := c.left.doc(base, homeStamp), c.right.doc(base, workStamp)
			merged, result := mergeDocs(t, base, left, right)
			if reverse := Merge(base.text(t), right.text(t), left.text(t)); reverse.Text != result.Text {
				t.Fatalf("the sides are not interchangeable:\n%s\n%s", result.Text, reverse.Text)
			}
			got := merged.find(handed)
			if want := c.marker; got["state"] != c.state || !sameJSON(got["delegation"], want) {
				t.Fatalf("state %v, marker %v\nwant %v, %v", got["state"], got["delegation"], c.state, want)
			}
			body, _ := got["body"].(string)
			for _, entry := range c.inNotes {
				if strings.Count(body, entry) != 1 {
					t.Errorf("notes want %q once: %q", entry, body)
				}
			}
			conflicts, decision := []string{}, DelegationEvent{}
			for _, event := range result.Events {
				conflicts = append(conflicts, event.Conflicts...)
				if event.Delegation != nil {
					decision = *event.Delegation
				}
			}
			if slices.Contains(conflicts, "delegation") != c.conflict || !c.conflict && len(conflicts) > 0 ||
				decision.Reason != c.reason || decision.Holder != c.from {
				t.Errorf("conflicts %v, decision %+v", conflicts, decision)
			}
		})
	}
}

func sameJSON(got, want any) bool {
	if marker, ok := want.(map[string]any); ok && marker == nil {
		want = nil
	}
	left, _ := json.Marshal(got)
	right, _ := json.Marshal(want)
	return sameValue(left, right)
}

// An older Tasks spells members as strings and leaves an ended claim's result
// behind. Neither is an edit.
func TestOlderSpellingsAreNotAnEdit(t *testing.T) {
	result := said("result", "Two", 5, "clara/1", 1)
	held := claim("clara/1", stampAt(1), map[string]any{"result": result, "round": 2})
	encoded, _ := json.Marshal(result)
	strung := claim("clara/1", stampAt(1), map[string]any{"result": string(encoded), "round": "2", "work_ref": "pr/1"})
	base := baseRecords().change(handed, map[string]any{"delegation": held, "updated": homeStamp})
	theirs := base.change(handed, map[string]any{"title": "Renamed", "updated": workStamp})
	merged, got := mergeDocs(t, base, base.change(handed, map[string]any{"delegation": strung}), theirs)
	want := maps.Clone(held)
	want["work_ref"] = "pr/1"
	if len(got.Events[0].Conflicts) > 0 || !sameJSON(merged.find(handed)["delegation"], want) {
		t.Fatalf("conflicts %v, marker %v", got.Events[0].Conflicts, merged.find(handed)["delegation"])
	}

	next := claim("wren/1", stampAt(9), map[string]any{"result": result})
	base = baseRecords().change(handed, map[string]any{"delegation": claim("wren/1", stampAt(9), nil)})
	_, got = mergeDocs(t, base, base.change(handed, map[string]any{"delegation": next}),
		base.change(handed, map[string]any{"title": "Renamed", "updated": workStamp}))
	if len(got.Events[0].Conflicts) > 0 {
		t.Fatalf("another claim's result made a conflict: %+v", got.Events[0])
	}
}

// Progress is display data: it does not keep a task the other device removed.
func TestProgressDoesNotReviveADeletedTask(t *testing.T) {
	base := baseRecords().change(handed, map[string]any{"delegation": claim("clara/1", stampAt(1), nil)})
	line := claim("clara/1", stampAt(1), map[string]any{"progress": said("progress", "Reading", 2, "clara/1", 1)})
	merged, _ := mergeDocs(t, base, base.change(handed, map[string]any{"delegation": line}), base.without(handed))
	if merged.find(handed) != nil {
		t.Fatal("a progress line kept a deleted task")
	}
	done := claim("clara/1", stampAt(1), map[string]any{"result": said("result", "Two", 2, "clara/1", 1)})
	merged, _ = mergeDocs(t, base, base.change(handed, map[string]any{"delegation": done}), base.without(handed))
	if merged.find(handed) == nil {
		t.Fatal("a result was deleted unseen")
	}
}

// -- histories -----------------------------------------------------------------

// history is a graph of commits, so that merges use the base Git would.
type history struct {
	t       *testing.T
	commits []task
	text    []string
	before  []map[int]bool // ancestors, itself included
	results []string
	// accepted is every result a completion was made with.
	accepted map[string]bool
	clash    []bool // a merge behind this commit reported a conflict
	log      []string
}

func newHistory(t *testing.T, start task) *history {
	h := &history{t: t, accepted: map[string]bool{}}
	h.add(start, false)
	return h
}

func (h *history) add(s task, clash bool, parents ...int) int {
	at := len(h.commits)
	seen := map[int]bool{at: true}
	for _, parent := range parents {
		maps.Copy(seen, h.before[parent])
		clash = clash || h.clash[parent]
	}
	h.commits = append(h.commits, s)
	h.text = append(h.text, s.doc(baseRecords(), fmt.Sprintf("2026-07-27T09:%02d:%02dZ#d", at/60, at%60)).text(h.t))
	h.before, h.clash = append(h.before, seen), append(h.clash, clash)
	return at
}

// merge answers -1 when the two have no single nearest common ancestor.
func (h *history) merge(left, right int) int {
	if h.before[right][left] {
		return right
	}
	if h.before[left][right] {
		return left
	}
	common := []int{}
	for id := range h.before[left] {
		if h.before[right][id] {
			common = append(common, id)
		}
	}
	base := slices.Max(common)
	if len(common) != len(h.before[base]) {
		return -1
	}
	result := Merge(h.text[base], h.text[left], h.text[right])
	if !result.OK() {
		h.t.Fatalf("merge failed: %s\n%v", result.Error, h.log)
	}
	clash := false
	for _, event := range result.Events {
		clash = clash || len(event.Conflicts) > 0
	}
	got := parseDoc(h.t, result.Text).find(handed)
	marker, _ := got["delegation"].(map[string]any)
	body, _ := got["body"].(string)
	at := h.add(task{state: got["state"].(string), title: got["title"].(string), body: body, marker: marker}, clash, left, right)
	h.text[at] = result.Text
	return at
}

// check merges three devices in every order. Orders without a conflict must
// agree, and a result may only disappear with one.
func (h *history) check(heads [3]int) (clean int, orders []task) {
	agreed := ""
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		at := h.merge(heads[order[0]], heads[order[1]])
		if at < 0 {
			return 0, nil
		}
		if at = h.merge(at, heads[order[2]]); at < 0 {
			return 0, nil
		}
		end := h.commits[at]
		orders = append(orders, end)
		raw, _ := json.Marshal(end.marker)
		now := record.HandoverOf(raw).Result
		if end.state == "DONE" && now != nil && !h.accepted[now.Text] {
			h.t.Fatalf("completed with result %s, which nobody accepted: %s", now.Text, strings.Join(h.log, " "))
		}
		if h.clash[at] {
			continue
		}
		clean++
		held := ""
		if end.marker != nil {
			held = canonical(record.WithoutProgress(raw))
		}
		if got := end.state + " " + held; agreed == "" {
			agreed = got
		} else if got != agreed {
			h.t.Fatalf("two orders without a conflict disagree:\n%s\n%s\n%s", agreed, got, strings.Join(h.log, " "))
		}
		for _, result := range h.results {
			if !strings.Contains(end.body, ": "+result) && (now == nil || now.Text != result) {
				h.t.Fatalf("result %s vanished without a conflict: %s", result, strings.Join(h.log, " "))
			}
		}
	}
	return clean, orders
}

func claimedStart() task {
	return task{state: "TODO", title: "T", marker: claim("al/1", stampAt(1), nil)}
}

// The design review's three histories, where the base differs between merges.
func TestReviewedHistoriesAgreeInEveryOrder(t *testing.T) {
	t.Run("a released claim meets a new one", func(t *testing.T) {
		h := newHistory(t, claimedStart())
		released := h.add(h.commits[0].with(func(s *task) { s.marker = ready(map[string]any{"at": stampAt(5)}) }), false, 0)
		again := h.add(h.commits[released].with(func(s *task) { s.marker = claim("bo/1", stampAt(6), nil) }), false, released)
		briefed := h.add(h.commits[0].with(func(s *task) { s.marker["note"] = "Brief" }), false, 0)
		_, orders := h.check([3]int{released, again, briefed})
		for _, end := range orders {
			if end.marker["assignee"] != "al/1" {
				t.Errorf("holder = %v, want the earlier claim in every order", end.marker["assignee"])
			}
		}
	})
	t.Run("accept, send back and a work reference", func(t *testing.T) {
		start := claimedStart().with(func(s *task) { s.marker["result"] = said("result", "R0", 2, "al/1", 1) })
		h := newHistory(t, start)
		h.results, h.accepted = []string{"R0"}, map[string]bool{"R0": true}
		accepted := h.add(start.with(func(s *task) { s.state = "DONE" }), false, 0)
		returned := h.add(start.with(func(s *task) {
			s.marker, s.body = ready(map[string]any{"at": stampAt(4), "sent_back": sentBack("More", 4), "round": 1}), "- Result from al: R0"
		}), false, 0)
		referred := h.add(start.with(func(s *task) { s.marker["work_ref"] = "pr/1" }), false, 0)
		_, orders := h.check([3]int{accepted, returned, referred})
		for _, end := range orders {
			result, _ := end.marker["result"].(map[string]any)
			if end.state != "DONE" || result["summary"] != "R0" || end.marker["assignee"] != "al/1" {
				t.Errorf("accepted task ended as %+v", end)
			}
		}
	})
	t.Run("a filed result meets a notes edit", func(t *testing.T) {
		start := claimedStart().with(func(s *task) { s.body = "Notes"; s.marker["result"] = said("result", "R0", 2, "al/1", 1) })
		h := newHistory(t, start)
		h.results = []string{"R0"}
		returned := h.add(start.with(func(s *task) {
			s.marker, s.body = ready(map[string]any{"at": stampAt(4), "sent_back": sentBack("More", 4), "round": 1}), s.note("- Result from al: R0")
		}), false, 0)
		rewritten := h.add(start.with(func(s *task) { s.body = "Other notes" }), false, 0)
		briefed := h.add(start.with(func(s *task) { s.marker["note"] = "Brief" }), false, 0)
		_, orders := h.check([3]int{returned, rewritten, briefed})
		for _, end := range orders {
			if !strings.Contains(end.body, "- Result from al: R0") || end.marker["round"] != float64(1) {
				t.Errorf("ended as %+v", end)
			}
		}
	})
}

// Random histories of three devices that work on one task and sync in between.
// HISTORIES and SEED run more of them.
func TestRandomHistoriesAgreeWhenTheyReportNoConflict(t *testing.T) {
	number := func(name string, otherwise int) int {
		if value, err := strconv.Atoi(os.Getenv(name)); err == nil {
			return value
		}
		return otherwise
	}
	rng := newLCG(uint64(number("SEED", 20261231)))
	compared, clean, split := 0, 0, 0
	for round, rounds := 0, number("HISTORIES", 400); round < rounds; round++ {
		start := claimedStart()
		results := []string{}
		if round%3 > 0 {
			start.marker["result"] = said("result", "R0", 1, "al/1", 1)
			results = append(results, "R0")
		}
		if round%3 == 2 {
			start.marker["round"], start.marker["sent_back"] = 1, sentBack("S", 1)
		}
		h := newHistory(t, start)
		h.results = results
		heads, minute, usable := [3]int{}, 2, true
		for step, steps := 1, 3+rng.intn(6); step <= steps && usable; step++ {
			minute += rng.intn(3)
			device := rng.intn(3)
			if rng.intn(4) == 0 {
				from := (device + 1 + rng.intn(2)) % 3
				at := h.merge(heads[device], heads[from])
				if usable = at >= 0; usable {
					heads[device] = at
				}
				h.log = append(h.log, fmt.Sprintf("%d<-%d", device, from))
				continue
			}
			name, next := h.act(h.commits[heads[device]], rng, device, step, minute)
			h.log = append(h.log, fmt.Sprintf("%d:%s@%d", device, name, minute))
			heads[device] = h.add(next, false, heads[device])
		}
		if !usable {
			continue
		}
		merged, orders := h.check(heads)
		if orders == nil {
			continue
		}
		compared++
		if merged == len(orders) {
			clean++
		}
		for _, end := range orders {
			if (end.marker == nil) != (orders[0].marker == nil) {
				split++
				break
			}
		}
	}
	if compared == 0 || clean == 0 {
		t.Fatal("no history was compared")
	}
	t.Logf("%d compared, %d without any conflict, %d delegated in some orders only", compared, clean, split)
}

// act is one thing a worker or the owner does, as the store would write it.
func (h *history) act(now task, rng *lcg, device, step, minute int) (string, task) {
	marker := now.marker
	claimed := marker["status"] == "claimed"
	worker, _ := marker["assignee"].(string)
	at, _ := marker["at"].(string)
	raw, _ := json.Marshal(marker)
	result := record.HandoverOf(raw).Result
	label := strconv.Itoa(step)
	round := record.DelegationRound(raw)
	file := func(s *task) {
		if result != nil {
			s.body = s.note(record.ResultEntry(*result))
		}
	}
	unclaim := func(s *task, next int) {
		file(s)
		for _, key := range []string{"assignee", "progress", "result"} {
			delete(s.marker, key)
		}
		s.marker["status"], s.marker["at"] = "ready", max(stampAt(minute), at)
		if next > 0 {
			s.marker["round"] = next
			if s.marker["at"] == at {
				s.marker["at"] = strings.Replace(at, ":00Z", ":01Z", 1)
			}
		}
	}
	member := func(key, name string) map[string]any {
		return map[string]any{name: key + label, "at": max(stampAt(minute), at), "worker": worker, "claimed_at": at}
	}
	type action struct {
		name string
		do   func(*task)
	}
	actions := []action{{"title", func(s *task) { s.title = "T" + label }}}
	if now.state == "TODO" {
		actions = append(actions, action{"done", func(s *task) {
			s.state = "DONE"
			if !claimed {
				s.marker = nil
			}
		}})
		if marker != nil {
			actions = append(actions,
				action{"undelegate", func(s *task) { file(s); s.marker = nil }},
				action{"ref", func(s *task) { s.marker["work_ref"] = "w" + label }},
				action{"brief", func(s *task) {
					if s.marker["note"] = "b" + label; !claimed {
						s.marker["at"] = stampAt(minute)
					}
				}})
		}
		if marker != nil && !claimed {
			take := action{"claim", func(s *task) {
				s.marker["status"], s.marker["at"] = "claimed", max(stampAt(minute), at)
				s.marker["assignee"] = string(rune('a'+device)) + "x/" + label
			}}
			actions = append(actions, take, take)
		}
		if claimed {
			actions = append(actions, action{"release", func(s *task) { unclaim(s, 0) }})
			if result == nil {
				hand := action{"result", func(s *task) {
					s.marker["result"] = member("R", "summary")
					if step%2 == 0 {
						s.marker["work_ref"] = "r" + label
					}
				}}
				actions = append(actions, hand, hand, action{"progress", func(s *task) { s.marker["progress"] = member("P", "text") }})
			} else {
				back := action{"send back", func(s *task) {
					unclaim(s, round+1)
					s.marker["sent_back"] = map[string]any{"note": "S" + label, "at": s.marker["at"]}
					s.body = s.note("- Sent back: S" + label)
				}}
				actions = append(actions, back, back)
			}
		}
	}
	chosen := actions[rng.intn(len(actions))]
	if chosen.name == "result" {
		h.results = append(h.results, "R"+label)
	}
	if chosen.name == "done" && result != nil {
		h.accepted[result.Text] = true
	}
	return chosen.name, now.with(chosen.do)
}
