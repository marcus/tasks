# Changelog

## [1.29.0] - 2026-12-31

### Features

- **Agents hand work in, and you accept it or send it back.** While it holds a task an agent says what it is doing with `tasks progress <ref> "<line>"`, and hands the work in with `tasks result <ref> "<summary>"`. Both take `--worker <id> --claimed-at <delegation.at>`, which name the claim they belong to. The task then waits for you: `tasks done` accepts it, `tasks send-back <ref> --note "<text>"` returns it to the same agent with your note, and `tasks list --awaiting-review` lists what is waiting. Results and notes are kept in the task's own notes. Over the API: `PUT /tasks/{id}/progress`, `PUT /tasks/{id}/result`, `POST /tasks/{id}/send_back`, `GET /tasks?scope=awaiting_review`, and `awaiting_review` on every task, under the `agent_results` capability. Progress lines make no undo step and leave a task's revision alone, also when they arrive by sync. Across devices a send back beats the claim it ended, a completed task keeps the result that was accepted, and a progress line never causes a conflict. The agent contract now asks agents to hand in a result instead of completing a delegated task themselves.

## [1.28.0] - 2026-12-16

### Features

- **One read for a list, its undo history and capabilities.** `GET /api/v1/snapshot?include=history,capabilities` (and the same over `tasks-api --stdio`, WASI and the embedded library) adds `data.history`, identical to `/history`, and `data.capabilities`, identical to `/meta`, all taken from one consistent read of the library. Daymark makes one request after an edit instead of three. Engines before this release answer `include` with 422.

### Fixes

- **Lighter edits on big libraries.** An edit now validates and checks revisions against one locked read and builds the response from the edited task, its ancestors and its subtree, with the same checks, the same six durable writes and unchanged file bytes and revisions. With 31,000 live and 70,000 archived tasks a title edit over the API went from 169 ms to 98 ms. A rollback now keeps a valid archive that another program wrote during the edit, instead of restoring the older one.

## [1.27.2] - 2026-12-15

### Features

- **A WASI build that keeps its engine between requests.** `cmd/tasks-api` can now be built as a WASI reactor that answers one `--stdio` request per call while keeping its caches, so a host such as Daymark's web app no longer starts the engine from nothing on every request. Native, embedded and the existing WASI command builds are unchanged; see `docs/api/stdio.md`.

## [1.27.1] - 2026-12-15

### Fixes

- **Much faster on big libraries.** Reading a library decodes plain lines without the generic JSON path, each file's parsed tasks and revisions are built once per content and shared by every read, an edit rebuilds only the lines it changed, and the API no longer copies the whole library per request. With 31,000 live and 70,000 archived tasks, a task edit followed by the reads Daymark makes went from 1.7 s to 0.24 s over `tasks-api --stdio` and the embedded library, and one-shot commands such as `tasks next` from 1.3 s to 0.43 s. Revisions and file bytes are unchanged (daymark GH #43).

## [1.27.0] - 2026-12-15

### Features

- **Notes on projects and areas.** `tasks project note <ref> "text"` replaces the note shown under a project or area's title, and `--clear` removes it; the API has the same as `POST /api/v1/projects/{id}/note` with `{"body": "text"}` (or `null`). Until now a project's note could only be written when it was imported. One undo step; setting the note it already has writes nothing.

## [1.26.2] - 2026-12-15

### Fixes

- **Requests stay fast on a big library.** The API, `tasks-api --stdio` and Daymark's built-in library kept no state between requests, so each one parsed, checked and fingerprinted the whole library again, and a write did that several times. They now keep the last clean parse of each file, reused only when the file's bytes are exactly the same, so a change made by another program is always seen. On a library with 31,000 live and 70,000 archived tasks a task edit over the API went from 4.4 s to 1.2 s and a full read from 1.4 s to 0.3 s (daymark GH #43). One-shot `tasks` commands are unchanged.

## [1.26.1] - 2026-12-15

### Fixes

- **Reads no longer slow down with a long logbook.** Every read worked out each task's revision by hashing its parent's whole list of children, so an area or project holding thousands of completed tasks made every command, API request and Daymark tap take seconds. Each list is now hashed once per read. Revisions are unchanged, so an `If-Match` or `--if-revision` taken from an older release stays valid. With 31,000 live and 70,000 archived tasks a read takes half as long; a further change that keeps the parsed library between requests is in progress (daymark GH #43).

## [1.26.0] - 2026-12-14

### Features

- **Approve and delegate in one step.** `tasks approve <ref>... --delegate research --agent clara` accepts a proposal and hands it on in the same change, and one undo puts it back as a proposal with no delegation. `--to pat@example.com [--delegate refine]` hands it to a person instead, and `--note` or `--note-file` adds the briefing. The task lands in To Do (a person's in Waiting, unless `--keep-state`) rather than the Inbox, because delegating is the triage. Several refs work as for a plain approve: one change, all or nothing; a proposed subtask decided with its parent is approved under it without a delegation of its own. `--done` cannot be combined with a delegation. The API takes the same as a `delegate` body on `POST /api/v1/tasks/{id}/approve` and a `delegate` member on `POST /api/v1/proposals/decisions`, over HTTP and `tasks-api --stdio`; `/meta` advertises `capabilities.approve_delegate`. An approve body with any other member is now `422` instead of `400`.
- **Send work to a named agent.** `tasks delegate <ref> research --agent clara` reserves an agent task for one agent: only clara's workers can claim it, by the bare name `clara` (in any case) or by a worker id such as `clara/claude-opus-5/9a11d0c2`, and any other worker gets `conflict: reserved for clara`, with `reserved_for` under `--json` and in the API's 409. The mode is optional for a named agent: `tasks delegate <ref> --agent clara` (or `tasks approve <ref> --agent clara`) leaves it to clara how far to go: it is stored as the mode `open` and the row reads `agent-ready (agent decides) for clara`. A pool delegation still needs a real mode, and `delegation_modes` may no longer list `open`. Restating the mode keeps the reservation, `--agent any` (or `none`, `off`, `pool`) returns the task to the pool, and handing it to a person drops it. `tasks list --agent-ready --agent clara` lists what is waiting for clara and `--agent none` the unreserved pool; reserved rows read `agent-ready (research) for clara`. The API has `agent` on the delegate body and `GET /api/v1/tasks?scope=agent_ready&agent=clara`, and `/meta` advertises `capabilities.named_agents`. The name is stored as `delegation.agent`. Older Tasks releases keep it as an unknown key, but their `delegate` drops it and their `claim` ignores it, so a reservation holds only when every writer runs 1.26 or later.
- **Configured agents and recent targets.** `delegation_agents = clara, wren` in the config file (or `TASKS_DELEGATION_AGENTS`) names agents for pickers to offer; `tasks config`, `/meta` and `/snapshot` report it, and a delegation is never checked against it. `tasks delegation-targets` lists where work was recently sent, newest first with the mode last used, from live and archived tasks; `/snapshot` carries the same as `delegation_targets`. Agents also introduce themselves: an agent that proposed a task (`proposed_by` of kind agent) or claimed one is offered too, with agent names reported lowercase.

- **One rule names an agent.** A proposer's display name, a claim's worker id and an assistant's name all come down to one agent name: "Claude Code" proposes as `claude-code`, and `claude-code/claude-opus-5/9a11d0c2` claims as `claude-code`. A valid agent name stays as written, in lowercase. A worker id's agent is its first segment, and a display name is turned into a short name. A name that comes to nothing, such as "3D Bot" or "Any", names no agent. Recent targets and reservations both use the rule, so a task reserved for `claude-code` waits for any Claude Code session, while releasing it or setting its work reference still takes the exact worker id that holds it. Daymark mints its worker ids the same way. See [Agent identity rule](docs/agent-slug.md).

### Upgrading

- **Older Tasks and "agent decides".** A Tasks before 1.26 reads a task left to a named agent (`"mode":"open"`) with a warning and keeps writing the library, but cannot claim it, rewrite its note or set its work reference. Update every writer that should take part in named-agent work to 1.26.

## [1.25.0] - 2026-12-14

### Features

- **List the tasks in one project.** (#21) `tasks list --project <ref>` shows only the tasks inside a project, an area, or a list inside one: the ones filed directly in it, in the projects and lists inside it, and their subtasks. An area lists the tasks of the projects inside it, and a project inside an area lists only that project. It works with every scope and filter. By default it lists the open tasks that are available now, as `tasks list` does, and a last line says how many more are open but held behind a start date or a hold; `--unavailable` lists those. That is why the listing can be shorter than the open count `tasks projects` shows, which includes future-dated tasks. For an area it can also be longer, because `tasks projects` counts an area's own tasks and leaves its projects' tasks to them. Add `--done` for what the project finished, `--archived` for the finished tasks `tasks archive` has since swept out of it, or `--all` for everything. Only tasks archived by v1.20.0 or later record where they were filed. Earlier ones, and ones whose former parent was deleted since, are not listed under any project or area, and a note on stderr says how many were left out. The ref is resolved as `project show` resolves it, a project inside an area included; when no project matches, a list inside a project or area is found by its title or `L<line>`. The first line names the section and its kind (`project`, `area`, `list`, `subsection`, `inbox` or `projects_root`). An unknown or ambiguous ref exits 2 with the candidates. The API offers the same read as `GET /api/v1/tasks?project=<section id>`, over HTTP and `tasks-api --stdio`, reports the unplaced archived tasks as `meta.archived_without_origin`, and `/meta` advertises `capabilities.project_filter`.

### Bug fixes

- **`project complete` and `project drop` say why they were refused.** Completing or dropping an area, or a project that still holds a chain, a flow or a weather hold, printed only "failed to complete project". The CLI now adds the reason the API gives, on the next line and in `message` under `--json`.
- **The TUI honors `time_format` for every clock.** Deadline and scheduled times in the detail panel, the agenda, row badges, the project panel and the time control were always 24-hour, so a `time_format = 12` panel could show `17:00` next to `5:46p`. They now use the configured format, as `tasks list` does.
- **An area whose work is inside its projects stays on the TUI's Projects view.** An area with no tasks of its own but a project with open work was folded into the "no tasks" tail, where it could not be selected. It now keeps its row, which says how many projects it holds, and a project filed in an area names the area on its row.

## [1.24.0] - 2026-12-14

### Features

- **Decide several proposals at once.** (#39) `tasks approve` and `tasks reject` take several refs, up to 200. `tasks approve aaaaaaaa bbbbbbbb cccccccc` accepts all three in one change, and one undo puts all three back. Add `--done` to complete them as well, or `--note` to record a reason on every rejected task. If one of them cannot be decided, none is, and the command names each task that stopped it by id and title; with `--json` it prints those ids as data. The API offers the same as `POST /api/v1/proposals/decisions`: send the action and each proposal's revision, and get back every decided task with one store revision. A refusal names every item at fault. `/meta` advertises `capabilities.batch_decisions`, and `tasks-api --stdio` carries the same request.
- **See who proposed a task.** `tasks propose --by Wren --by-kind agent` records the proposer as `proposed_by`, and `TASKS_PROPOSER` or `TASKS_WORKER_ID` supply it when `--by` is absent. `show` prints "proposed by: Wren (agent)", `list --proposed` rows say "(proposed by Wren)", the TUI details pane has a line for it, and every JSON row and the API task resource carry `proposed_by`. `POST /api/v1/tasks` takes it on a `PROPOSED` create. It stays on the task after approve or reject. Older Tasks releases keep the field and report it as an unknown key in `check`.

### Bug fixes

- **Proposals no longer take the host context.** An agent's proposal on a machine with `host_context` configured was tagged with that machine's context, such as `@home`, which says where the owner captures and nothing about the suggestion. `propose`, `capture --state PROPOSED` and a `PROPOSED` HTTP create now skip it; `--context` still tags, and HTTP `apply_host_context: true` asks for it.

## [1.23.0] - 2026-12-14

### Features

- **Reconnect after disconnecting.** A device, browser or restored backup that rejoins a library it once shared no longer fails on every task edited on both sides. Private hosts can review the rejoin: every task is classified as identical, only here, only in the library, different or blocked, and the person picks the library's or this device's version of each different task, pre-set to the newer edit. The join builds the combined library from those whole versions, refuses a combination that would be invalid and says which tasks cause it, and keeps a recovery record of both original libraries before changing a file. Moves into and out of the archive in one rejoin install in two safe steps. Undo puts this device back as it was. The frames are `review`, `join`, `restore` and `recovery`; the existing `merge` request is unchanged. See [Private library reconciliation](docs/api/private-sync.md#reviewed-rejoin-after-disconnect).

## [1.22.0] - 2026-12-14

### Features

- **Bring your tasks from another app.** `tasks import preview FILE` shows what a file would create, which fields Tasks cannot keep and which tasks you already have. `tasks import apply FILE --token …` then writes that proposal, and one undo removes it. It reads Todoist CSV, iCalendar to-dos, CSV with a header row, Markdown and plain-text checklists, OmniFocus TaskPaper outlines and a JSON interchange format for apps. Repeats are kept only when Tasks has an exact equivalent, and the preview lists the next three dates of each. The API offers the same two steps as `POST /api/v1/imports/preview` and `POST /api/v1/imports`. See [Importing tasks from other apps](docs/import-format.md).
- **Import part of a file and see where it lands.** Pass `--select` to `tasks import preview` and each item says what applying that choice does with it. A subtask chosen without its parent brings the parent along as an open container, with its title only, so it keeps its place; `--ancestors flat` leaves the parents out. The apply reports the same. Importing that parent later fills the container in: its priority, dates, tags, notes and repeat arrive, the preview names each field it sets, and one undo puts the container back. Anything you set on the container in between is kept, and the preview reports the file's value as not applied.
- **Imports say what they assume.** A Todoist time is pinned to the account's time zone and says so. A repeat that Tasks counts from the deadline and the source counted from the start date is reported with both sets of dates. A repeat on the 29th to 31st is reported as changed, because Tasks uses the last day of a shorter month and iCalendar skips it. Dates of a repeat counted from completion say they assume on-time completion. The summary of what is lost lists every reason for a field.
- **Large and hostile files cost little memory.** An import is refused the moment it passes a limit, while it is being read. An 8 MiB file over the item limit used to allocate up to several gigabytes first and now allocates at most about 50 MB. The file is read before the library is locked, so other writers do not wait, and the HTTP API reads two import requests at once.
- **Import proposals are ready for an app to show.** Every loss and warning has a stable code beside its sentence, and the sentences describe the file without naming an app. Likely duplicates are counted as tasks and projects apart. The proposal says how many of the imported tasks will be Inbox items and how many have a date and show by it instead. A `tasks-import/1` document with an untitled item, which Apple Reminders allows, imports that item as "Untitled" with its notes, dates and subtasks, as every other format does, where one blank title used to refuse the whole document. Only an item with nothing in it at all is left out, and the proposal says how many.
- CSV files are read with any of the three line endings a spreadsheet offers, including a carriage return alone. `tasks import` converts a file that starts with a UTF-16 byte order mark.
- **Refresh without the finished work.** `GET /api/v1/snapshot?closed=today` leaves out closed tasks except those closed today and those a list needs to draw open work: tasks a view names, closed parents of open tasks, and closed subtasks of open tasks. `closed=none` leaves out today's too. On a library that is mostly finished tasks this is a fraction of the bytes. Every snapshot now carries `closed_counts`, the closed tasks in each section, so project progress needs no closed rows. `/meta` advertises `snapshot_closed`.
- Two tasks with the same title in one file are imported as two tasks. Zero-width and text-direction characters are removed from imported titles and tags, reported, and ignored when titles are compared.
- **Organize projects into areas.** `tasks project create --area TITLE` makes an area, and `project create --in-area AREA` files a new project inside one. `project place REF --area AREA` moves a project, with everything in it, into an area, and `--no-area` moves it back under Projects. `project place --all-in AREA` marks every plain list directly inside an area as a project in one undoable write, and `--dry-run` lists them first. `project move REF --before|--after REF` reorders projects and areas, and `project remove` deletes an empty one. Projects and areas share one title namespace, so a ref never becomes ambiguous. The API has the same steps under `/api/v1/projects`, and `/meta` advertises `area_projects`.
- **An area cannot be completed or dropped.** An area is ongoing. Completing one used to close every task inside it, finished or not. `project complete` and `project drop` now refuse an area on every surface. Archiving, removing an empty area and reopening still work.
- **Checklists are their own field.** A task's checklist is stored as ordered entries, each with an optional note, plus headings, instead of `- [ ]` lines in its notes (ADR 0018). `tasks checklist REF` lists and changes it, and PATCH and create take `checklist`. `tasks migrate checklists` moves existing body lines into the field once, in one undoable write. Sync merges ticks entry by entry.
- **Cancel a checklist item.** A checklist entry can be cancelled with `tasks checklist REF cancel N` and restored with `uncancel N`. `tasks migrate cancelled-checklist-items` turns items an earlier Things import kept as done with a "(canceled)" suffix into cancelled entries.
- **A repeating task's checklist starts fresh.** Completing a repeating task now unchecks its checklist when it rolls to the next occurrence, so a routine no longer opens half done.
- **Each list can keep its own order.** Lists that mix projects, such as Today, Anytime or a smart list, can be arranged by hand without refiling a task or changing the file (ADR 0019). `tasks order VIEW REF...` sets the order and `tasks order VIEW --clear` drops it, with `POST` and `DELETE /api/v1/views/{view}/order` over HTTP. One drag usually rewrites one task, and sync merges orders list by list.
- **Repeat from the start date.** `tasks recur REF SCHEDULE --anchor scheduled` counts a repeat from the start date instead of the deadline, and `capture --recur-anchor scheduled` does the same on creation. Both dates keep their gap as the repeat advances. The API takes `recur_anchor`, and `tasks-import/1`, OmniFocus, iCalendar and Todoist imports keep it.
- **Repeat yearly on several dates.** `y:02-01,03-01,04-01`, or "every year on feb 1, mar 1 and apr 1", rolls through the set and on into the next year. Imports keep a yearly rule that names several months.
- **"First and third monday" means two Mondays.** The phrase now reads as the 1st and 3rd Monday of the month, where it used to mean the 1st day and the 3rd Monday.
- **More of a Things library imports.** `tasks-import/1` takes areas, headings inside a project, cancelled and someday items, and completed or cancelled projects. An unfiled task lands at the library root. Re-importing keeps finished repeat occurrences apart, and leaving finished items out never closes a carried project.
- **Know which Tasks can read your library.** `tasks version --json` and `/meta` carry `reads_since`, the oldest Tasks release that reads everything this one writes.

### Bug fixes

- **A value from a newer Tasks no longer locks the list.** A repeat or lead written by a newer Tasks used to fail the file check and leave the whole list unreadable. It is now kept as written and reported as a warning, the task neither rolls nor hides by it, and everything else stays readable and writable. A write that would change that value, or a project complete or drop that would retire it, is refused and names the task (ADR 0020).
- **A Homebrew `--HEAD` build says it is one.** `brew install --HEAD marcus/tap/tasks` builds `main` but reported the last release's version, so `tasks --version` could not tell the two apart. It now reports `tasks HEAD (<commit>)`. A release build is unchanged.
- **A title holding the text `\ud800` can be saved.** A title with a backslash followed by `u` and a surrogate code, such as a pasted escape sequence, was refused by the file check after the write, so the capture or import rolled back. The check now reads an escaped backslash as text.

### Compatibility

- **Update every writer of a shared library to 1.22 before Daymark builds that write repeat anchors.** A Tasks before 1.22 cannot read a start-date repeat anchor (`reads_since` is 1.22.0). Checklists and list orders are kept by older releases as unknown fields.

## [1.21.0] - 2026-12-12

### Features

- **Read a whole library in one request.** The new snapshot endpoint reads tasks, projects and view memberships together. Each task appears once, even when several lists include it.
- **Use Tasks on iPhone and iPad.** The iOS archive runs the same engine inside the app without opening a server port.
- **Combine offline edits.** Private hosts can reconcile live and archived tasks under a revision guard. Ambiguous changes stop the merge. Undo stops before an incoming library checkpoint to protect other devices. Update all writers to this release before enabling sync on a shared library.

## [1.20.1] - 2026-12-12

### Bug fixes

- Task update responses now report whether the transaction made a change. Clients can avoid offering Undo for someone else’s work when a request leaves a task unchanged.
- A deletion can now require an exact library revision. Use `tasks delete --store-revision` or the `store_revision` query on DELETE to protect recent edits to nested tasks.
- Publication now checks the Homebrew formula in a temporary trust profile.

## [1.20.0] - 2026-12-12

### Features

- **Create several follow-ups at once.** `tasks flow` gives a task a set of next steps. Each can wait a different number of days, include a checklist or wait for a weather check. A shared destination can receive a new task from each branch, or you can limit open copies. Completing a step creates its immediate follow-ups in one undoable change.
- **Restore archived work.** Preview an individual task or project with `tasks restore ID --dry-run --json`. Run the same command without `--dry-run` to restore it with its descendants. For new archives, Tasks remembers the original parent. The preview shows the fallback for older entries. Use `--keep-closed` to preserve the original status.
- **Guard project edits.** Clients can pin a project mutation to the store revision they reviewed. If another writer changes the list first, the API refuses the edit.

- **Schedule the next task when you finish this one.** `tasks chain set aaaaaaaa:1 bbbbbbbb:1 cccccccc:90` sets up a loop. Finish the first task and the second starts one day later. The last task schedules the first 90 days after you finish it. Omit a delay for a same-day handoff or use `--once` to stop at the last task. One undo restores both sides of a handoff. Use `chain show` to inspect the order and `chain clear` to release the remaining steps.
- **Upgrade every writer before creating a chain on a shared list.** Older versions can close a step without advancing the chain. Use Tasks 1.20 or later on every machine that writes the list.
- **Private desktop connections.** `tasks-api --stdio` accepts JSON lines over pipes with the same validation and concurrency checks as the HTTP API. It opens no network port.

- **`tasks show` reads archived tasks.** `tasks show --archived <ref>` (`-x`, as on `list`) resolves any ref (id, title, or `L<line>` in `archive.jsonl`) against the archive, and `tasks show <id>` falls back to the archive when the ref is an archived task's id and nothing in the live file — no id, no title — could match it. That fallback is a stricter form of the one `GET /api/v1/tasks/{id}` gained in 1.19.0, because a CLI ref can also be a title fragment. An archived task shows `source: archive`; `--json` already carried `source`.

## [1.19.0] - 2026-09-30

### Features

- **Find the tasks that carry a link.** (#37) `GET /api/v1/tasks?link=<url>` keeps the tasks whose `links` — formal, title, or body — include that URL, and composes with `scope` (`archived` and `all` included) and every other filter, so "does this Slack thread already have a task?" is one request instead of paging every task. The CLI twin is `tasks links --url <url>` (with `--all` to reach done and archived tasks). Both match through one rule, `links.MatchKey`: scheme and host case, a leading `www.`, a default port, the fragment, a trailing slash, `utm_*`/`fbclid`/`gclid`, and Slack's `thread_ts`/`cid` on a Slack permalink are ignored, percent-escapes are decoded, and the remaining query is compared order-insensitively; a query that addresses a resource (`?p=/notes/review.md`) still distinguishes links. `/meta` advertises `capabilities.link_filter`.
- **Links into local documents can be classified as `doc`.** (#38) The new `doc_link_patterns` config (whitespace-separated whole-URL patterns, `*` wildcard — for example `doc_link_patterns = http://127.0.0.1:8080/open?p=*`) classifies matching links as the `doc` system ahead of any host row, so `tasks links --system doc` and the API's `links[].system` tell "where this task came from" apart from context links without client heuristics. `/meta` and `tasks config` publish the patterns. The classifier also names `file:` URLs and relative `.md`/`.txt` paths `doc`, but stored and extracted links remain `http`/`https` only, so today a document link reaches a task through a pattern-matched web URL.

### Behavior changes

- **`GET /api/v1/tasks/{id}` finds an archived task.** (#36) Without `source`, the read now falls back to the archive when no live task has the id, returning the resource with `source: "archive"`, so a client resolving a cited id no longer pages the archived scope. A client that read a `404` there as "this task left the live file" should check `source` instead. The live task still wins when both share an id, and an explicit `source=live` or `source=archive` stays exact. Writes keep refusing archived tasks. `/meta` advertises `capabilities.archive_fallback`.

## [1.18.0] - 2026-09-30

### Features

- **The Task resource carries its lifecycle dates, quadrant, and agent readiness.** (#34) `GET /api/v1/tasks/{id}` and every task row now include `created` (the day from the `Captured [YYYY-MM-DD].` note a capture writes — the store keeps no separate creation stamp, so a body edit that removes the note reports null), `updated` (the UTC instant of the record's stored last-write stamp, null when it has none), `archived_on` (the day an archived task's subtree was swept, inherited from the stamped subtree root), `quadrant` (`Q1`–`Q4` from the same classifier and configured `urgent_days` as `tasks quadrants`, null for proposed, closed, and archived tasks), and `agent_ready` (the exact rule `scope=agent_ready` and `tasks list --agent-ready` apply, now one shared function). `archived: true` is unchanged. A client can sort by recently touched and render a detail pane without re-deriving any of these rules.
- **Activate a task over HTTP.** (#28) `POST /api/v1/tasks/{id}/activate` is `tasks activate` for API clients: no body, mandatory `If-Match`, the task back with its new ETag, one undo step. It runs the same application operation as the CLI (which now goes through it too), so it keeps a past available-from date, clears a future one, and on a lead or recurring task releases just this occurrence — none of which `PATCH {deferred: false, scheduled: null}` could express. A web client's defer control now has all three of the TUI's choices. `/meta` advertises `capabilities.activate`.
- **Tag and note deltas on `PATCH`.** (#29) `add_tags`, `remove_tags`, `add_contexts`, `remove_contexts`, and `append_body` send the store's own deltas — the ones `tasks tag` and `tasks note` use — instead of making a client read, edit, and resend the whole list or body. They are refused (`422`) alongside the fields they edit. A PATCH made only of deltas may send `If-Match: *`, so a note appended from a web form lands beside an agent's concurrent priority edit instead of failing `412`; a real revision keeps its whole-task meaning, and `*` on anything else — a PATCH that replaces a field, or any other task write (activate, delete, the delegation actions) — is `428`. A blank or whitespace-only `append_body` is refused, as `tasks note` refuses it. Appending is now a store operation (`body_append`) composed under the lock, which `tasks note` also uses. A PATCH that only nulls dates now runs the store's single date-clear operation, the one `tasks undate` uses. Each delta PATCH's undo step is labelled like the CLI verb it duplicates (`note: …`, `tags: …`, `remove deadline: …`), in `GET /history` as in `tasks history`. `/meta` advertises `capabilities.patch_deltas`.
- **Writes say what else they changed.** (#33) Task write responses carry an optional `meta.effects`: `rolled: {from, to}` when completing a recurring task rolled it forward instead of closing it, and `touched_ids` when the write changed tasks besides the one it returns — a completion that cascaded DONE over open descendants, or a move that carried descendants with it. Both come from the store's own report of the transaction, not from comparing reads. `DELETE ?cascade=true` now answers `200` with `{deleted: [...]}` — every removed task, root first, as it stood before the delete, the shape `tasks delete --json` reports; a plain delete still answers `204`.
- **The API routes the manager endpoints.** (#25) A web client can now do what the TUI's `u`, `ctrl-r` and `x` do without shelling out. `GET /api/v1/history` peeks the next undo and redo labels with the `store_revision` they apply to, and `POST /api/v1/history/undo` and `/redo` require that revision back, refusing with `409 conflict` (`details.reason: stale_store_revision`, with the current revision) when any surface wrote in between, so a stale browser tab can never undo someone else's edit; an exhausted journal and an out-of-band edit answer `empty` and `journal_conflict`. `GET /api/v1/archive-preview` lists the roots, descendants and every id a sweep would move, each blocked root with its open children, and a fingerprint; `POST /api/v1/archive-sweeps` moves them only while that fingerprint still holds, and every refusal carries the CLI's own `reason` word. The CLI gains the same two steps: `tasks history [--json]`, `undo`/`redo --store-revision REV`, `tasks archive --dry-run` and `archive --fingerprint FP`, with documents byte-identical to the HTTP `data`. The CLI and OpenAPI vocabularies are reconciled on the CLI's names (`{roots, records, moved_ids}`, a `blocked` row list), `undo --json` adds `store_revision`, and a journal conflict now carries `reason: journal_conflict`. `/meta` advertises `undo`, `redo` and `archive_sweep` as true.
- **Change detection over HTTP is cheap, and can be pushed.** (#26) `GET /api/v1/meta` answers `If-None-Match` with `304` and no body, deciding from a digest of the two files without parsing, validating or snapshotting the store, and is served `Cache-Control: no-cache` so a browser `fetch()` revalidates on its own. Its ETag is opaque and covers the document as well as the store — the revision joined to a digest of the process's configuration, build and capabilities — so restarting the API under a different zone, date order, `urgent_days` or link config never answers a stale `304`; `meta.store_revision` stays the plain revision. `GET /api/v1/events` is live: a Server-Sent Events stream of `store.changed` frames carrying the new `store_revision` (also the event id, so a reconnecting `EventSource` is not told what it already knows), with a first frame on connect, a keep-alive comment when idle, at most eight open streams (`503`, `reason: stream_limit`, `Retry-After` beyond that), and a clean end on client disconnect or server shutdown. `capabilities.events` is true.
- **The TUI's tabs are readable over HTTP.** (#23) `GET /api/v1/views/{agenda,next,quadrants,inbox}` is now routed. Each returns the full Task resource for every row (revision included) in the view's canonical order, plus a defined `groups` layout that references those rows by id: the agenda's `overdue` / `today` / `tomorrow` / `later` day buckets in the server's zone, one `next` group per `@context` (a two-context task in both) with `(no context)`, all four quadrants `Q1`..`Q4` with their headings, and the intake tab's two blocks — Approvals in triage order, then the accepted Inbox — each grouped by project in the Projects view's order with unfiled last. `include_unavailable=true` mirrors the TUI's `Z` toggle. The selection and grouping rules moved out of the TUI into `internal/taskquery`, so the tabs and the route are computed by the same functions and a web client no longer ports them. `/meta` advertises `capabilities.views`, an unknown view name is a 404 that lists the routed ones, and an unrouted method or path now says "No endpoint matches that method and path." instead of "No task with that id."
- **An outline read, and section actions on every section.** (#24) `GET /api/v1/views/outline` returns the Outline tab as one flat DFS list of nodes — sections and tasks interleaved in file order, each with its shown parent and depth — so a client can rebuild the tree exactly, including where a project's tasks sit relative to its sub-sections. Section nodes carry the section's role, note, lifecycle and task tallies (shown, open, closed, and the `· N closed` count the toggle is hiding); task nodes carry full Task resources; `include_closed=true` mirrors the TUI's `C` toggle, and proposals stay out as they do in the tab. `GET /api/v1/sections` now carries `kind`, `body`, `state` and `closed` too. The project action routes — rename, complete, drop, reopen, archive — accept any section the Outline shows, not only what `/projects` lists, so a nested sub-section or an area with no open work is no longer a 404 over HTTP while the TUI can act on it; the Inbox and the Projects heading refuse rename, close and archive with a 409 instead, and reopen always works. That refusal lives in the application layer, so the TUI's outline rows now say why instead of renaming or closing either one, and a section action refused because the store is locked or invalid says so rather than reporting the project gone. `/meta` advertises `capabilities.outline`.
- **Friendly dates parse over HTTP without a write.** (#27) `GET /api/v1/dates/parse?input=fri%204pm` reads date text with the same parser the TUI's date fields use — friendly date, optional wall time, optional trailing zone word (`Europe/Berlin`, `UTC` in any case, `floating`) and `fold=later` — and answers `{"input","date","time":{"local","timezone","fold"}|null,"human"}`, where `time` is exactly the object a `PATCH`/`POST` takes as `deadline_time`/`scheduled_time`. Text that is not a date is a `200` with `{"input","error"}`, like `/recurrence/explain`. `/recurrence/explain` gains `anchor=YYYY-MM-DD` to project from a task's own stamp instead of today, and `GET /api/v1/lead/explain?input=3%20weeks&anchor=2026-11-01` previews a lead span (`canonical`, `human`, and the `opens` date) before any write. `/meta` publishes `date_order`. The CLI twins are `tasks due --explain "<text>"` (also `schedule --explain`) and `tasks lead --explain "<span>" [--anchor <date>]`, whose `--json` is the HTTP `data` member. The zone/fold word grammar moved out of the TUI into `temporal.ParseText`, which the CLI's dated verbs now use as well, so `tasks due <ref> "fri 4pm Europe/Berlin"` works and a zone or fold named both as a flag and as a word is refused. `/meta` advertises `capabilities.date_parse` and `capabilities.lead_explain`. The TUI's date fields now honor the configured `date_order` — they read `10/2` as October 2 regardless of it before, and mistook a numeric date like `7/15` for a zone name.
- **Link shorthands and title-URL lifting work on every surface.** (#30) Expanding a configured `link.<name>` shorthand (`jira:OPS-1234`) and lifting a trailing URL out of a capture title into a formal link used to be `tasks capture`-only. Both now live in the application layer, so `POST /api/v1/tasks` (`links` and `title`), `PATCH` `formal_links`, TUI captures, and the CLI apply them identically — a shorthand stores its URL with the token as its default label, and duplicates are judged on the expanded URL. `/meta` publishes the resolved `link_shorthands` and `link_systems`. Title lifting is on by default for HTTP creates, matching the CLI; `PATCH` never rewrites a title.

### Bug Fixes

- **Concurrent `formal_links` edits no longer overwrite each other.** (#31) The stored formal links were not part of a task's revision, so two clients could each `PATCH formal_links` under the same `If-Match` and the second silently replaced the first's list. Links are now in the revision's own-field digest and the stale write gets `412 stale_revision`. Every stored task's revision changes once on upgrade, so an ETag a client held from before the upgrade must be re-read.
- **`Task.depth` counts only task ancestors.** (#32) Section ancestors above the nearest section were counted too, so every top-level task in a project (a section under "Projects") reported `depth: 1` while an Inbox task reported 0. Depth is now the number of task ancestors, matching what `parent_id` implies.

## [1.17.0] - 2026-09-02

### Features

- **A project has an open/closed lifecycle of its own.** (#22) Closing a project used to close its tasks and leave the section itself looking open forever. `tasks project complete <ref>` now stamps the section DONE with today's date in the same write that cascades DONE over its open descendants, and two new verbs finish the cycle: `project drop` (alias `project cancel`) does the same with CANCELLED, and `project reopen` clears state and closed date from the section while leaving its tasks untouched. The lifecycle is open, then closed, then archived, each step explicit: a closed project stays in the live file until `project archive` sweeps it. `tasks projects` excludes closed projects by default, `--closed` selects only them, `--all` shows both, and a closed project is never reported as stuck. `--json` carries `state` and `closed` when present, and a project ref resolves against closed projects too. Over the API, `GET /api/v1/projects` takes `?closed=exclude|include|only`, and `POST /api/v1/projects/{id}/drop` and `/reopen` join `/complete`. In the TUI, the Outline and the Projects tab hide closed projects transparently, so depth is unchanged and an open descendant hoists through a closed parent, and the existing session-only `C` toggle reveals them in place with the same muted styling closed tasks use. The detail rail now names the task's project in every view.

## [1.16.0] - 2026-08-27

### Features

- **Delegation stamps read in your timezone.** (#17) Every human-facing print of `delegation.at` — `tasks show`'s `(since …)`, the TUI detail pane, and the claim-conflict message — now renders in the configured `timezone` and `time_format` (`thu 08-27 5:46p`, `17:46` under 24-hour) instead of the raw UTC stamp. The year appears only when it is not the reader's own, so an old handoff can't masquerade as yesterday's. Storage, `--json`, and the API keep the exact UTC instant, and a stamp the validator would reject prints as stored rather than being laundered into a healthy-looking local time. The 12/24 rule now has a single implementation (`temporal.ClockLabel`) shared by `tasks list`.
- **The Outline hides finished work behind `C`.** (#18) DONE and CANCELLED rows no longer bury the tree: the Outline shows open work by default, and `C` (palette: toggle closed view) reveals the closed rows in place with their existing styling. Hidden rows are transparent — an open child hoists through a hidden closed parent — and every trace stays honest: section badges read `4 · 1 closed`, a search or store whose matches are all closed says `N closed hidden · C shows` instead of rendering blank, and malformed states stay visible rather than being miscounted as closed. Reordering and indenting now anchor on the nearest *visible* sibling, so a keypress can never rewrite the file without moving anything on screen. PROPOSED stays excluded, `Z` composes independently, and the toggle is session-only.
- **Projects can show what already shipped.** (#19) The same `C` toggle on the Projects tab includes DONE and CANCELLED children under their project. Toggled on, the stored tree is shown as-is — a closed parent appears with its open child nested beneath it instead of being pruned and hoisted — and a project whose only live children are closed becomes a real foldable heading rather than a line on the dormant tail. A finished project drops the `⚠ stuck` warning, badges count what the current filter shows with a muted `· N closed` leftover, and unfiled work and swept `archive.jsonl` history stay out. Default off: the open-only view, hoisting and all, is unchanged.

## [1.15.0] - 2026-08-26

### Features

- **`N` marks the selected task NEXT.** (#16) One keypress in the list or detail view now does what previously took the edit form or `tasks state <ref> NEXT`: the selected open task becomes a GTD next action and appears on the Next tab, in a single undo step. The key sits in the `?` help and the `:` palette, refuses politely on proposed and done tasks, and is a silent no-op when the task is already NEXT. Lowercase `n` (modal cancel) is untouched, and pressing `N` inside any modal, filter, or form field types or cancels as before — it can never mutate state from an input context.
- **An empty Next tab explains itself.** (#15) When nothing is marked NEXT, the tab no longer renders a blank pane that looks broken next to a full Agenda. It now says there are no explicit next actions, how many dated items are waiting on Agenda (the count comes from the same query the Agenda tab paints, so the two can never disagree), and how to mark one — `N`, or `tasks state <ref> NEXT`. The CLI matches: `tasks next` with no next actions prints a one-line message instead of silence, mentioning Agenda only when dated work actually exists there. `tasks next --json` still prints `[]`, unchanged.
- **The Inbox tab groups intake by project.** (#13) Approvals and accepted Inbox rows are now bucketed under project headings inside their sections, so a triage pass stays inside one theme instead of hopping between projects in file order. Group order follows the Projects tab's sequence, unfiled one-offs collect in a single trailing group, empty groups vanish, and headings are chrome — unselectable, invisible to the a/r approve-reject walk, and counted by task (the section badge's own rule) so folding a subtree never shrinks a heading. Within a group, approvals keep their priority-then-due triage order. CLI `tasks inbox` stays flat.
- **`tasks move` files proposals.** (#14) A PROPOSED task can now be moved into a project — positional section, `--under`, `--before`, or `--top` — instead of the old reject-and-re-propose dance that minted a new id and polluted rejection history. Filing is a location change, not a decision: the task stays PROPOSED, and destination refs may name a proposal only when the moving subtree is itself proposed, so accepted work still can't nest under an undecided proposal. This matches what `PATCH /api/v1/tasks/{id}` always allowed; the API is unchanged.

## [1.14.0] - 2026-08-24

### Features

- **The TUI's modals adopt Sidecar's design language.** The delegate modal is the first surface rewritten on the new chrome primitives: boxed form fields instead of bare lines, buttons as real interactive surfaces, a fixed footer that stays put as content scrolls, and full scrollbars whose thumb shows where the window sits in a long note. The chrome is built from named theme slots (`internal/tui/term/theme`), so an embedding host — Sidecar today, anything else later — projects its own palette into them through the existing `pkg/tui.ThemeOptions` seam rather than having colors baked into the renderer.
- **Scrollbars are draggable.** Grab the thumb and it tracks the pointer, preserving the offset you grabbed it at; click anywhere on the track to jump there. The math is state-free and ported from Sidecar's implementation, so the two behave the same way under the same gesture.

### Bug Fixes

- **Clicking just left of a button no longer invokes it.** Button hit spans were computed one cell left of where the buttons were painted, so the blank column beside a button was live — on the delegate modal that meant Release and Undelegate could fire from a click that visually missed them. At narrow widths the clamp was applied to already-shifted coordinates, so a button truncated off the screen entirely stayed clickable, which is precisely the case the clamp exists to prevent.
- **The ctrl-s hint names what ctrl-s does.** The chip read "newline in note" while ctrl-s submits and Return is what inserts a newline, so following the on-screen hint to break a line delegated the task instead.
- **An upward scrollbar jump lands where you clicked.** `ScrollToRow` always parked the caret on the window's bottom edge, but the renderer derives the offset from whichever edge the caret crossed, so jumping upward settled height-1 rows low and stayed there.

## [1.13.0] - 2026-08-22

### Dependencies

- **Tasks now builds with Go 1.27.** `encoding/json/v2` is the default JSON
  implementation in this release; Tasks' stored task data, config, and API
  payloads round-trip unchanged, and `GOEXPERIMENT=nojsonv2` remains as an
  escape hatch. The `testdata/external-tui-consumer` module moves with it, so
  the embedded-host contract keeps compiling against the same directive as the
  library it consumes.
- This release exists so the td / Tasks / Sidecar trio share one toolchain:
  Sidecar resolves its CI Go version from its own `go.mod`, so it can only pin
  a Tasks that declares a directive its toolchain already satisfies.

## [1.12.0] - 2026-08-20

- **Embedded hosts can compose Tasks' list and detail regions into their own
  focus rings.** The public `pkg/tui` API now exposes stable spatial-focus IDs,
  the exact rectangles from the layout Tasks renders and hit-tests, the current
  region, direct focus control, and `TabOwnsFocus`. The README documents the
  Sidecar capability check and the boundary between spatial focus and Tasks'
  existing interaction contexts.
- Inputs and overlays keep ownership of Tab, including field modals, while
  passive list/detail and response views can yield it to an outer host. Compact
  layouts expose only positive rendered focus stops; hidden, unknown, or
  input-covered targets refuse direct focus without changing selection. Keys
  and clicks follow the same spatial focus, and project-detail panels retain
  list command routing so task-detail actions cannot run against a project row.

## [1.11.0] - 2026-08-18

- **`D` is a three-part modal instead of a one-line prompt.** Delegating now
  asks the three questions a delegation actually has — who (a person or the
  agent pool), which mode, and the note the receiver works from — on a modal
  that is complete by keyboard and by mouse. Re-delegating prefills all three
  from the current marker, and one submit writes them in a single undo step.
  Release and undelegate are explicit affordances, and both confirm before they
  act, which retires the old flat word grammar: `implement`,
  `release` and the clear words used to share one text field, so the shortest
  inputs performed the widest and most destructive actions and a three-letter
  prefix minimum was the only thing standing between a keystroke and a revoked
  claim. Typing a verb into a text box is no longer how work is taken away.

- **The three-part delegation reaches the CLI and HTTP.** `tasks delegate <ref>
  <mode> --note "…"` writes who, in what mode, and the briefing the receiver
  reads in ONE store write and therefore one undo step — no surface composes a
  delegation out of a delegate followed by a note write. `--note-file <path>`
  and `--note-file -` (stdin) exist because a long briefing written by an agent
  should not have to fight shell quoting. A mode is now accepted alongside
  `--to <email>`, so a person can be asked for a refine just as an agent can.
  Omitting the note keeps any existing briefing — restating the mode must not
  silently erase instructions — and `--note off`/`none`/`""` clears it, the
  same two words a work reference clears with and both already reserved mode
  names, so a clear instruction can never be read as a mode. `tasks delegate
  <ref> --note "…"` with no mode and no `--to` rewrites the briefing in place,
  for an owner correcting instructions without re-sending a delegation.
- Delegation reads show all three parts. `show` prints the mode and the
  briefing in full, `list --delegated` and `list --agent-ready` print the mode
  in the headline with a one-line preview of the note beneath it, and `--json`
  carries both as first-class members of the `delegation` object everywhere —
  including `list --agent-ready --json`, which is what an agent heartbeat
  reads.
- **The HTTP delegation writes work.** `POST /api/v1/tasks/{id}/{delegate,
  undelegate,claim,release}`, `PUT …/work_ref`, and the new `PUT
  …/delegation_note` answered `501` because the mandatory `If-Match` could not
  be honoured — the store did not compare a revision inside its delegation
  transaction, and dropping a precondition a client set is worse than refusing.
  It does now, under the same lock the write runs in, so the routes perform the
  operation with their preconditions intact: `200` with the whole canonical
  task and a fresh `ETag`, `412` on a stale revision, and `409` on a lost claim
  race carrying `holder` and `at` as their own fields rather than as prose an
  agent would have to re-parse.

- Answer a proposal for work that is already done in one keystroke. On a
  PROPOSED row `c` now approves the proposal AND completes the accepted task in
  a single write and a single undo step, so `undo` restores `PROPOSED` exactly;
  rejecting was previously the only one-key way to clear such a row, and it
  recorded a decline — the wrong history, and the wrong signal to whoever
  proposed the task. The store still never completes a PROPOSED task: the
  approval lands first inside the same transaction. `tasks approve <ref>
  --done` and `POST /api/v1/tasks/{id}/approve?complete=true` are the CLI and
  HTTP spellings of the same shared command, both `--json`/ETag-honest. The
  proposal row's key hints now describe what the keys actually do.
- Refuse a recurring proposal in `check`. Recurrence is a schedule for accepted
  work — completing a recurring task rolls it forward instead of finishing it —
  and no write path could ever produce the shape, but a hand-edited, repaired,
  or foreign-device file could, and it passed validation. Now `recur` on a
  `PROPOSED` task is a `check` error, and approve+complete refuses it rather
  than reporting a DONE that did not happen.
- A delegation becomes three orthogonal parts — **who** (a person or the agent
  pool), **mode** (`refine`/`research`/`implement`), and a new optional
  **note**, free text briefing the receiver on how to work on the task and
  where the work should land, up to 2000 characters with paragraphs allowed.
  *Store and schema support only in this entry; the CLI, HTTP, and TUI
  spellings follow in the surface work.* The note is stored last in the marker,
  so a store written by an earlier release loads, checks clean, and re-emits
  byte for byte. A mode is now valid on a *human* delegation as well: "Pat,
  this is a refine" is a thing the data model can say. The note travels with
  the delegation it briefs — kept across a mode change or a new assignee of the
  same kind, dropped when a person replaces the pool or the reverse — carries
  its own transition stamp on an unclaimed delegation so the most recent
  briefing wins a multi-device merge (a note on a live claim leaves the claim's
  own stamp alone, so briefing a working agent survives a sync), and merges
  atomically with the rest of the marker, where `undelegate` still always wins.
- The mode vocabulary is carried as a value on the store and checker options
  rather than checked against a literal, so configuring the set later is one
  field, not a hunt through the code.
- **The delegation mode vocabulary is yours to choose.** `delegation_modes =
  triage, ship` in `~/.config/tasks/config` (or `TASKS_DELEGATION_MODES`)
  replaces `refine, research, implement` everywhere at once: what `tasks
  delegate <ref> <mode>` accepts, what a refusal quotes back, the `delegate`
  usage line, `tasks help`, the TUI `?` overlay and delegate modal, the check view,
  and the API's vocabulary document. A mode is a bare lowercase word and
  carries no label — the label is the word. With no config key, behaviour is
  exactly what it was.
- A `delegation_modes` list this binary cannot honour — a word of the wrong
  shape, a duplicate, a reserved word, an empty list — is ignored *whole*, with
  a warning on stderr naming the problem and the set actually in use. Keeping the readable
  half would run you against a vocabulary you never wrote. Nothing about a bad
  list makes the store unreadable or unwritable.
- A record whose `mode` the active vocabulary does not list still loads, shows,
  and checks: `check` reports it as a WARNING, never an error. Which words are
  listed is a setting, and settings change — editing `delegation_modes`, or
  syncing a file from a machine configured differently, can no longer invalidate
  a file your tasks live in. A stored mode of the wrong *shape* is still an
  error, and *writing* an unlisted mode is still refused.
- `tasks config` and `tasks config --json` report the resolved
  `delegation_modes` and where they came from, alongside every other setting.
- `off`, `none`, `clear`, and `release` are reserved and cannot be configured as
  modes: `release` is a delegation verb and the others clear a work reference or
  a note, so a mode spelled like one of them would make an instruction and a
  mode indistinguishable wherever both are written in one place. The collision
  is reported when the config is read, not at the moment the verb is needed.
- Hosts embedding the TUI through `pkg/tui` get `ExportCommandsWith(modes)` to
  describe delegation with their own store's vocabulary; plain `ExportCommands`
  now renders the built-in set rather than an unfilled template.

## [1.10.0] - 2026-08-18

- Accept the relative dates people actually type. Anywhere a date is taken —
  `capture`, `propose`, `due`, `schedule`, `defer`, the TUI edit form, and the
  API — `two weeks`, `in two weeks`, and `two weeks from now` all work, in
  digits or English number words, over seconds, minutes, hours, days, weeks,
  months, or years. Calendar units also take compact forms: `2d`, `2w`, `2m`
  (months), `2y`. Second-, minute-, and hour-relative phrases produce a timed
  value from the current instant; since stored times have minute precision, a
  result carrying seconds rounds *up* so it never lands earlier than the
  boundary that was asked for. Such a phrase already names an exact side of a
  DST overlap, so pairing it with `--fold` is refused rather than silently
  resolved. `next week`/`next month`/`next year` keep working as the one-unit
  spellings.
- Make releasing one command: `BUMP=major|minor|patch make release` derives the
  version from the latest tag, stamps `## [Unreleased]` with the version and
  date, commits `release: prepare vX.Y.Z`, pushes `main`, and publishes — the
  version is stated once. `RELEASE_VERSION=vX.Y.Z make release` and a hand-
  stamped heading still work; `make release-dry-run` prints the plan, verifies
  the Homebrew publication prerequisites, and stops before any mutation. Every
  existing fail-closed publication check is unchanged.

## [1.9.0] - 2026-08-17

- Rank the proposed queue by priority then due date, so a two-minute scan of
  pending proposals hits the ones that matter first. `list --proposed` (text and
  `--json`), the TUI Inbox Approvals section, and
  `GET /api/v1/tasks?scope=proposed` share one core ranking —
  `taskquery.Queries.RankByPriorityThenDue`, which also ranks `--agent-ready`:
  priority A>B>C>none, then the soonest deadline-or-scheduled boundary, undated
  last inside a band, file/DFS order breaking a tie. The default open list,
  agenda, and Outline keep file/DFS order.
- Make context URLs first-class at create time (#10). `tasks capture` and
  `tasks propose` take a repeatable `--link URL`, each optionally followed by
  `--label TEXT`, and store the links in the order given — validated exactly as
  `link add` validates them, and written in the SAME transaction and undo step as
  the task, so filing a Slack/Jira/doc URL is no longer a second command an agent
  can forget. `POST /api/v1/tasks` accepts the equivalent `links` array. A title
  whose last word is already an `http`/`https` URL lifts that URL into a formal
  link and keeps the remaining words as the title.
- Make a declined proposal reviewable and reversible (#9). `reject` now stamps
  the record with a `rejected` date; `tasks list --rejected` reviews proposals
  declined in the last 30 days (newest first, recently archived rows labelled),
  and `tasks unreject` restores one to `PROPOSED` in place — same id, title,
  notes, and links, undoable. The TUI Inbox hides rejects by default and reveals
  them with `R` for a one-key `a` restore; the API adds `scope=rejected` and
  `POST /tasks/{id}/unreject`. `tasks check` and the merge driver understand the
  marker, and default views stay clean.

## [1.8.3] - 2026-08-17

- Align the TUI's tab mouse hit areas with the tabs as drawn, so a click lands
  on the tab under the pointer rather than a neighbour.
- Force a truecolor profile for README screenshot captures. Agent and CI shells
  often run as `TERM=dumb` with `NO_COLOR=1`, which made Bubble Tea render the
  TUI attributes-only; `make screenshots` now stays in color.

## [1.8.2] - 2026-08-14

- Report the module's tagged version from `go install ...@version` builds so
  public source installs have verifiable provenance.
- Add a one-shot Homebrew verification target that activates, updates,
  upgrades, tests, and reports all three released commands.

## [1.8.1] - 2026-08-14

- Fail store lock waits after 5s with the holding pid and acquire time,
  instead of blocking forever with empty stdout. Snapshot reads take a
  shared lock so they no longer serialize with each other.
- Add a reproducible, isolated screenshot workflow and refresh the README's
  CLI and TUI images, alongside a complete feature reference.

## [1.8.0] - 2026-08-13

- Redesign the Projects view: live projects are foldable headings, every project
  with nothing under it collapses into one row, and the section badge names the
  live share.
- Stop listing the reserved GTD lists (Next Actions, Waiting For, Someday /
  Maybe) as areas — membership in each is already derivable from a task's state
  or defer marker. They resolve to kind `list` and keep their outline rows.
- Give every list row an urgency band, move the priority letter beside the title
  it ranks, and right-align `@` contexts into their own shared column.
- Band the outline's plain lists into overdue / today / later, tighten the
  spacing around nested headings, and name the overdue count in the header.
- Paint the selected row as a dark band rather than reverse video, and darken
  every imported theme's selection to match.
- Keep the reserved GTD lists addressable by `project show|rename|complete|
  archive` and the API even though the `projects` listing omits them.

## [1.7.0] - 2026-08-11

- Add ordered, labelled formal task links; CLI `link add`/`link rm`/`link set`;
  API `formal_links` writes; and a shared formal/title/body openable union.
- Let the TUI open one link directly or choose among several through a
  searchable keyboard/mouse picker with labels and bounded digit shortcuts.

## [1.6.0] - 2026-08-11

- Refresh the TUI around a shared visual vocabulary: section rules and counts,
  aligned priority and metadata columns, and consistent selection across every
  list view.
- Rework Agenda as calendar groups with distinct start/deadline treatment, and
  expand the detail rail with state, labels, links, actions, and subtask
  progress.
- Simplify the outer frame, improve palette-aware chrome contrast, and add
  pointer resizing for the detail rail while preserving embedded-host routing
  and layout contracts.

## [1.5.0] - 2026-08-10

- Let embedded hosts suppress numeric view-jump advertisements while retaining
  view names, selection state, mouse targets, and command availability.
- Add standard word-navigation and word-deletion keys across Tasks text inputs.
- Keep approval details synchronized when accepting or rejecting a proposal
  advances the selected item.
- Make shortcut-help search render only matching bindings and section rows.
- Add a comprehensive Sidecar embedding guide covering the public TUI contract,
  key routing, release ordering, and end-to-end verification.

## [1.4.0] - 2026-08-10

- Add the embeddable Tasks TUI package used by Sidecar, including host-owned
  command routing, shortcut metadata, theme projection, queue/context hooks,
  and independently configurable chrome.
- Migrate the standalone TUI to Bubble Tea v2 while preserving shared behavior
  between the embedded and standalone surfaces.
- Harden embedded key routing, modal bindings, exported command invocation,
  and quit handling so host applications can safely compose Tasks with their
  own controls.
- Restore nested, tree-aware project rendering and add confirmed hard-delete
  with undo support.
- Add provenance-aware local installation and Homebrew switching commands for
  reliable development and consumer testing.
- Supersede the unpublished `v1.1.0`, `v1.2.0`, and `v1.3.0` tags, whose
  release workflows failed before publishing artifacts.

## [1.0.0] - 2026-08-04

- Make the completed Go CLI, TUI, API, store, journal, and merge driver the
  sole implementation on `main`.
- Preserve the final Ruby-containing tree as annotated tag
  `ruby-final-2026-08-04`.
- Add standalone versioning, safe explicit configuration, Homebrew packaging,
  guarded releases, and Darwin/Linux archives for arm64 and amd64.
