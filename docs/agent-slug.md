# Agent identity rule

Tasks names an agent by a short name (`clara`, `claude-code`): a letter, then
up to 63 letters, digits, `.`, `_` or `-`, compared case-insensitively, and
never one of the clearing words `any`, `none`, `off` or `pool`. Assistants
introduce themselves by display names (`Claude Code`, `Codex`, `Cursor`) and
claim work by worker ids (`claude-code/claude-opus-5/9a11d0c2`). This rule
turns either into the agent name, so a proposal from "Claude Code" and a claim
by `claude-code/...` are the same recent target, `claude-code`.

Every repo that mints or reads these identities applies this exact rule. Tasks
implements it as `record.AgentFromIdentity`, with `record.AgentSlug` as its
display-name step
(`internal/record/agentslug.go`). Daymark's MCP layer must mint the claim
worker id's first segment with `AgentFromIdentity` of the assistant's trusted
display name. Both repos test against
[`testdata/agent-slug/vectors.json`](../testdata/agent-slug/vectors.json);
change the rule only by changing the vectors in both.

## Agent of an identity

`record.AgentFromIdentity` applies to a proposal's `proposed_by` name, a
claim's worker id, and an assistant's display name when minting a worker id.
In order:

1. Trim the ASCII whitespace set from both ends: space, tab (`\t`), newline
   (`\n`), vertical tab (`\v`), form feed (`\f`) and carriage return (`\r`).
   Nothing else is trimmed (not U+00A0, U+0085 or a BOM); a language's own
   trim function may differ and must not be used.
2. If the identity contains `/`, it is a worker id. Its first path segment,
   exactly as it stands, is the agent when it is a valid agent name, reported
   lowercase. Otherwise there is no agent: `Claude Code/x/1` and
   `Clara /x/1` name none, and the segment is never slugged.
3. Otherwise, if the identity is already a valid agent name, it is that agent,
   lowercase and otherwise unchanged (`Pane` is `pane`, `clara.` stays
   `clara.`, `claude--code` stays `claude--code`). This keeps a claim by the
   agent a task was reserved for on the same target as the reservation.
4. Otherwise it is a display name and gets the slug below.

Agent names and the slug are ASCII only: "letter" means `A-Z` or `a-z`,
"digit" `0-9`, and lowercasing touches `A-Z` alone.

## Slug of a display name

1. Lowercase ASCII letters `A-Z` (only those: U+212A KELVIN SIGN and U+0130
   are not letters here).
2. Replace every maximal run of characters other than `a-z`, `0-9`, `.` and
   `_` with a single `-`. Spaces, punctuation, `@`, `/`, existing hyphens and
   every non-ASCII character (each Unicode code point) count as such
   characters, so `Claude - Code` and `Claude--Code` both slug to
   `claude-code` (though `Claude--Code` never reaches the slug: step 3 above
   keeps it as `claude--code`).
3. Trim leading and trailing `-`, `.` and `_`.
4. If longer than 64 bytes, cut to 64 bytes and trim the end again as in 3.
5. If the result does not start with a letter, is empty, or is a clearing
   word, the display name names no agent.

Daymark mints a claim worker id as
`<AgentFromIdentity(display name)>/<model>/<session>`, and refuses to claim
when the display name names no agent.

A task reserved for an agent (`delegate --agent claude-code`) is claimable by
any worker id whose agent is that agent, compared case-insensitively:
`claude-code`, `Claude-Code` and `claude-code/claude-opus-5/9a11d0c2` all
claim it, while `codex/gpt-5/1`, `3d/x/1` (no agent) and
`claude-code-2/x/1` are refused with `reserved for claude-code`. (A worker id
with whitespace, such as `Claude Code/x/1`, is refused earlier as an invalid
worker id.) Release and
`work_ref` still need the exact worker id that holds the claim, so another
session of the same agent cannot release it.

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
| `\u212Aelvin` (Kelvin sign) | display | `elvin` |
| `clara.` | identity | `clara.` |
| `claude-code/claude-opus-5/9a11d0c2` | identity | `claude-code` |
| `Claude Code/claude-opus-5/9a11` | identity | none |
