# 0019: A view's own task order

Status: proposed (2026-12-13), for Marcus's approval

## Context

A task's place in the file is structural: DFS pre-order under its parent,
which is what Inbox, Outline and a project list. [ADR 0009](0009-anchor-relative-task-placement.md)
moves a task within that order.

Daymark's other lists mix tasks from many projects: Today, Upcoming, Next,
Anytime, Someday, Waiting, Delegated, Routines and saved smart lists. In those
lists "List Order" is the file order filtered, so two neighbours can belong to
different projects. Dropping a task between them would have to refile it into
the other project, so Daymark refuses every drag there. People coming from
apps such as Things expect to arrange Today by hand without changing which
project a task belongs to.

## Decision

A task record gains one optional field, `ranks`, between `checklist` and
`body` in the canonical key order. It maps a **view key** to a **rank**:

```json
"ranks": {"anytime": "F", "smart:550e8400-e29b-41d4-a716-446655440000": "0V", "today": "V"}
```

- A view key is the client's name for a list: 1 to 100 of `a-z`, `0-9`, `:`
  and `-`, starting with a letter or digit. It has no underscore, so a client
  that decodes keys from snake case can't rename it. The store gives the key
  no meaning and computes nothing about which tasks the view shows.
- A rank is 1 to 64 base-62 digits (`0-9A-Za-z`) that doesn't end in `0`. Ranks
  compare bytewise, which for these digits is numeric order of the fraction
  `0.d1d2…` they spell, so a rank can always be made between any two.
- An empty map is absent, like any empty field. Members are written sorted by
  view. Sections may not carry the field. `tasks check` refuses a value that
  isn't an object, a bad view key, and a bad rank.
- Older engines treat the field as an unknown key: a warning, kept on write.

### Writing an order

`POST /api/v1/views/{view}/order` with `{"task_ids": [...], "store_revision":
"…"}`, and `tasks order <view> <ref>…`, rank the listed live tasks in the view
so that, sorted by their rank there, they follow the list. The tasks on a
longest strictly increasing run of their current ranks keep them. Every other
listed task gets a rank strictly between its nearest kept neighbours, spread
by halving the interval, so moving one task rewrites that task alone. If a
rank would grow past 64 digits, the whole listed sequence gets fresh, evenly
spread ranks instead. Unlisted tasks are never touched.

A list already in that order writes nothing and adds no history step. Any
other write is one atomic, undoable step labelled `order view: <view>`. The
optional store revision pins the write to the list the caller saw, as a
placement pin does, and a stale one is the same 412. One request lists 1 to
5000 distinct live task ids; a section, an archived task, an unknown id or a
repeat is a 422 on `task_ids`.

`DELETE /api/v1/views/{view}/order` and `tasks order <view> --clear` remove the
view's rank from every live task.

### How a client shows a view

Within each group of a view in list order, tasks with a rank in the view come
first, in rank order, ties in the view's existing order. Tasks without one
follow in the view's existing order. A list nobody has arranged therefore
looks as it did before this field, and a task that later joins the view, such
as one scheduled for today, appears after the arranged ones.

When a task is dropped, a client sends the group's new order only up to the
last task that is either ranked or the one moved: the tasks after that are
unranked and already follow in the order shown. Moving a task near the top
of a long unarranged list therefore ranks a few tasks, not the whole list.

## Consequences

- Ranks are part of the **location** component of a task's revision, not its
  own fields, so a reorder doesn't make a field edit or an anchored placement
  sent with the task's old revision stale. A delete and a legacy move without
  an anchor compare the location component, so after a reorder they need the
  task's current revision, as after any sibling move. A store revision pin
  covers every write, a reorder included. A task without ranks keeps the
  revision it always had.
- Rewriting a task's rank stamps its `updated`, as any write does; the merge
  needs that to choose between two devices.
- Sync and the merge driver merge `ranks` view by view, so orders made in
  different views on two devices both survive. A view moved differently on
  each device takes the newer side's rank, by the `updated` stamp, and is not
  a conflict: neither the merge driver reports it for review nor Daymark's
  sync refuses it. Every other field edited differently on two devices still
  is one. Order is display data a person can redo by dragging again, while a
  conflict a person must resolve is a trap here. Ranks are invisible, and
  each device ranks from the ranks it already holds: dragging both to the
  same visible order still writes different ranks when they started from
  different ones, so making the edits agree can't settle it.
- A delete or an archive on one device wins over a reorder of the same task
  on the other, in the merge driver and in Daymark's sync, when the reorder
  changed nothing but `ranks` and `updated`. A reorder that came with any
  other change is an edit against a delete, as before: the merge driver
  keeps the task and Daymark's sync refuses.
- A task that leaves a view keeps its rank there and returns to the same
  place. A recurring task keeps its place in Today from one occurrence to the
  next.
- Removing a client's view, such as a deleted smart list, leaves its ranks
  behind until the client clears them with the DELETE route.
- Archiving keeps a task's ranks; restoring brings them back.
