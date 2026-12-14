# Agent identity rule

Tasks names an agent by a short name (`clara`, `claude-code`): a letter, then
up to 63 letters, digits, `.`, `_` or `-`, compared case-insensitively, and
never one of the clearing words `any`, `none`, `off` or `pool`. Assistants
introduce themselves by display names (`Claude Code`, `Codex`, `Cursor`) and
claim work by worker ids (`claude-code/claude-opus-5/9a11d0c2`). This rule
turns either into the agent name, so a proposal from "Claude Code" and a claim
by `claude-code/...` are the same recent target, `claude-code`.

Every repo that mints or reads these identities applies this exact rule. Tasks
implements it as `record.AgentSlug` and `record.AgentFromIdentity`
(`internal/record/agentslug.go`). Daymark's MCP layer must mint the claim
worker id's first segment with the same slug of the assistant's trusted
display name. Both repos test against
[`testdata/agent-slug/vectors.json`](../testdata/agent-slug/vectors.json);
change the rule only by changing the vectors in both.

## Slug of a display name

1. Lowercase ASCII letters `A-Z`.
2. Replace every maximal run of characters other than `a-z`, `0-9`, `.` and
   `_` with a single `-`. Spaces, punctuation, `@`, `/`, existing hyphens and
   every non-ASCII character (each Unicode code point) count as such
   characters, so `Claude - Code` and `Claude--Code` are both `claude-code`.
3. Trim leading and trailing `-`, `.` and `_`.
4. If longer than 64 bytes, cut to 64 bytes and trim the end again as in 3.
5. If the result does not start with a letter, is empty, or is a clearing
   word, the display name names no agent.

A slug is a fixed point: slugging `claude-code` gives `claude-code`.

## Agent of an identity

- An identity containing `/` is a worker id. Its first path segment, with
  surrounding whitespace trimmed from the whole id, is the agent when it is
  already a valid agent name, lowercased. It is not slugged:
  `Claude Code/x/1` names no agent.
- Any other identity is a display name and gets the slug above (`Pane` is
  `pane`).

Recent targets (`tasks delegation-targets`, `delegation_targets` in
`/api/v1/snapshot`) apply this to a proposal's `proposed_by` name (kind
`agent`) and to a claim's worker id. Identities that name no agent are left
out.

## Vectors (excerpt)

| Input | Kind | Agent |
| --- | --- | --- |
| `Claude Code` | display | `claude-code` |
| `Codex` | display | `codex` |
| `GitHub Copilot (Chat)` | display | `github-copilot-chat` |
| `Gemini 2.5 Pro` | display | `gemini-2.5-pro` |
| `wren@aerie` | display | `wren-aerie` |
| `3D Bot` | display | none |
| `Any` | display | none |
| `claude-code/claude-opus-5/9a11d0c2` | identity | `claude-code` |
| `Claude Code/claude-opus-5/9a11` | identity | none |
