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
// first, one entry per target, at most MaxDelegationTargets, from live and
// archived tasks.
//
// It is read from the task data rather than from configuration because the
// data syncs and configuration does not: an iPhone that never saw aerie's
// config still offers Clara once anything was sent to her, or once she
// proposed or claimed anything herself.
func (a *Application) DelegationTargets(operation *OperationContext) ([]DelegationTarget, error) {
	queries, err := a.Queries(true, operation)
	if err != nil {
		return nil, err
	}
	return DelegationTargetsFrom(queries.LiveItems(), queries.ArchiveItems()), nil
}

// DelegationTargetsFrom computes the recent targets from task items.
//
// Three kinds of activity name a target:
//   - a delegation marker: a named agent, the unreserved pool, or a person;
//   - a proposal's `proposed_by` of kind agent: that agent introduced itself;
//   - a claim: the worker id holding agent work.
//
// Agents are keyed by name case-insensitively and reported lowercase. A
// proposer name or worker id that is not a valid agent name (a display name
// with spaces, a `harness/model/session` worker id) cannot be delegated to
// and is left out. A target's `At` is its newest activity of any kind; its
// `Mode` is the mode of its newest DELEGATION, since only a delegation states
// one, and stays empty for an agent that has only proposed or claimed.
func DelegationTargetsFrom(groups ...[]store.Item) []DelegationTarget {
	type entry struct {
		target DelegationTarget
		// moded and modeAt are the newest delegation seen, which alone
		// states a mode.
		moded  bool
		modeAt string
		first  int
	}
	entries := map[string]*entry{}
	seen := 0
	note := func(key string, target DelegationTarget, delegation bool) {
		current, found := entries[key]
		if !found {
			current = &entry{target: DelegationTarget{Kind: target.Kind, Agent: target.Agent,
				Assignee: target.Assignee}, first: seen}
			entries[key] = current
			seen++
		}
		// Stamps share one fixed-width UTC layout, so text order is time
		// order. A tie keeps what was seen first, which is file order.
		if target.At > current.target.At || current.target.At == "" {
			current.target.At = target.At
			if target.Kind == "human" {
				current.target.Assignee = target.Assignee
			}
		}
		if delegation && (!current.moded || target.At > current.modeAt) {
			current.target.Mode, current.modeAt, current.moded = target.Mode, target.At, true
		}
	}
	for _, items := range groups {
		for _, item := range items {
			marker := decodeMarker(item.Delegation)
			if target, key, ok := targetOf(marker); ok {
				note(key, target, true)
			}
			if marker != nil && marker["kind"] == "agent" && marker["status"] == "claimed" {
				if name, ok := agentTargetName(marker["assignee"]); ok {
					note("agent:"+name, DelegationTarget{Kind: "agent", Agent: name, At: marker["at"]}, false)
				}
			}
			if proposer := item.ProposedBy; proposer != nil && proposer.Kind == "agent" {
				if name, ok := agentTargetName(proposer.Name); ok {
					note("agent:"+name, DelegationTarget{Kind: "agent", Agent: name, At: stampInstant(item.Updated)}, false)
				}
			}
		}
	}
	ordered := make([]*entry, 0, len(entries))
	for _, current := range entries {
		ordered = append(ordered, current)
	}
	sort.SliceStable(ordered, func(left, right int) bool {
		if ordered[left].target.At != ordered[right].target.At {
			return ordered[left].target.At > ordered[right].target.At
		}
		return ordered[left].first < ordered[right].first
	})
	targets := make([]DelegationTarget, 0, len(ordered))
	for _, current := range ordered {
		targets = append(targets, current.target)
	}
	if len(targets) > MaxDelegationTargets {
		targets = targets[:MaxDelegationTargets]
	}
	return targets
}

// agentTargetName is a name as a delegation target reports it: lowercase, and
// only when it is a valid agent name.
func agentTargetName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || record.AgentNameError(name) != "" {
		return "", false
	}
	return strings.ToLower(name), true
}

// stampInstant is the instant half of an `updated` stamp
// (`2026-12-14T18:00:00Z#device`).
func stampInstant(updated string) string {
	instant, _, _ := strings.Cut(updated, "#")
	return instant
}

// targetOf reads the target a marker names and the key that makes two markers
// the same target. Agent names and addresses compare case-insensitively.
func targetOf(marker map[string]string) (DelegationTarget, string, bool) {
	if marker == nil {
		return DelegationTarget{}, "", false
	}
	at := marker["at"]
	switch marker["kind"] {
	case "agent":
		agent := ""
		if name := marker["agent"]; name != "" {
			agent = strings.ToLower(name)
		}
		return DelegationTarget{Kind: "agent", Agent: agent, Mode: marker["mode"], At: at},
			"agent:" + agent, true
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
