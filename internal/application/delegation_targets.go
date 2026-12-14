package application

import (
	"sort"
	"strings"

	"github.com/marcus/tasks/internal/record"

	"github.com/marcus/tasks/internal/store"
)

// MaxDelegationTargets bounds the recent-targets read.
const MaxDelegationTargets = 12

// DelegationTarget is one place work was recently delegated to: a named agent,
// the agent pool (Kind "agent" with no Agent), or a person. Mode is the mode
// it was last used with, and At when.
type DelegationTarget struct {
	Kind     string
	Agent    string
	Assignee string
	Mode     string
	At       string
}

// DelegationTargets is the recent-targets read every picker offers: newest
// first, one entry per target with the mode it was last used with, from live
// and archived delegation markers, at most MaxDelegationTargets.
//
// It is read from the task data rather than from configuration because the
// data syncs and configuration does not: an iPhone that never saw aerie's
// config still offers Clara once anything was sent to her.
func (a *Application) DelegationTargets(operation *OperationContext) ([]DelegationTarget, error) {
	queries, err := a.Queries(true, operation)
	if err != nil {
		return nil, err
	}
	return DelegationTargetsFrom(queries.LiveItems(), queries.ArchiveItems()), nil
}

// DelegationTargetsFrom computes the recent targets from task items.
func DelegationTargetsFrom(groups ...[]store.Item) []DelegationTarget {
	targets := allDelegationTargets(groups...)
	if len(targets) > MaxDelegationTargets {
		targets = targets[:MaxDelegationTargets]
	}
	return targets
}

// allDelegationTargets is every target, newest first, uncapped: the mode
// default must find an agent that has dropped out of the twelve shown.
func allDelegationTargets(groups ...[]store.Item) []DelegationTarget {
	newest := map[string]DelegationTarget{}
	order := []string{}
	for _, items := range groups {
		for _, item := range items {
			marker := decodeMarker(item.Delegation)
			target, key, ok := targetOf(marker)
			if !ok {
				continue
			}
			current, seen := newest[key]
			if !seen {
				order = append(order, key)
				newest[key] = target
				continue
			}
			// Stamps share one fixed-width UTC layout, so text order is time
			// order. A tie keeps the first seen, which is file order.
			if target.At > current.At {
				newest[key] = target
			}
		}
	}
	targets := make([]DelegationTarget, 0, len(order))
	for _, key := range order {
		targets = append(targets, newest[key])
	}
	sort.SliceStable(targets, func(left, right int) bool { return targets[left].At > targets[right].At })
	return targets
}

// targetOf reads the target a marker names and the key that makes two markers
// the same target. Agent names and addresses compare case-insensitively; the
// spelling kept is the newest one's.
func targetOf(marker map[string]string) (DelegationTarget, string, bool) {
	if marker == nil {
		return DelegationTarget{}, "", false
	}
	at := marker["at"]
	switch marker["kind"] {
	case "agent":
		agent := marker["agent"]
		return DelegationTarget{Kind: "agent", Agent: agent, Mode: marker["mode"], At: at},
			"agent:" + strings.ToLower(agent), true
	case "human":
		assignee := marker["assignee"]
		if assignee == "" {
			return DelegationTarget{}, "", false
		}
		return DelegationTarget{Kind: "human", Assignee: assignee, Mode: marker["mode"], At: at},
			"human:" + strings.ToLower(assignee), true
	}
	return DelegationTarget{}, "", false
}

// NormalizeAgentName applies the clearing words: any, none, off and pool all
// mean "no named agent", and come back empty.
func NormalizeAgentName(name string) string { return normalizeAgentName(name) }

// PoolMode is the mode an agent delegation is written with when the caller
// stated none.
//
// A named agent needs no mode: with none, it decides how far to go (the store
// accepts that, and refuses a modeless POOL delegation). The one case filled
// in here is a reservation moved back to the pool (`--agent any`) with no
// mode: the pool needs one, and nothing about the work's authority changed,
// so the task's current agent mode is restated. currentMode is that mode, or
// "" when the task carries none.
func PoolMode(kind, mode, agent string, setAgent bool, currentMode string) string {
	// `open` is not restated: it belongs to a named agent, and the pool
	// refusal that follows says what to do instead.
	if kind == "agent" && setAgent && normalizeAgentName(agent) == "" &&
		strings.TrimSpace(mode) == "" && currentMode != "" && currentMode != record.ModeOpen {
		return currentMode
	}
	return mode
}
