# 0019: Values a newer Tasks wrote in a field this one knows

Status: accepted (2026-12-14, tasks GH #41, daymark GH #42)

## Context

ADR 0018 settled what an older engine does with a key it doesn't know: a
`check` warning, kept on write. A new value in a key it does know had no such
path. When `recur` learned `y:07-04,12-25`, every older engine called the whole
file invalid, refused every write to every task, and the 1.19 API answered 503
on reads. A host that bundles a newer engine (Daymark) could lock every other
client of a shared list out of it, with a message that said "invalid" instead
of "a newer Tasks wrote this".

Value grammars will keep growing, so the rule has to be in the engines that
ship before the next widening.

## Decision

### Newer versus corrupt

A value in a known field is **newer** when all of these hold:

1. The field has an open grammar: `recur` or `lead`.
2. It is a JSON string, non-empty, at most 128 bytes.
3. Every byte is an ASCII letter or digit or one of `.+-:,;/_@=*~!`: the token
   alphabet stored cookies and spans use, plus the separators a grammar is
   likeliest to grow with. No whitespace, no control characters, no non-ASCII.
4. This engine's grammar rejects it.

Anything else that fails the grammar is **corrupt**: a number, array, object or
`true`; a blank or padded string; a phrase with spaces (stored values are
canonical tokens, never the friendly input); a control character; an
over-long value. Corruption stays an error, exactly as before.

Dates (`YYYY-MM-DD`), the `_time` objects, states, priorities and the other
closed vocabularies are **not** covered. They are fixed spellings, and their
meaning reaches sorting, views and the archive, where "behave as if absent"
would be wrong. Widening one of those is a schema change, which the meta
`version` gates (see The schema version gate in `docs/cli-spec.md`).

### What an engine does with a newer value

- `check` reports a **warning** naming the field and value and saying a newer
  Tasks wrote it. `tasks check` exits non-zero only for errors, so a list with
  only newer values checks clean. Reads on every surface work; the API answers
  200.
- For scheduling the task behaves as if the field were absent: a newer `recur`
  does not roll, a newer `lead` does not hide the task. `show` says so.
- The record is kept **byte for byte** on every write.
- Writes to other tasks, and writes to this task that leave the field alone
  (title, priority, notes, moving its date), are allowed.
- A write that would **change** the value is refused with "`<field> "<value>"`
  on this task was written by a newer Tasks; upgrade Tasks to change it". That
  includes clearing it, replacing it, `undate` (which retires a repeat whose
  last date goes) and a parent's DONE cascading into it.
- **Completing** a task that repeats by a newer cookie is refused too ("upgrade
  Tasks to complete this task"): this engine can't roll it, and closing it would
  end a series the newer engine still repeats. Cancelling is allowed; it ends
  the series on purpose in either engine. Deleting or archiving the task is
  allowed; neither changes the field.
- A newer `recur` is still a recurrence: a PROPOSED task may not carry one.

The refusal is one check in the store's shared commit path
(`check.NewerValueProblem`), so every mutation on every surface gets it, and
the CLI prints it beneath the command's own failure line.

### Naming the version a reader needs

`buildinfo.ReadsSince` is the oldest Tasks release that reads everything this
engine writes. `tasks version --json` and `GET /meta` publish it as
`reads_since`. Bump it in the same change that widens what the engine stores
(a new recur or lead spelling, or a key an older engine can't tolerate), naming
the release that will carry the change, and cut that release before or with
any host that bundles the engine. It starts at `1.22.0`, the first release with
this ADR and with the multi-date yearly repeat.

## Consequences

- Engines from 1.22.0 on survive the next widening of `recur` or `lead`
  without help. Engines up to 1.21.0 still lock out the whole list; only a
  release, and a host warning before it stores such a value on a shared list
  (daymark GH #42), helps them.
- Two tests that used `"lead":"nonsense"` as a corrupt value now use
  `"three weeks"`; `nonsense` is a plausible newer span under this boundary.
- A genuinely mistyped token that happens to fit the alphabet (`.+1q`) now
  warns instead of erroring. Every write path still validates what it stores,
  so only a hand edit or a foreign engine can produce one, and the warning
  names it.
