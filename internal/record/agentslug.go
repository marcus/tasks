package record

import "strings"

// AgentSlug derives the agent name a display name stands for, so an assistant
// that introduces itself as "Claude Code" is the agent `claude-code`. It is the
// ONE rule every repo applies (Tasks for recent targets, Daymark's MCP layer for
// the claim worker identity); docs/agent-slug.md states it and
// testdata/agent-slug/vectors.json holds the vectors both test against.
//
//  1. ASCII letters are lowercased.
//  2. Every maximal run of characters other than `a-z`, `0-9`, `.` and `_`
//     (spaces, punctuation, `@`, `/`, existing hyphens, any non-ASCII
//     character) becomes a single `-`.
//  3. Leading and trailing `-`, `.` and `_` are trimmed.
//  4. The result is cut to AgentNameLimit bytes and trimmed again.
//  5. If what is left is not a valid agent name (it must start with a letter)
//     or is a reserved clearing word, there is no agent and the answer is "".
func AgentSlug(display string) string {
	var builder strings.Builder
	pendingHyphen := false
	for _, r := range display {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' {
			if pendingHyphen && builder.Len() > 0 {
				builder.WriteByte('-')
			}
			pendingHyphen = false
			builder.WriteRune(r)
			continue
		}
		pendingHyphen = true
	}
	slug := strings.Trim(builder.String(), "-._")
	if len(slug) > AgentNameLimit {
		slug = strings.Trim(slug[:AgentNameLimit], "-._")
	}
	if AgentNameError(slug) != "" {
		return ""
	}
	return slug
}

// AgentFromIdentity reads the agent any recorded identity names: a proposal's
// `proposed_by` name or a claim's worker id. This is the whole contract:
//
//   - An identity containing `/` is a worker id `<agent>/<model>/<session>`
//     (`claude-code/claude-opus-5/9a11d0c2`). Its first path segment is the
//     agent if it is already a valid agent name (whoever minted the worker id
//     applied AgentSlug), reported lowercase; otherwise there is none. It is
//     not slugged, so `Claude Code/x/1` names no agent.
//   - Any other identity is a display name, and AgentSlug decides
//     (`Claude Code` is `claude-code`, `Pane` is `pane`).
//
// The answer is "" when the identity names no agent.
func AgentFromIdentity(identity string) string {
	identity = strings.TrimSpace(identity)
	if first, _, worker := strings.Cut(identity, "/"); worker {
		if AgentNameError(first) != "" {
			return ""
		}
		return strings.ToLower(first)
	}
	return AgentSlug(identity)
}
