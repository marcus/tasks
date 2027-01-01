# Conventions

This is a plain-text task system organized around **GTD** (Getting Things Done)
and **Covey's** Important/Urgent matrix. The data is a JSONL file that diffs one
task per line — greppable, git-committable, and parsed by the Go core in
`internal/`. The CLI (`tasks`), TUI (`tasks-tui`), and API (`tasks-api`) are thin
adapters over the same checked writer; the
file is **not meant for hand-editing** (see [The file](#the-file)).

## The file

Everything lives in `tasks.jsonl` (completed history sweeps into `archive.jsonl`).
Each line is one `JSON.generate`'d record — a `meta` header, a `section` (a GTD
list or a project heading), or a `task`. The tree is carried by `parent` pointers,
so there's no indentation to keep balanced and no block boundaries to infer.

Because ids, canonical key order, the `meta` line, and DFS pre-order file order
are all invariants the tooling relies on, **hand-editing is error-prone** — reach
for the CLI/TUI, which write the exact shape and validate every change. If
something ever edits the file out-of-band, `tasks check` reports any structural
breakage (see [`docs/cli-spec.md`](cli-spec.md)).

## TODO states

| State       | Meaning                                                              |
|-------------|---------------------------------------------------------------------|
| `PROPOSED`  | Inert suggestion pending explicit owner approval or rejection.       |
| `INBOX`     | Captured, not yet processed. Decide what it is and where it goes.    |
|             | Giving an item a date counts as processing: a `scheduled`/`deadline` on an `INBOX` item promotes it to `TODO` (the tooling does this automatically). |
| `TODO`      | Actionable, categorized, but not the immediate next physical action. |
| `NEXT`      | The next concrete physical action you can actually do right now.     |
| `WAITING`   | Delegated or blocked on someone/something else.                      |
| `DONE`      | Complete.                                                            |
| `CANCELLED` | Dropped, no longer relevant.                                         |

`PROPOSED` is its own lifecycle category. It is neither accepted open work nor
closed history. `INBOX`/`TODO`/`NEXT`/`WAITING` are the open states;
`DONE`/`CANCELLED` are the closed states (they carry a `closed` date).

## Record reference

One record per line. Records serialize with a fixed key order (nil/empty fields
are omitted), so a single field change is a one-line diff:

```
type id parent role state priority title tags scheduled scheduled_time deadline deadline_time recur recur_anchor lead lead_skip delegation proposed_by chain flow flow_origin weather_hold closed rejected archived archived_parent links checklist ranks body
```

```json
{"type":"meta","version":2}
{"type":"section","id":"a1b2c3d4","title":"Inbox"}
{"type":"task","id":"0f9e8d7c","parent":"a1b2c3d4","state":"INBOX","title":"Random thought","body":"Captured [2026-07-01]."}
{"type":"section","id":"b2c3d4e5","title":"Projects"}
{"type":"section","id":"c3d4e5f6","parent":"b2c3d4e5","title":"Launch the personal site","body":"Goal: site up by end of month."}
{"type":"task","id":"d4e5f6a7","parent":"c3d4e5f6","state":"NEXT","priority":"A","title":"Pick a static-site generator","tags":["@computer","important"],"deadline":"2026-07-20"}
{"type":"task","id":"e5f6a7b8","parent":"a1b2c3d4","state":"NEXT","title":"Water the plants","tags":["@home"],"scheduled":"2026-07-08","recur":".+1w","body":"- Did [2026-07-01]."}
{"type":"task","id":"f6a7b8c9","parent":"c3d4e5f6","state":"NEXT","title":"Join customer call","deadline":"2026-07-20","deadline_time":{"local":"17:00","timezone":"Europe/London"}}
```

### Record types

- **`meta`** — always line 1: `{"type":"meta","version":2}`. `version` is the
  on-disk schema version.
- **`section`** — a GTD list (`Inbox`, `Projects`, `Someday / Maybe`, …) or a
  project heading nested under one. Carries `title`, an optional `body`, and its
  `parent`. Sections never carry task fields (state, dates, priority, tags).
- **`task`** — an actionable item. Fields below.

### Fields

- **`id`** — a stable 8-hex handle (`[0-9a-f]{8}`) on **every** record. It's how
  a ref survives a retitle or a line reflow: the tooling locates a task by id
  before falling back to line + title. Preserved across edits; never reused.
- **`parent`** — the id of the containing section or task. Absent on top-level
  sections. Children are ordinary records that name their parent, so a project
  is a section (or task) with child records pointing at it.
- **`role`** — `"project"` on a section that is a project by its own marker
  (sections only). See [Sections and their lifecycle](#sections-and-their-lifecycle).
- **`state`** — one of the seven states above (tasks only).
- **`priority`** — `"A"` / `"B"` / `"C"`, optional. Ranks within a list.
- **`title`** — short; starts with a verb for actions.
- **`tags`** — a JSON array including `@contexts` (e.g.
  `["@computer","important"]`). See [Tags](#tags).
- **`scheduled`** / **`deadline`** / **`closed`** / **`archived`** —
  `"YYYY-MM-DD"` strings (no day-of-week, no `< >`). `scheduled` is the single
  available-from/start/defer-until date. `deadline` is the separate due date;
  `closed` is stamped
  when a task enters DONE/CANCELLED; `archived` is stamped on a subtree root
  when it's swept to `archive.jsonl`. **`archived_parent`** on a detached
  root records its original parent ID or `root` for a top-level item.
  Ancestors inside the archive keep their own tree links. A targeted
  [restore](cli-spec.md#restore-an-archived-task-or-section) removes the
  archive markers when the records return to the live file.
- **`rejected`** — `"YYYY-MM-DD"`, the day a `PROPOSED` task was declined by
  `tasks reject`. It is what separates a declined proposal from an ordinary
  cancellation, which `CANCELLED` alone cannot express, and it is only ever
  valid on a `CANCELLED` task: any write that leaves that state drops it. The
  marker is what `tasks list --rejected` selects on and what `tasks unreject`
  requires; see `docs/cli-spec.md`.
- **`scheduled_time`** / **`deadline_time`** — optional time metadata owned by
  the matching date: `{ "local": "HH:MM", "timezone": "Area/Location", "fold": 1 }`.
  Omitting `timezone` makes the time floating in the configured evaluation zone.
  A fixed value stores a full IANA zone. `fold: 1` selects the later instant
  during a daylight-saving overlap and is omitted otherwise. These objects
  never appear without their matching date.
- **`flow`** stores a template graph and current step on an open leaf task.
  **`flow_origin`** records the original task ID as `flow_id` and template key
  as `step_id`, retained on terminal and closed tasks. Open instances sharing
  this pair count toward the template's `max_open`. A **`weather_hold`** pairs
  a numeric city ID and condition with an ordinary `defer` marker and start
  date. See [follow-up tasks](cli-spec.md#follow-up-tasks).
- **`chain`** holds `{"next_id":"bbbbbbbb","delay_days":3,"active":true,"repeating":true}`
  in that order. Earlier markers without `repeating` mean true. At least two
  distinct open leaf tasks form a loop or a one-time sequence. Exactly one step is active and may have a scheduled start. All
  others are undated and carry the `defer` tag. A step cannot also have a
  deadline, recurrence, lead window, delegation, close or rejection marker.
  In a loop, completion records a note, puts the task on hold and removes
  its start and time. In a one-time sequence it closes the task and detaches
  it. The terminal marker omits `next_id`, carries zero delay and detaches
  when that step starts. Every handoff schedules the successor on the local
  completion date plus the outgoing delay in calendar days. See
  [the CLI contract](cli-spec.md#task-chains).
- **`recur`** — a recurrence schedule on a dated task, in one canonical
  spelling: an org-style interval cookie (`.+1w`, `++1m`, `+2d`) or a calendar
  schedule (`w:mon,wed`, `m:15`, `y:07-04`). Never on a `PROPOSED` task:
  recurrence is a schedule for accepted work, and completing a recurring task
  rolls it forward rather than finishing it, so the shape names an occurrence
  nothing can act on. `check` refuses it. See [Recurrence](#recurrence).
- **`lead`** — an optional lead-time window on a dated task: a positive count
  and a unit — calendar (`3w`, `2d`, `1m`, `10y`) or the clock unit `h` (`5h`). The task is hidden until that
  span before its anchor. See [Lead time](#lead-time).
- **`lead_skip`** — internal bookkeeping: the anchor date whose occurrence
  `activate` already released early. Written only by activation, retired by any
  anchor edit or recurrence roll, and never typed by a user or exposed on the
  HTTP wire.
- **`delegation`** — optional object naming who holds the next action; absent
  means not delegated. See [Delegation](#delegation).
- **`proposed_by`**: optional object recording who proposed the task:
  `{"name":"Wren","kind":"agent"}`. `name` is a display name (trimmed, one
  line, no control characters, at most 200 characters); `kind` is `agent` or
  `human`, the delegation vocabulary, and is omitted when unknown. It is set
  only when a `PROPOSED` task is created (`tasks propose --by`, or
  `proposed_by` on `POST /api/v1/tasks`) and never edited after. It is
  provenance, so approve, reject, unreject, archive and restore keep it. Never
  on a section. Unknown members are `check` warnings and kept on write. An
  older Tasks treats the whole key as unknown: a warning, kept on write, so
  `reads_since` does not move. Sync merges it by the ordinary field rule.
- **`checklist`** — optional ordered array of checklist items
  ([ADR 0018](adr/0018-structured-checklists.md)): an entry
  `{"title": "...", "done": true, "note": "..."}` (`done`, `cancelled` and
  `note` optional; `cancelled` means dropped, never with `done`) or a heading `{"heading": "..."}` that groups the entries after
  it. Absent when empty; never on a section. Unknown keys inside an item are
  warnings and kept on write. `tasks migrate checklists` moves legacy
  `- [ ]`/`- [x]` body lines here (clients run it once per device); after
  that the body is only prose.
- **`ranks`** — optional object giving the task its own place in views that
  are ordered apart from the file ([ADR 0019](adr/0019-list-order.md)), such
  as a client's Today or a saved list: a view key (1–100 of `a-z0-9:-`, e.g.
  `"today"` or `"smart:<uuid>"`) maps to a rank of 1–64 base-62 digits
  (`0-9A-Za-z`, not ending in `0`) that sorts bytewise. Written sorted by
  view, absent when empty, never on a section. Set it with `tasks order` or
  `POST /api/v1/views/{view}/order`, never by hand; file order is unchanged.
  Merges and sync combine it view by view, and a view two devices both moved
  takes the newer side's rank without a conflict.
- **`body`** — free-text notes as a single `\n`-joined string; omitted when
  empty. Notes, links, and context live here. A task brought in by `tasks
  import` starts with `Imported [YYYY-MM-DD] from <format> (source <id>).`,
  the body-line counterpart of a capture's `Captured [date].`. That line is
  how a later import of the same file recognises the task. A parent that
  was brought along as a container, with its title only, has the same line
  ending `… (source <id>) as a container, with its title only.` until a
  later import fills it in, and a project brought along the same way has
  `Imported [YYYY-MM-DD] from <format> as a container, with its title
  only.` as the first line of its `body`; see
  [Importing tasks from other apps](import-format.md#source-identifiers).

### Hierarchy and order

The tree lives in the `parent` pointers, and **file order is DFS pre-order** — a
record's whole subtree is the contiguous run of lines beneath it, and sibling
order is line order. The linter (`tasks check`) enforces this, so the store never
has to infer structure by scanning.

### Keys and values a newer Tasks wrote

A list can be shared by engines of different ages, so an older engine meets
what a newer one stored in two ways:

- **A key it doesn't know** is a `check` warning and is kept on write
  ([ADR 0018](adr/0018-structured-checklists.md)).
- **A value it can't parse in a field it knows** is, for the open grammars
  `recur` and `lead`, a warning when it is well-formed: a non-empty JSON string
  of letters, digits and `.+-:,;/_@=*~!`, at most 128 bytes. The value is kept
  on every write this engine makes (decoded; JSON escapes may be normalized); the task behaves as if the field were absent for scheduling (no
  roll, no lead); writes to other tasks and to the task's other fields go
  through. A write that would change the value, or complete a task that repeats
  by it, is refused with "written by a newer Tasks; upgrade Tasks to ...". Any
  other unparseable value (wrong type, blank, padded, spaces, control
  characters) is corruption and an error. Dates, times, states and other closed
  vocabularies never degrade this way; changing their spelling is a schema
  version change. See [ADR 0020](adr/0020-newer-values-in-known-fields.md).

`tasks version --json` and the API's `/meta` publish `reads_since`: the oldest
Tasks release that reads everything this engine writes (1.22.0 today).

## Tags

### Contexts (GTD) — where/how you can do it
`@computer` `@email` `@calls` `@office` `@home` `@errands`
`@online` `@team` `@waiting`

Contexts (the `@`-prefixed tags) answer "what can I actually do given where I am
and what's in front of me?"

### Covey matrix — importance × urgency

The tooling computes each task's quadrant from two axes:

- **important** — priority `A` or `B`, **or** the `important` tag.
- **urgent** — a `deadline` within the next few days (default 3; overdue counts),
  **or** the `urgent` tag. A `scheduled` start date alone is *not* urgent.

|                    | urgent            | not urgent           |
|--------------------|-------------------|----------------------|
| **important**      | **Q1** — do now   | **Q2** — schedule/invest (the sweet spot) |
| **not important**  | **Q3** — delegate/minimize | **Q4** — eliminate |

So raising a task to `A`/`B` and giving it a near deadline moves it toward Q1
with no extra tagging. The `important`/`urgent` tags remain as explicit overrides
for what the derivation misses — e.g. `urgent` on something with no near deadline,
or `important` on a task you deliberately keep at low priority.

The urgency window is configurable: `urgent_days = N` in `~/.config/tasks/config`, or
the `TASKS_URGENT_DAYS` env var.

## Dates and times

- `scheduled` — when the task becomes available to *start* / work on.
- `deadline` — the separate value for when it's due.
- All dates are ISO `"YYYY-MM-DD"` strings. The CLI/TUI accept fuzzy input
  (`fri`, `+3`, `07-15`, `tomorrow`, `aug 1`, `next month`, `two weeks`, `in two
  weeks`, `two weeks from now`, `2d`, `2w`, `2m`, `2y`; see `docs/cli-spec.md`
  for clock-relative units, the full grammar, and the `date_order`
  config for month/day-first preference) and write the canonical form.

Without a time, `scheduled` releases at the start of its local calendar date
and `deadline` remains on time through its whole date. A time without a zone is
floating. A time with `--timezone Europe/London` is fixed to that IANA zone and
keeps the same instant when the display zone changes. Nonexistent local times
in daylight-saving gaps are rejected; a fold defaults to the earlier instant
unless `--fold later` is selected. Precision is one minute.

A future `scheduled` value removes the task from active views until its exact boundary;
it does not make the task urgent. The semantic `defer` tag means **On Hold
indefinitely**, not a dated deferral. Effective availability is ancestor-aware:
an On Hold or future-scheduled parent also hides its descendants. Use
`defer <ref> <date-or-date-time>` for a timed release, `someday <ref>` for an indefinite
hold, and `activate <ref>` to make the task available now. None of those moves a
`deadline`.

Timed deadlines affect overdue state and ordering. They do not create reminders
or notifications.

## Recurrence

A task *recurs* when it carries a `recur` schedule alongside a
`scheduled`/`deadline` date. The stamp on the task **is** its next occurrence;
the schedule only says how that stamp advances on completion, so nothing is
materialized ahead of time. One scalar field holds two stored shapes:

- **Interval cookies** — `.+1w`, `++1m`, `+2d`. The prefix sets what the interval
  is measured from on completion: `+` fixed (one hop from the stored date), `++`
  catch-up (repeated until strictly future), `.+` from-completion.
- **Calendar schedules** — `w:mon,wed`, `2w:mon`, `m:15`, `m:last`, `m:2tue`,
  `y:07-04`, `y:11:3thu`, `y:02-01,03-01`. These advance to the next matching calendar date and
  take only two prefixes: bare (the default) means the next match after today,
  `+` means the next match after the stored date.

The optional `recur_anchor: "scheduled"` makes the start date drive the repeat
when present. Without it, the deadline drives the repeat when present, otherwise
the start date does. With both dates, the other date keeps its calendar-day offset
from the anchor, including its time and time zone. From-completion intervals use
the anchor's local completion date; fixed/catch-up intervals and calendar schedules
use that same anchor with their usual rules. For example, start 2026-12-06,
deadline 2026-12-07, `.+1m`, completed December 6 returns on January 6 with a
January 7 deadline when the start anchors it. The field goes with `recur`;
clearing recurrence or its last date clears `recur_anchor`. Only `"scheduled"` is
stored; the default deadline choice is omitted. Every date, repeat or anchor
edit is checked against the anchor the task ends up with, so clearing the start
date of a start-anchored repeat is refused when the repeat can't reach an
occurrence from the deadline.

Older engines (before 1.22.0) don't know the key. They keep it on write and
roll such a task by its deadline, as they always have; that difference is
accepted rather than prevented. An older engine that clears the repeat keeps
the key it doesn't know, so a `recur_anchor` without `recur` is a `check`
**warning**, never an error. It is ignored, and this engine's next edit of
that task drops it, so a repeat set later is not anchored by a choice nobody
made for it.

Values are stored canonical, so two inputs meaning the same schedule store
identically; writes accept friendly intervals and natural calendar phrases too.
Completing a recurring task rolls its date forward and **leaves it open** (no
`closed`), appending a `- Did [date].` line to the body and unchecking every
`checklist` entry (and any legacy `- [x] ` body line); subtasks keep their own
state. See `docs/cli-spec.md`
for the full grammar, input forms, and edge-date rules.

## Lead time

A dated task can carry a `lead` span saying how long before its occurrence date
it should become visible. The **anchor** is the task's `deadline` if it has one,
otherwise its `scheduled` date — the same precedence a recurrence roll uses — and
the window opens at midnight of `anchor - lead` in the anchor's own effective
zone (the reader's, when the anchor carries none). A clock span (`5h`)
instead measures a real duration back from the anchor's own instant, so it opens
partway through a day; `m` always means months, never minutes.

A lead **replaces** the task's own available-from gate rather than joining it, so
a lead never sits beside a two-date window; that shape is refused at write time,
from either direction. Clearing the last date clears the lead with it, exactly as
it already retires a `recur` cookie — a lead is an intent about a date and cannot
outlive the last one. There is no state rule: a lead rides with the dates, so a
proposal takes one on the same terms it takes a deadline. (The `deadline` + `scheduled` pair, whose
offset a recurrence roll preserves, remains the way to express a runway that must
move with the occurrence *and* stay separately visible.)

Nothing else about availability changes: a lead-gated task is timed-unavailable
like any deferred task, reports `availability_reason: "scheduled"`, and an own or
inherited indefinite hold still outranks it. An ancestor's lead gates its whole
subtree. `activate` releases exactly one occurrence by stamping `lead_skip` with
the current anchor; the next roll or anchor edit retires the stamp and the window
comes back. For a task with no lead, including a recurring one, `activate` keeps
its long-standing meaning of clearing a future available-from date. See `docs/cli-spec.md` for the input forms and the refusal rules.

## Delegation

A task you have handed off carries one optional `delegation` object naming who
holds the next action. Absent means not delegated; there is no neutral value.

```json
{"type":"task","id":"e5f6a7b8","state":"WAITING","title":"Renew office lease","delegation":{"kind":"human","status":"delegated","assignee":"pat@example.com","at":"2026-07-27T18:04:11Z"}}
{"type":"task","id":"f6a7b8c9","state":"TODO","title":"Compare CRDT libraries","delegation":{"kind":"agent","mode":"research","status":"claimed","assignee":"claude-code/claude-fable-5/313cf82e","at":"2026-07-27T18:04:11Z","work_ref":"https://example.com/brief","note":"Compare only Go libraries. Write the recommendation into the task body."}}
{"type":"task","id":"a7b8c9d0","state":"TODO","title":"Find the passport renewal form","delegation":{"kind":"agent","mode":"research","status":"ready","at":"2026-12-14T18:02:11Z","note":"Link the official form.","agent":"clara"}}
```

- **`kind`** — `human` (a person, identified by an email address) or `agent`
  (the agent pool).
- **`mode`** — what KIND of delegation this is, and therefore the authority the
  receiver has: `refine` (improve the task), `research` (investigate and
  recommend), `implement` (do the work). Required for the agent pool,
  **for a named `agent` it may be the built-in word `open`** ("agent decides":
  the agent chooses how far to go), and **optional for a human**: who holds the work and what kind of delegation it is are
  orthogonal facts. Only the owner sets or widens it. The vocabulary is the
  built-in set above unless `delegation_modes` in `~/.config/tasks/config` says
  otherwise (`off`/`none`/`clear`/`release`/`open` are reserved — `release` is a
  verb, `open` is the built-in "agent decides" mode, and the others clear a work
  reference or a note, so a mode spelled like one would
  make an instruction and a mode indistinguishable where both are written); it is carried as a value on the store and the checker
  (`store.Options.Modes`, `check.Options.Modes`, defaulting to
  `record.BuiltinModes()`), never as process-wide state read behind a caller's
  back, which is why two stores in one process can hold different vocabularies.
  The stored key stays `mode` — the concept is called *mode* everywhere, in the
  file, the CLI, the docs, and the UI.

  **A stored mode outside the active vocabulary is a warning, not an error.**
  Which words are listed is a SETTING, and settings change: a user edits
  `delegation_modes`, or a file arrives from a machine configured differently.
  Validation therefore asks two separate questions of a stored `mode`. Its
  SHAPE — a lowercase word (`[a-z][a-z0-9_]*`) — is schema, and a violation is
  an error. Its MEMBERSHIP is configuration: a well-shaped mode the active
  vocabulary does not list loads, shows, and checks, and `check` reports it as a
  warning naming the configured set. Nothing about it invalidates the file or
  makes the store unwritable. Writing such a mode is still refused — the
  leniency is about records that already exist, not about new ones.
- **`status`** — `delegated` (human), `ready` (agent, unclaimed), `claimed`
  (agent, held by one worker).
- **`assignee`** — the person's email (address-shaped: non-empty local part,
  one `@`, dotted domain), or the holding worker id
  (`<harness>/<model>/<session-id>`) while claimed. Both are bounded at 200
  characters and reject Unicode whitespace and control/escape characters.
- **`at`** — UTC timestamp of the last status transition.
- **`work_ref`** — optional single reference to where the work lives: a ticket,
  PR, research brief, or agent session; one line, at most 500 characters. More
  detail belongs in the body.
- **`note`** — optional briefing for whoever receives the delegation: how to
  work on it, where the work should land, what to avoid. Free text, at most
  **2000 characters** (about 300 words — room for a real briefing, four times
  `work_ref`'s single URL, and still short enough that one JSONL line stays
  greppable and diffable; anything longer is task content and belongs in the
  body). Paragraphs are allowed — newlines are escaped by JSONL — but every
  other control character is refused at the schema boundary, because the note
  is rendered raw by the surfaces that show it. It is the **last** key in the
  canonical order before `agent`, appended after `work_ref`, so a record
  written before notes existed re-emits byte for byte.
- **`agent`** (Tasks 1.26): optional, only on `kind: agent`: the named agent
  the task is reserved for. Grammar `[A-Za-z][A-Za-z0-9._-]{0,63}` (no `@`;
  `any`, `none`, `off` and `pool` are reserved), compared case-insensitively
  and stored as written. A `ready` marker with `agent` may be claimed only by a
  worker whose id matches it; a claim keeps it beside `assignee` as provenance,
  a release keeps it, `undelegate` removes it. A `delegate` that does not name
  an agent keeps it; naming `any` clears it; handing the task to a person drops
  it. A recurring rollover carries it forward with the mode. It is a member of
  the one atomic marker, so the multi-device merge treats it like every other
  member and adds no rule. A claimed marker whose `assignee` differs from
  `agent` is **not** an error: an older writer may have claimed it.

  `agent` was appended after `note`, which is exactly where a Tasks before 1.26 emits it
  as an unknown member it preserves, so an old and a new writer produce the
  same bytes, and an older `check` reports it as a warning rather than an
  error. An older writer is not a full participant, though: its `delegate`
  rebuilds the marker from the fields it knows (dropping `agent`), and its
  `claim` ignores the reservation. A reservation is enforced only when every
  writer of the library runs 1.26 or later; the read floor does not move.

  `open` is valid only on an agent delegation with `agent` set (an error on
  the pool or on a person), is accepted whatever `delegation_modes` says, and is
  reserved so no configured vocabulary may list it. It is a mode word rather
  than a missing `mode` because a Tasks before 1.26 refuses an agent marker
  without a mode, and with it every write to the library, while it only warns
  about a well-shaped mode outside its vocabulary. Such a release cannot make
  its own delegation writes (claim, note, work reference) on an `open` task, as
  it checks the marker it writes against its vocabulary; its other writes and
  `undelegate` work.

- **`progress`** `{text, at, worker, claimed_at}`, **`result`** `{summary, at,
  worker, claimed_at}` and **`sent_back`** `{note, at}` (Tasks 1.29): what is said while work is handed over and back.
  Agent delegations only. `progress` is one line of at most 200 characters,
  the other two at most 2000 with paragraphs, all under the `note`'s control
  character rule.

  There is **no new status**. A result on a claimed marker of an open task *is*
  the awaiting review state, and `status` stays `claimed`. `progress` and
  `result` name the claim they were written under, `worker` and `claimed_at`
  being the marker's `assignee` and `at` at the time, and count only while the
  marker is held by exactly that claim. `sent_back` counts on any agent marker. Anything else is
  left over from an older writer, is published nowhere, and goes with the next
  delegation write. A member that is not the object described is a `check`
  warning and treated as absent, never an error: a bad progress line must not
  make a library unwritable.

  **`round`** is a whole number, absent when 0: how often the owner ended a claim
  and kept the delegation. A send back and the accepted occurrence of a
  recurring task each add one, and a restated delegation keeps it. It exists for
  the multi-device merge only and is published nowhere.

  `progress` is display data. It is not in the task's revision, does not move
  `updated` and makes no undo step. The library revision does change, because
  sync compares exact bytes; every other check of a library revision a caller
  holds still accepts the one from before the line.

  A Tasks from 1.22 to 1.28 keeps the members on ordinary writes, but its
  claim, work reference and briefing writes turn each object into a string
  holding that object's JSON. Both spellings are read as the same value, and
  the next write here restores the object.

  Canonical order is `kind, mode, status, assignee, at, work_ref, note, agent,
  progress, result, sent_back, round`. Each release appends, for the reason given
  under `agent`.

Nested keys this binary does not know are round-tripped rather than dropped and
reported by `check` as a warning, so a record written by a newer binary
survives a claim or release here.

`tasks delegate <ref> --to <email>` sets WAITING, because that is exactly what
WAITING means. `tasks approve <ref>... --delegate <mode>` (or `--to <email>`)
approves and delegates in one write: every decided task lands in TODO, the
roots of the decision carry the marker, and a root handed to a person lands in
WAITING unless kept. Agent delegation and claims never change state, with one
exception: replacing a *person* with the agent pool on a task that is WAITING
*because* of that person returns it to TODO. `claim` is atomic, so exactly one
worker ever holds a task. Completing or cancelling a task clears an unclaimed
marker (nothing happened yet) and keeps a claimed or human one verbatim — that
is how "who did it, and where" survives into the archive. Completing a
*recurring* task instead rolls the standing intent forward onto the next
occurrence — mode or person retained, always unclaimed, fresh `at`, no
`work_ref`.

The `note` travels with the delegation it briefs: a same-kind re-delegation (a
mode change, a different person) keeps it along with `work_ref`; replacing a
person with the agent pool or the reverse drops both, because that is a
different delegation. The **`mode` is not retained** the same way — it is
restated by every delegate write, so re-delegating without naming one leaves
the task with no mode. That is deliberate: the mode is the substance of the
instruction, and inheriting it silently would let a task drift into an
authority nobody asked for, where an inherited briefing is at worst stale text
a human reads. Clearing the note removes the key rather than storing an empty
string — absent means "no briefing", as everywhere else in this schema.

A note write **restamps `at` on a `delegated` or `ready` marker**, unlike a
`work_ref` write, which never restamps. `at` is what the multi-device merge
orders competing owner intent by, and a note is owner intent an agent will
execute; if note edits kept the delegation's original stamp, two devices
editing a note would always tie and fall through to the byte tiebreak, so
clearing a stale briefing could lose to an older edit. A `work_ref` is a URL
rather than an instruction, so its asymmetry is intentional rather than an
oversight.

On a **`claimed`** marker a note write leaves `at` alone, because there `at`
means *when the claim was taken*: it names the claim, and two claims are ranked by the
earlier one. Both copies then stay one claim, whose members merge like any
other field, so a briefing written on one device reaches the other.

Across devices one total order picks the marker: a removal (`undelegate`) absorbs
everything, a task closed with a waiting result keeps that result, then the
higher `round`, a `claimed` marker over a non-claimed one, the earlier of two
claims, and the later of two non-claims. Two copies of one claim merge member by
member. See `docs/cli-spec.md` for the full rule and its consequences.

## Links

Tasks may store an ordered `links` array of formal `{url, label?}` objects.
Use `tasks link add <ref> <url> [--label TEXT]` and `tasks link rm <ref> <n|url>`
to edit it; the index is within the formal list only. Empty formal lists omit
the field, URLs must be HTTP(S), duplicates are refused, and tasks may carry at
most 50. Sections never carry links.

Body notes routinely reference other systems — a Slack thread, a Jira ticket,
a PR, a doc. Three derived forms, all recognized by the tooling (`tasks links`,
`show`, `open`, the TUI's `o`):

```
Context in [[https://acme.slack.com/archives/C042/p1719][the incident thread]].
Ticket: https://acme.atlassian.net/browse/OPS-1234
Or, with link.jira configured: jira:OPS-1234
```

- **Org-style links** `[[url][label]]` when a label helps.
- **Bare URLs** when it doesn't.
- **Shorthands** (`jira:OPS-1234`, `gh:acme/app/pull/412`) for systems you
  reference constantly — configure `link.<name> = <url template with %s>` in
  `~/.config/tasks/config` and descriptions stay terse; the tooling expands
  them everywhere.

Prefer a link over a prose description of where something lives — links are
listable, openable (`tasks open <ref>`, `o` in the TUI), and survive rewording.
The openable set is formal links first, then title and body links, deduplicated
by URL; a later body label upgrades an unlabelled formal row without moving it.

## Projects

Anything requiring more than one action is a **project**. Model it as a `section`
with sub-action children (child records naming the project as their `parent`):

```json
{"type":"section","id":"c3d4e5f6","parent":"b2c3d4e5","title":"Promotion recommendation","body":"Goal: line up a Sr. Director to recommend me for promotion."}
{"type":"task","id":"d4e5f6a7","parent":"c3d4e5f6","state":"NEXT","title":"Reach out to Derrick to feel out a recommendation","tags":["@calls","important"]}
```

GTD rule of thumb: every active project should have at least one `NEXT` action, or
it's stalled.

### Sections and their lifecycle

What a section is follows from its title, its parent and its `role` marker,
decided in one place (`internal/outline`) for every reader and writer:

- **Top-level sections.** The first one titled `Projects` is the **Projects
  heading**; `Inbox` is the Inbox; `Next Actions`, `Waiting For`,
  `Someday / Maybe` (and their short forms) are saved lists; every other
  top-level section is an **area**, an ongoing responsibility.
- **Projects.** A child of the Projects heading is a project, with or without a
  marker. A child of an area is a project when it carries `"role":"project"`;
  an unmarked one is a plain list inside the area. Anything nested deeper is a
  sub-list. Projects do not nest.
- **The marker is sticky.** A section gains `"role":"project"` when it first
  needs explicit identity: created in an area (`project create --in-area`),
  placed (`project place`), or imported as `kind: "project"` where a project
  lives. No move, placement, archive, restore or merge removes it; a marked
  project moved back under Projects keeps it. An older build keeps the key on
  write and shows an area project as a list inside its area.
- **Titles.** Projects (wherever they live) and areas share one namespace:
  titles are unique across the library, case-insensitive. Create, rename,
  place, restore and import refuse a collision; an import of a finished
  project's name starts a fresh one beside it.
- **Review ownership.** A task is reviewed under its nearest enclosing project,
  else the top-level section it sits in; never both. An area's rollup, its
  Projects-tab body and its closed count stop at its projects, and an area is
  never stuck.
- **Areas.** An area is never completed or cancelled. Archiving one that holds
  any project is refused, with `--force` too; move the projects out or archive
  them first. A closed area (older data) still shows its projects but takes no
  new ones.
- **Renames.** Renaming a top-level section to `Projects` is refused while a
  Projects heading exists, or while none does and it has children; renaming
  one that holds projects to a saved-list title is refused.
- **Restore.** An archived marked project returns under its area when that area
  is live and open, otherwise under the Projects heading.
- **Merge.** Both sides moving one section to different parents is a conflict
  for a person; a side deleting `role` loses to one keeping it. A Git merge,
  sync merge or sync fast-forward whose final tree would leave a marked project
  outside an area and the Projects heading, or add a colliding project or area
  title pair, is a conflict for review; existing duplicates are left alone.

## Weekly review

The GTD habit that keeps this trustworthy: once a week, empty the inbox, mark done
items `DONE`, make sure every project has a `NEXT`, and scan `WAITING` / `Someday`.
