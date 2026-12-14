# 0018: Structured checklists

Status: accepted (2026-12-13, daymark GH #3, approved by Marcus)

## Context

A task's checklist has been prose: body lines that begin `- [ ] ` or `- [x] `,
which Daymark's clients pick out of the notes. Any note line that happens to
start that way becomes an entry, entries can't carry a heading or a note of
their own, and three shapes disagree: body lines in the apps, subtasks from
`tasks-import/1`, and string arrays in follow-up templates. Agents editing a
checklist must rewrite note text byte for byte.

## Decision

A task record gains one optional field, `checklist`, between `links` and
`body` in the canonical key order. It is an ordered array of items of two
kinds:

```json
"checklist": [
  {"heading": "Before leaving"},
  {"title": "Water the plants", "done": true},
  {"title": "Lock the back door", "note": "The key is under the mat"}
]
```

- An **entry** has `title` (one nonblank line), optional `done` (true; absent
  means open), optional `cancelled` (dropped rather than done; never with
  `done`; daymark GH #36) and optional `note` (text). A **heading** has only `heading`
  (one nonblank line) and groups the entries after it until the next heading.
- An empty checklist is absent, like any empty field. Sections may not carry
  one. Unknown keys inside an item are warnings, as for delegation, and are
  kept on write.
- Older engines treat the whole field as an unknown key: a warning, kept on
  write. They keep working on a library that has checklists; they only don't
  show them.

**Notes stop being read as a checklist.** Once a task has the field, and once
each device has run the migration, `- [ ]` in the body is ordinary text.

### Migration

`tasks migrate checklists` and `POST /api/v1/migrations/checklists` move the
checklist lines of every live and archived task that has no `checklist` field
into it, in one journaled, undoable write: each body line beginning `- [ ] `,
`- [x] ` or `- [X] ` becomes an entry in order and leaves the body. A task
whose lines can't all be entries (too long, or more than 500) is left as it
was and reported, so nothing is half moved; fix it and run again.

The migration keeps no state in the library. A first design marked the meta
line, but sync and the merge driver could drop or refuse that mark, and a
mark-only write cost every library an undo step. Instead the migration is
stateless and writes nothing when there is nothing to move, and each client
runs it **once per device** (remembered on the device). A `- [ ]` line
written in notes after that is text. A task not yet migrated keeps the old
behaviour on a repeat: its `- [x]` lines are unchecked.

### Behaviour that follows the field

- Completing a recurring task unchecks every entry (and, for a task without
  the field yet, still unchecks body lines, as e6ba4d8 does). In sync, the
  side that rolled to the next occurrence keeps its checklist; a tick made on
  the old occurrence elsewhere doesn't carry over.
- A follow-up template's `checklist` strings become entries on the task it
  creates.
- `tasks-import/1` maps `checklist` entries to the field instead of subtasks,
  keeps `completed` as `done`, and accepts `{"heading": "..."}` items.
- HTTP: every task resource carries `checklist` (an empty array when absent);
  create and PATCH take `checklist` and replace it whole under the task's
  revision. CLI: `tasks checklist <ref>` lists it; `add`, `check`, `uncheck`,
  `remove` and `heading` change it; `--set-json` replaces it, for parity with
  PATCH.
- Sync merges ticks and notes item by item when both sides keep the same
  entries; any other concurrent change is one conflict, decided by the newer
  side.

## Consequences

Clients read `checklist` from the task and write it with PATCH. Headings and
per-entry notes become possible in every client. A library edited only by an
older client after migration keeps its checklists but those clients don't
show them, which is why Mac, iOS and web ship the field on the same day.
