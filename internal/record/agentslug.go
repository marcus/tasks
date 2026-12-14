package record

import "strings"

// AgentSlug derives the agent name a display name stands for (callers reach it
// through AgentFromIdentity, which keeps a name that is already valid), so an assistant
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

// IdentitySpace is the exact whitespace AgentFromIdentity trims: ASCII space,
// tab, newline, vertical tab, form feed and carriage return. It is spelled out
// so every language trims the same set (no Unicode spaces, no BOM).
const IdentitySpace = " \t\n\v\f\r"

// AgentFromIdentity reads the agent any identity names: a proposal's
// `proposed_by` name, a claim's worker id, or an assistant's display name when
// minting a worker id. This is the whole contract:
//
//  1. Trim IdentitySpace from both ends.
//  2. An identity containing `/` is a worker id `<agent>/<model>/<session>`
//     (`claude-code/claude-opus-5/9a11d0c2`). Its first path segment, as is,
//     is the agent when it is a valid agent name, reported lowercase;
//     otherwise there is none (`Claude Code/x/1` names no agent).
//  3. Any other identity that is already a valid agent name is that agent,
//     lowercase and otherwise unchanged (`Pane` is `pane`, `clara.` stays
//     `clara.`), so it never splits from a delegation to the same name.
//  4. Anything else is a display name, and AgentSlug decides (`Claude Code`
//     is `claude-code`).
//
// The answer is "" when the identity names no agent.
func AgentFromIdentity(identity string) string {
	identity = strings.Trim(identity, IdentitySpace)
	if first, _, worker := strings.Cut(identity, "/"); worker {
		if AgentNameError(first) != "" {
			return ""
		}
		return strings.ToLower(first)
	}
	if AgentNameError(identity) == "" {
		return strings.ToLower(identity)
	}
	return AgentSlug(identity)
}
