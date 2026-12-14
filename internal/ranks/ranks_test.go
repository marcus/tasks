package ranks

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

func TestViewAndRankGrammar(t *testing.T) {
	for _, view := range []string{"today", "anytime", "smart:550e8400-e29b-41d4-a716-446655440000", "0", strings.Repeat("a", 100)} {
		if !ValidView(view) {
			t.Errorf("ValidView(%q) = false", view)
		}
	}
	for _, view := range []string{"", "Today", "smart_list", "-today", ":x", "to day", strings.Repeat("a", 101)} {
		if ValidView(view) {
			t.Errorf("ValidView(%q) = true", view)
		}
	}
	for _, rank := range []string{"1", "V", "z", "0V", "Az9", strings.Repeat("z", MaxLength)} {
		if !ValidRank(rank) {
			t.Errorf("ValidRank(%q) = false", rank)
		}
	}
	for _, rank := range []string{"", "0", "V0", "a-b", "é", strings.Repeat("z", MaxLength+1)} {
		if ValidRank(rank) {
			t.Errorf("ValidRank(%q) = true", rank)
		}
	}
}

func TestParseAndEncode(t *testing.T) {
	values, problems := Parse(json.RawMessage(`{"today":"V","anytime":"F"}`))
	if len(problems) != 0 || values["today"] != "V" || values["anytime"] != "F" {
		t.Fatalf("Parse = %v, %v", values, problems)
	}
	if got := string(Encode(values)); got != `{"anytime":"F","today":"V"}` {
		t.Errorf("Encode = %s", got)
	}
	if Encode(nil) != nil || Encode(map[string]string{}) != nil {
		t.Error("an empty map must encode as absent")
	}
	for _, raw := range []string{``, `null`} {
		if values, problems := Parse(json.RawMessage(raw)); values != nil || problems != nil {
			t.Errorf("Parse(%q) = %v, %v", raw, values, problems)
		}
	}
	for _, raw := range []string{`[]`, `"today"`, `{"Today":"V"}`, `{"today":"V0"}`, `{"today":1}`} {
		if _, problems := Parse(json.RawMessage(raw)); len(problems) == 0 {
			t.Errorf("Parse(%s) reported no problem", raw)
		}
	}
	// A bad member is reported; the good ones are still read.
	values, problems = Parse(json.RawMessage(`{"today":"V","bad_view":"F"}`))
	if len(problems) != 1 || values["today"] != "V" || len(values) != 1 {
		t.Errorf("Parse kept %v with %v", values, problems)
	}
}

func TestBetweenIsStrictlyBetween(t *testing.T) {
	pairs := [][2]string{{"", ""}, {"", "1"}, {"", "01"}, {"V", ""}, {"z", ""}, {"zz", ""},
		{"1", "2"}, {"1", "11"}, {"V", "W"}, {"Vz", "W"}, {"A1", "A2"}, {"001", "002"}, {"y", "z"}}
	for _, pair := range pairs {
		got := Between(pair[0], pair[1])
		if !ValidRank(got) {
			t.Errorf("Between(%q, %q) = %q, not a rank", pair[0], pair[1], got)
			continue
		}
		if got <= pair[0] || (pair[1] != "" && got >= pair[1]) {
			t.Errorf("Between(%q, %q) = %q, not strictly between", pair[0], pair[1], got)
		}
	}
	for _, pair := range [][2]string{{"V", "V"}, {"W", "V"}, {"V0", ""}, {"", "0"}} {
		if got := Between(pair[0], pair[1]); got != "" {
			t.Errorf("Between(%q, %q) = %q, want a refusal", pair[0], pair[1], got)
		}
	}
}

func TestRepeatedInsertionStaysOrdered(t *testing.T) {
	// Always inserting at the front, and always just after the last, keeps
	// every rank valid and in order, and grows slowly.
	front := []string{Between("", "")}
	for range 300 {
		front = append([]string{Between("", front[0])}, front...)
	}
	back := []string{Between("", "")}
	for range 300 {
		back = append(back, Between(back[len(back)-1], ""))
	}
	for _, list := range [][]string{front, back} {
		if !sort.StringsAreSorted(list) {
			t.Fatal("repeated insertion broke the order")
		}
		for _, rank := range list {
			if !ValidRank(rank) {
				t.Fatalf("invalid rank %q", rank)
			}
		}
	}
	if longest := len(front[0]); longest > 60 {
		t.Errorf("300 front insertions grew a rank to %d digits", longest)
	}
}

func TestSpread(t *testing.T) {
	for _, bounds := range [][2]string{{"", ""}, {"V", "W"}, {"1", ""}, {"", "02"}} {
		for _, count := range []int{0, 1, 2, 7, 64, MaxTasks} {
			got := Spread(bounds[0], bounds[1], count)
			if len(got) != count {
				t.Fatalf("Spread(%q, %q, %d) made %d", bounds[0], bounds[1], count, len(got))
			}
			for index, rank := range got {
				if !ValidRank(rank) || rank <= bounds[0] || (bounds[1] != "" && rank >= bounds[1]) {
					t.Fatalf("Spread(%q, %q, %d)[%d] = %q", bounds[0], bounds[1], count, index, rank)
				}
				if index > 0 && got[index-1] >= rank {
					t.Fatalf("Spread(%q, %q, %d) not strictly ascending at %d", bounds[0], bounds[1], count, index)
				}
			}
		}
	}
	for _, rank := range Spread("", "", MaxTasks) {
		if len(rank) > 4 {
			t.Fatalf("a spread of %d made a %d-digit rank", MaxTasks, len(rank))
		}
	}
}

func changes(current, assigned []string) int {
	count := 0
	for index := range current {
		if current[index] != assigned[index] {
			count++
		}
	}
	return count
}

func checkOrdered(t *testing.T, assigned []string) {
	t.Helper()
	for index, rank := range assigned {
		if !ValidRank(rank) {
			t.Fatalf("assigned[%d] = %q is not a rank", index, rank)
		}
		if index > 0 && assigned[index-1] >= rank {
			t.Fatalf("assigned %v is not strictly ascending at %d", assigned, index)
		}
	}
}

func TestAssignMovesOneTask(t *testing.T) {
	ranked := Spread("", "", 6)
	// Move the last task to the front: only it changes.
	current := append([]string{ranked[5]}, ranked[:5]...)
	assigned := Assign(current)
	checkOrdered(t, assigned)
	if changes(current, assigned) != 1 || assigned[0] == ranked[5] {
		t.Errorf("moving one task rewrote %d: %v -> %v", changes(current, assigned), current, assigned)
	}
	// Already in order: nothing changes.
	if same := Assign(ranked); changes(ranked, same) != 0 {
		t.Errorf("an ordered list changed: %v -> %v", ranked, same)
	}
}

func TestAssignRunOfUnranked(t *testing.T) {
	ranked := Spread("", "", 3)
	current := []string{"", "", ranked[0], "", "", "", ranked[1], ranked[2], "", ""}
	assigned := Assign(current)
	checkOrdered(t, assigned)
	if changes(current, assigned) != 7 {
		t.Errorf("expected the 7 unranked tasks to change, got %d", changes(current, assigned))
	}
	for _, index := range []int{2, 6, 7} {
		if assigned[index] != current[index] {
			t.Errorf("kept rank %d changed", index)
		}
	}
	all := Assign([]string{"", "", ""})
	checkOrdered(t, all)
	// Invalid stored ranks count as none.
	checkOrdered(t, Assign([]string{"V0", "bad!", "V"}))
	// Duplicate ranks keep one and rewrite the other.
	dup := Assign([]string{"V", "V"})
	checkOrdered(t, dup)
}

func TestAssignRebalancesPastTheLimit(t *testing.T) {
	// Two adjacent ranks at the length limit leave no room between them.
	low := strings.Repeat("1", MaxLength-1) + "1"
	high := strings.Repeat("1", MaxLength-1) + "2"
	current := []string{low, "", high}
	assigned := Assign(current)
	checkOrdered(t, assigned)
	if assigned[0] == low || assigned[2] == high {
		t.Errorf("expected a rebalance of the whole list, got %v", assigned)
	}
	for _, rank := range assigned {
		if len(rank) > 2 {
			t.Errorf("rebalanced rank %q is long", rank)
		}
	}
}
