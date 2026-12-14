// Package ranks is a task's own position in a view whose order is not the
// file's (ADR 0019): the task record's `ranks` field maps a view key, such as
// `today` or `smart:<uuid>`, to a fractional rank. Ranks compare bytewise, and
// a new one can always be made between any two, so reordering one task in a
// view rewrites that task alone.
package ranks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Field is the task record key.
const Field = "ranks"

// Limits keep one record a reasonable line and one request a reasonable body.
const (
	// MaxLength is the longest rank. A run of insertions at one spot grows a
	// key by one digit about every six insertions; past this, an order write
	// spreads fresh ranks over the whole list it was given.
	MaxLength = 64
	// MaxTasks is the most tasks one order write may list.
	MaxTasks = 5000
)

// digits are the base-62 digits in ASCII order, so bytewise comparison of two
// ranks is numeric comparison of the fractions they spell.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// viewPattern has no underscore on purpose: a client decoding the field with
// a snake-case key strategy would otherwise rename the view.
var viewPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9:-]{0,99}$`)

// ValidView reports whether a view key has the stored spelling.
func ValidView(view string) bool { return viewPattern.MatchString(view) }

// ViewRule is the sentence a refusal of a view key gives.
const ViewRule = "must be 1 to 100 lowercase letters, digits, colons or hyphens, starting with a letter or digit"

// ValidRank reports whether a rank is 1 to MaxLength base-62 digits that do
// not end in 0. A trailing 0 would leave no key between it and its prefix.
func ValidRank(rank string) bool {
	if rank == "" || len(rank) > MaxLength || rank[len(rank)-1] == '0' {
		return false
	}
	for index := 0; index < len(rank); index++ {
		if strings.IndexByte(digits, rank[index]) < 0 {
			return false
		}
	}
	return true
}

// Parse decodes a stored `ranks` value. Null or absent is no ranks. Every
// problem is reported; the valid members are still returned.
func Parse(raw json.RawMessage) (map[string]string, []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var members map[string]json.RawMessage
	if trimmed[0] != '{' || json.Unmarshal(trimmed, &members) != nil {
		return nil, []string{"ranks must be an object of view keys to ranks"}
	}
	var problems []string
	result := map[string]string{}
	for _, view := range sortedKeys(members) {
		if !ValidView(view) {
			problems = append(problems, fmt.Sprintf("ranks view %q %s", view, ViewRule))
			continue
		}
		var rank string
		if json.Unmarshal(members[view], &rank) != nil || !ValidRank(rank) {
			problems = append(problems, fmt.Sprintf("ranks[%q] must be 1 to %d base-62 digits not ending in 0", view, MaxLength))
			continue
		}
		result[view] = rank
	}
	if len(result) == 0 {
		return nil, problems
	}
	return result, problems
}

// Encode is the canonical spelling: members sorted by view key, or nil for
// no ranks, which a record omits.
func Encode(values map[string]string) json.RawMessage {
	if len(values) == 0 {
		return nil
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for index, view := range sortedKeys(values) {
		if index > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(view)
		value, _ := json.Marshal(values[view])
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Between is a key strictly between low and high, where "" is the open bound
// on either side: before every rank, or after every rank. It is "" when
// either bound is not a valid rank or low does not sort before high. The key
// can be longer than MaxLength, which ValidRank refuses; a caller must check
// it, as Assign does by ranking the whole list afresh.
func Between(low, high string) string {
	if (low != "" && !ValidRank(low)) || (high != "" && !ValidRank(high)) || (high != "" && low >= high) {
		return ""
	}
	return midpoint(low, high, high != "")
}

// midpoint is fractional indexing over base 62 without an integer part: each
// rank spells a fraction 0.d1d2…, and bounded says whether high is a real
// rank or the fraction 1.
func midpoint(low, high string, bounded bool) string {
	if bounded {
		shared := 0
		for shared < len(high) && digitAt(low, shared) == high[shared] {
			shared++
		}
		if shared > 0 {
			rest := ""
			if shared < len(low) {
				rest = low[shared:]
			}
			return high[:shared] + midpoint(rest, high[shared:], true)
		}
	}
	lowDigit := 0
	if low != "" {
		lowDigit = strings.IndexByte(digits, low[0])
	}
	highDigit := len(digits)
	if bounded {
		highDigit = strings.IndexByte(digits, high[0])
	}
	if highDigit-lowDigit > 1 {
		return string(digits[(lowDigit+highDigit+1)/2])
	}
	if bounded && len(high) > 1 {
		return high[:1]
	}
	rest := ""
	if len(low) > 1 {
		rest = low[1:]
	}
	return string(digits[lowDigit]) + midpoint(rest, "", false)
}

// digitAt reads a rank as a fraction padded with zeros.
func digitAt(rank string, index int) byte {
	if index < len(rank) {
		return rank[index]
	}
	return '0'
}

// Spread is count ranks strictly between low and high, ascending, made by
// splitting the interval in halves so their length grows with the logarithm
// of count rather than with count.
func Spread(low, high string, count int) []string {
	if count <= 0 {
		return nil
	}
	middle := Between(low, high)
	half := count / 2
	result := make([]string, 0, count)
	result = append(result, Spread(low, middle, half)...)
	result = append(result, middle)
	return append(result, Spread(middle, high, count-half-1)...)
}

// Assign is the ranks a list of tasks needs so that sorting them by rank gives
// the list's order, from each task's current rank ("" for none). Tasks on a
// longest strictly increasing run of current ranks keep theirs; every other
// task gets a rank between its nearest kept neighbours. If that would make a
// rank longer than MaxLength, the whole list gets fresh ranks instead.
func Assign(current []string) []string {
	kept := increasingRun(current)
	result := make([]string, len(current))
	for index := 0; index < len(current); {
		if kept[index] {
			result[index] = current[index]
			index++
			continue
		}
		end := index
		for end < len(current) && !kept[end] {
			end++
		}
		low, high := "", ""
		if index > 0 {
			low = current[index-1]
		}
		if end < len(current) {
			high = current[end]
		}
		for offset, rank := range Spread(low, high, end-index) {
			if len(rank) > MaxLength {
				return Spread("", "", len(current))
			}
			result[index+offset] = rank
		}
		index = end
	}
	return result
}

// increasingRun marks a longest strictly increasing subsequence of the valid
// ranks, preferring the earliest such run, in O(n log n).
func increasingRun(current []string) []bool {
	// tails[length-1] is the index ending the best run of that length so far;
	// previous links each index to the one before it in its run.
	tails := []int{}
	previous := make([]int, len(current))
	for index, rank := range current {
		previous[index] = -1
		if !ValidRank(rank) {
			continue
		}
		position := sort.Search(len(tails), func(at int) bool { return current[tails[at]] >= rank })
		if position > 0 {
			previous[index] = tails[position-1]
		}
		if position == len(tails) {
			tails = append(tails, index)
		} else {
			tails[position] = index
		}
	}
	kept := make([]bool, len(current))
	if len(tails) == 0 {
		return kept
	}
	for index := tails[len(tails)-1]; index >= 0; index = previous[index] {
		kept[index] = true
	}
	return kept
}
