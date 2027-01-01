# tasks CLI — agent interface specification

The `tasks` CLI is the API for `tasks.jsonl`. Humans use it too, but the primary
audience is LLM agents. The CLI is the **only** writer: `tasks.jsonl` is a JSONL
store with per-record ids, a strict DFS pre-order, fixed key order, and a `meta`
line 1, so a hand-edit is error-prone by construction — every mutation has a
command. Commands go through the shared application and store layers, which
enforces conventions (e.g. dating an INBOX item promotes it to TODO) and validates
the file after every write.

Status legend: ✅ implemented · 🚧 planned (spec is authoritative for behavior
when it lands). `tasks check` is the escape hatch if the file is ever edited
out-of-band.

## Global conventions

**Invocation.** `tasks <command> [args] [flags]`. Every task command has a short alias. Synonyms are accepted where
an agent would plausibly reach for them (`done`/`complete`/`close` are the
same command); the canonical name is listed first. Unknown `--flags` are an
error (exit 1), never silently treated as positional args.

**File locations.** The task files don't have to live in this repo — the code
and your data are separable (so the project can be shared without the tasks).
Both the CLI and the TUI resolve `tasks.jsonl`/`archive.jsonl` through
`internal/config`, highest precedence first:

1. `TASKS_FILE` / `TASKS_ARCHIVE` env vars (per-file; used by the test suite
   and for safe manual experiments).
2. `TASKS_DIR` env var — a directory containing `tasks.jsonl` and `archive.jsonl`.
3. Config file `~/.config/tasks/config` (or `$XDG_CONFIG_HOME/tasks/config`),
   `key = value` lines: `dir = ~/tasks`, or per-file `file = …` / `archive = …`.
   `~` expands; `#` comments (full-line, or inline after whitespace) and blank
   lines ignored — so a value can't contain ` #`; a bare `#` inside a value
   (e.g. a URL anchor) is fine.
4. No implicit default. An unconfigured binary refuses to read or write and
   prints the config path plus setup instructions.

A directory setting is complete by itself. Per-file configuration is complete
only when both the live and archive paths resolve explicitly; setting only one
does not authorize the other to fall back to the current directory.

The config file also carries non-path settings: `urgent_days = N` sets the
quadrants urgency window (see `quadrants`), overridable by the `TASKS_URGENT_DAYS`
env var, default 3. `max_depth = N` caps how deeply tasks may nest (integer ≥ 1),
overridable by the `TASKS_MAX_DEPTH` env var, default 4.

`delegation_modes = a, b, c` sets the delegation mode vocabulary — the words
`delegate <ref> <mode>` accepts and every refusal quotes back. It is a
comma-separated list of bare lowercase words (letters, digits and underscores,
starting with a letter); a mode carries no label or description, because the
label is the word. `off`, `none`, `clear`, `release` and `open` are **reserved**: they
are the words the delegation surface already spends — `release` is a verb, the
clear words clear a work reference or a note, and `open` is the built-in "agent
decides" mode a named agent may be given — so a mode spelled like one of
them would make an instruction indistinguishable from a mode. The collision is
reported when the config is read, not at the moment the verb is needed. The default is `refine, research, implement`, and
`TASKS_DELEGATION_MODES` overrides the file. A list this binary cannot honour —
a word of the wrong shape, a duplicate, or an empty list — is ignored **whole**
with a warning on stderr and the built-in set is used; keeping the readable half
would silently run you against a vocabulary you never wrote. Nothing about a bad
list makes the store unreadable or unwritable: the vocabulary decides only which
modes may be **written**.

A record already on disk whose `mode` this configuration does not list still
loads, shows, and checks. `check` reports it as a WARNING, never an error, so
changing the setting — or syncing a file from a machine configured differently —
can never invalidate a file your tasks live in. Writing that mode is still
refused; reading it never is.

`timezone = Area/Location` sets the evaluation/display zone for floating times
and all-day boundaries. Resolution is `TASKS_TIMEZONE`, config, a valid IANA
`TZ`, the host `/etc/localtime` zoneinfo link, then `Etc/UTC` with a fallback
warning. `time_format = 12|24` controls human output, including every clock the
TUI paints; JSON always uses `HH:MM` and RFC 3339. Full IANA identifiers are accepted for stored fixed values;
abbreviations such as `PST` are rejected.

A dotted `prompt.<name>` namespace toggles short facts injected into every agent
system prompt under a **Current environment** heading:

```
prompt.datetime = on     # default: on — local `2026-07-15 Wed 08:41 PDT`
prompt.hostname = on     # default: on — the OS hostname
# prompt.weather = on    # future providers default off until registered as default-on
```

Truthy: `on` / `true` / `1` (case-insensitive). Falsy: `off` / `false` / `0`.
An invalid value is ignored (falls through to the registry default). Unknown
`prompt.*` names are ignored at resolve time (forward compatibility). A provider
that errors or returns blank is omitted silently; the rest of the block still
injects. Both `tasks -p` and the TUI queue assemble this through
`internal/agentcontext`.

Host-specific creation contexts use another dotted namespace:

```ini
host_context.marcus-home.local = @home
host_context.work-mbp = @work
```

Matching against the OS hostname is case-insensitive and tries the full
hostname before its first DNS label. Values without `@` are normalized. A
matched context is added to every accepted task created through the CLI, TUI,
or API, alongside any explicit contexts. `capture --no-host-context` suppresses
it for one creation. A PROPOSED task does not get it: the host context says
where the owner captures, and a proposal is usually someone else's suggestion.
An explicit `--context` still tags a proposal, and an HTTP create can ask for
the host context with `apply_host_context: true`. `tasks config` reports the detected hostname, resolved context,
and matching config key.

Two dotted namespaces configure links (see `links`/`open`):

```
link.jira   = https://acme.atlassian.net/browse/%s   # shorthand: notes can say jira:OPS-1234
link.gh     = https://github.com/%s                  # gh:acme/app/pull/412
system.gitlab = gitlab.acme.io                       # classify this host as "gitlab"
```

`link.<name>` makes `<name>:<value>` in a task body expand through the URL
template (`%s`, or appended if the template has none) — descriptions stay
terse and one config edit re-points every link if a host changes. Names are
`[a-z][a-z0-9_-]*`; only configured names match, so ordinary prose ("note:
this") can't false-positive. `system.<name>` classifies a custom host (and its
subdomains) for self-hosted systems the built-in registry can't know; user
rows win over built-ins.

`doc_link_patterns` classifies links into local documents as the `doc` system,
so "where this task came from" is distinguishable from context links:

```
doc_link_patterns = http://127.0.0.1:8080/open?p=* https://notes.example.com/*.md
```

Patterns are whole URLs separated by whitespace, with `*` matching any run of
characters; they win over `system.<name>` rows and built-ins. The classifier
also names `file:` URLs and relative `.md`/`.markdown`/`.txt`/`.org` paths
`doc`, but formal links and links found in notes are `http`/`https` only, so a
document link reaches a task through a pattern-matched web URL today.

**TUI colors.** The TUI paints semantic *slots* (`internal/tui/term/theme` lists them
all: `accent`, `selection`, per-view tabs like `tab_agenda` /
`tab_agenda_active`, intake headers `approval_section` / `inbox_section`,
task-row fields like `project`, `context`, `title`, the agenda's
per-letter priority slots `priority_a` / `priority_b` / `priority_c`
(any other letter falls back to `priority`), the
`due_*` ladder plus selected-row variants such as `due_soon_selected`,
detail-panel slots like `panel_title`, `detail_label`, `description`, `note`,
`link`, `link_system`,
`state_*`, …). Appearance keys in the same config file:

- `theme = <name>` — a named base theme: `default`, `mono` (attribute-only),
  or a bundled popular scheme such as `dracula`, `nord`,
  `catppuccin-mocha`, `gruvbox-dark`, `tokyonight-night`, or
  `solarized-dark`. These vendored palettes were derived from
  iTerm2-Color-Schemes; a future palette refresh must add a Go generator before
  replacing the table. Overridable by `TASKS_THEME`;
  a non-empty `NO_COLOR` env var selects `mono` when nothing explicit is set.
- `mouse = on|off` — enable SGR mouse tracking in the TUI (default `on`).
  Overridable by `TASKS_MOUSE`. While tracking is on, unmodified terminal
  text selection is unavailable (use the terminal's bypass modifier, or turn
  mouse off). Wheel over the list moves the selection; a detached list
  viewport is not implemented yet.
- `color.<slot> = <spec>` — restyle one slot on top of the theme. A spec is
  space-separated tokens: attributes (`bold`, `dim`, `italic`, `underline`,
  `reverse`), a named color (`red`, `bright-red`, `gray`, …), a 256-color index
  (`208`), or hex (`#ff8800`); prefix a color with `on-` for the background
  (`on-blue`, `on-#1e2030`); `none` = unstyled. Example:
  `color.selection = black on-cyan`. Invalid values fall back to the theme
  default rather than erroring. Because a hex token follows a space, `color.*`
  lines are exempt from inline `#` comments.
- `color.border = <spec>` — the container chrome. The TUI's outer frame is
  undrawn (blank rows separate the header, body, and footer), so this paints the
  FLOATING surfaces: modals, the form box, and the palettes. It is the solid
  fallback used when the terminal lacks truecolor, `NO_COLOR` is set, or the
  gradient is disabled. `none` (the stock default) leaves the border the
  terminal's own foreground.
- `color.border_gradient = <stop> <stop> [<stop>…] @<angle>` — an angled
  truecolor gradient swept across those boxes, e.g.
  `color.border_gradient = #7aa2f7 #bb9af7 @60`. Two or more `#rrggbb` stops set
  the sweep; `@<angle>` is the direction in degrees (0 = left→right, 90 =
  top→bottom). Box corners are drawn rounded (`╭ ╮ ╰ ╯`). Set it to `none`
  to disable the sweep and fall back to `color.border`. A malformed value
  degrades to the solid border rather than erroring. Only rendered on truecolor
  terminals; `mono`/`NO_COLOR` never sweep it.

`delegation_agents = clara, wren` names the agents work can be reserved for
(see Named agents under Delegation and pickup). Each entry follows the
agent-name grammar; `TASKS_DELEGATION_AGENTS` overrides the file, and a list
with a bad name or a duplicate (case-insensitive) is ignored whole with a
warning on stderr, leaving no configured agents. The default is none. The list
feeds pickers only: a write never checks a name against it, because config is
per device and does not sync, so a phone must be able to reserve work for an
agent only another machine's config names.

`tasks config` prints the resolved paths, `urgent_days`, `max_depth`, `theme`,
`mouse`, the effective IANA `timezone`, `time_format` (12 or 24), `date_order`
(`mdy` or `dmy` — see Dates and times), `delegation_modes` (the resolved
vocabulary, in order), `delegation_agents` (`none` when empty), and tzdb version (+ any `color.*`, link, and `prompt.*`
overrides), and where each came from. `--json` emits `delegation_modes` and
`delegation_agents` as arrays and their sources alongside the others.
`--json` includes `prompt_facts` (the effective name→boolean map).

**Multi-device Git merge plumbing.** Every Store write stamps only task records
whose semantic fields changed with `updated=<RFC3339 UTC second>#<device>`, for
example `2026-07-16T14:03:11Z#home`. The device is the first alphanumeric token
of `TASKS_DEVICE` or the hostname's first DNS label. Existing records without a
stamp remain valid and are treated as oldest during a merge. `updated` is not
part of task revision/ETag fingerprints, and undo/redo restores exact journal
bytes without re-stamping.

**Store lock.** Mutations take an exclusive advisory flock beside the live file
(`.tasks.jsonl.lock`); snapshot reads take a shared lock so they do not
serialize with each other. Acquire is non-blocking with a 5s timeout and
exponential backoff. On acquire the holder writes its pid and UTC timestamp
into the sidecar; on release those bytes are cleared. A waiter that cannot take
the lock exits 1 and prints
`lock timeout after 5s: held by pid <pid> since <RFC3339>` (or
`holder unknown` when the sidecar has no live metadata). The leftover sidecar
file is never treated as a lock: the OS drops flock when the holder exits, so a
stale file after a crash does not block the next command. `--json` mutations
`undo`/`redo`, and `archive` keep the `unavailable` error code and put the same
sentence in `message`.

**Determinism pins (tests only).** A small set of `TASKS_PIN_*`
environment variables fixes the values that are otherwise nondeterministic —
the clock, minted ids, the journal's coalescing scope, and the hostname used for
host-context selection — so two runs of one command produce byte-identical
output. They exist for hermetic regression tests; with none of them set,
behavior is exactly as documented everywhere else in this spec. The complete
list and rules live in `internal/determinism`.

`tasks merge-driver <base> <ours> <theirs> <pathname> [markers] [ours-label]
[theirs-label]` is an internal, Git-invoked CLI-only adapter. It performs a
deterministic field-level 3-way merge by stable id and writes valid canonical
JSONL to `<ours>`; hard failure writes a **conflicted** `<ours>` — both sides
verbatim inside `<<<<<<<` / `=======` / `>>>>>>>` fences, the reason on the
opening marker line — and exits 1. Git copies `<ours>` over the working file
whichever way the driver exits, so refusing without writing would leave a clean,
markerless file that `tasks check` accepts and `git add` stages, silently
discarding the other side; the markers are what make a refused merge
self-evident and make `tasks check` fail on it. The trailing three arguments are
Git's `%L` marker size and `%X`/`%Y` conflict labels; they are optional, so an
installation predating them still works with 7-wide markers labeled
`ours`/`theirs`. `tasks install-merge-driver [data-repo]`
registers the absolute command in that repository's local Git config after
verifying `.gitattributes` selects `merge=tasksjsonl`. This is intentionally
not an HTTP capability: it is local Git transport plumbing, not user-visible
task behavior. See the root README for setup and audit-log details.

The `delegation` marker is merged by one rule, shared with Daymark's sync. Who
holds the task is chosen by a single total order over the two values, *not* by
"which side changed it" or by last-write-wins, and the winning marker is taken
whole, which is what makes a spliced two-owner claim impossible. The base only
detects a removal, reports conflicts, and settles plain members of one claim. In
order:

1. **removal absorbs**: if either side dropped a marker the base carried, the
   merge drops it. Owner `undelegate` is the always-wins override and the
   escape hatch for every rule below;
2. **a completion settles the claim**: when one side closed a claimed task and the
   other still has a marker, the closing side's marker is kept with its result, or
   without one, so a completion never credits another worker or an answer nobody
   read;
3. the **higher `round`**: a send back, or the accepted occurrence of a recurring
   task, beats the claim it ended and every earlier one;
4. a **`claimed`** marker beats any non-claimed one, so a live claim is never
   silently downgraded to `ready` by a concurrent edit that did not go through
   revocation;
5. **two claims**: earlier `at`, then the lexicographically smaller `assignee`:
   the first claim wins, and the loser discovers it at its next worker-matched
   operation;
6. **two non-claims**: later `at`, the most recent owner intent;
7. then canonical bytes.

**Two copies of one claim** (same `round`, `assignee` and `at`) cannot disagree
about the holder, so their members merge like a task's other fields. A change one
side made to `mode`, `agent`, `work_ref` or `note` wins; two different changes are
a conflict, settled by the values. A `result` comes from whichever side has it.

**Progress** is display data: the later line wins and it never makes or joins a
conflict. A side that differs from the base only in a progress line does not
keep a task the other side deleted or archived.

**A result is never lost to a merge.** If the base or a side holds a result that is
neither on the merged marker nor in the merged notes, the merge adds the same
`- Result from <agent>: <summary>` entry a local write would have, and reports a
conflict.

| One device | The other | Merged | Conflict |
| --- | --- | --- | --- |
| accept | progress, or other fields | done, accepted result | no |
| accept | sent back, released, claimed again, or a new result | done, accepted result; any other result in the notes | yes |
| completed with no result | a result for it | done without it; the result in the notes | yes |
| accept | `undelegate` | done, no delegation, result in the notes | yes |
| send back | progress, or other fields | sent back | no |
| send back | briefing or work reference changed | sent back | yes |
| send back | sent back with another note | the later one | yes |
| `undelegate` | progress, or other fields | no delegation | no |
| `undelegate` | any other marker change | no delegation, result in the notes | yes |
| delete or archive | progress | deleted or archived | no |
| delete or archive | a new result | kept | yes |

On a conflict the Git driver takes the merged column and logs it; Daymark's sync
installs nothing and pauses for review.

Outside one claim the `mode` and the `note` stay **members** of one value: a note is
never spliced onto the other side's delegation, because a briefing that
belonged to the delegation the merge discarded would brief the wrong work. Two
devices that write different notes on an unclaimed marker resolve by later `at`,
so the losing briefing is dropped whole. A note write restamps `at` on an
unclaimed marker precisely so "most recent intent" is reachable for it, and a
later *clear* therefore beats an earlier edit rather than tying with it. On a
`claimed` marker a note write does NOT restamp, because there `at` is claim time
and names the claim.

Choosing the holder is a maximum over one total order, so orders of merging that
report no conflict agree. A merge event names the reason: `removal_wins`,
`completed`, `later_round`, `claim_holds`, `earlier_claim`, `later_intent` or
`same_claim`, with `result_filed` when a result was added to the notes. Afterwards
the marker is reconciled with the rest of the merged record, which can
additionally clear it with `cleared_on_non_task`, `cleared_on_proposal`, or
`cleared_on_close` (a merely `ready` marker on a task the other side closed, the
same normalization a local close performs).

**Known residual.** Three devices that merge in different orders can still end
apart when a merge on the way reports a conflict: on whether the task is still
delegated, because an `undelegate` may meet a marker that another merge already
settled, and on a task a third device closes, because the `state` merge's own rule
is not associative. Every such merge reports the conflict.

**TUI interaction.** `Tab` always focuses the agent prompt, including while a
read-only task panel is open. `p` inserts the selected task's stable id into
that prompt, and `y` copies the same stable id to the clipboard.
`:` opens the searchable, context-aware action palette; typing filters the
available actions, the arrow keys choose one, Return runs it, and Escape
cancels. `@` opens a searchable, fixed-size context selector for GTD `@` tags
(for example `@work` or `@home`). Typing filters and relevance-ranks the stable
list; arrow keys move the `❯` cursor without reordering choices. `Space` toggles
the cursor context (`●` marks every staged selection), Return applies the staged
set, and Escape cancels staged changes. Typing a context and pressing Return
still replaces the active set in one compact interaction. A leading **Clear all
contexts** row clears the staged set with Space or clears-and-applies with
Return. Multiple selected contexts match any selected context (OR within the
context facet); the `/` text filter composes with that group using AND.
Selected contexts are persisted in the TUI session and restored on the next
launch; contexts that no longer appear in the task set are pruned individually
on save. In list mode Escape clears `/` first, then the context group.
Direct shortcuts and palette entries invoke the same registered
actions. Return opens the read-only task-detail panel on the right in every
view; list navigation stays active and refreshes the panel for each newly
selected task. Return or Escape closes it. The existing `d` date and `r`
recurrence quick actions remain available. The sixth and final **Inbox** tab
composes two visibly separate intake sections: **Approvals** first, containing
only inert PROPOSED tasks with an `a approve · c approve+done · r reject`
hint, then accepted **Inbox** captures with their existing tree and inline `@`
contexts. `a` approves the selected proposal, `c` approves and completes it in
one undoable step (the store never completes a PROPOSED task, so `c` means
approve+done and nothing else), and `r` rejects it; registered shortcut
availability keeps project capture and recurrence behavior on their eligible
rows. Repeated decisions advance through the visible proposal queue. Once it
is empty, approval follows the accepted task when that task is visible, while
rejection uses the nearest selectable Inbox row. Both decisions participate in
undo/redo. A session saved on the former `approvals` view restores to this
combined Inbox tab.

Inside each of the two sections, rows are grouped by the project they sit under
— the same enclosing-section rule the Projects tab groups by — under a quiet
per-project heading carrying that group's count, so a triage pass stays inside
one theme. The groups run in the Projects tab's own order (soonest date, then
title) in both sections, everything unfiled gathers into one trailing group, and
a group with no rows in that section is not painted at all; a section whose only
group is the unfiled one paints no heading. A group heading counts the TASKS it
stands for, by the same rule the section badge counts by, so the headings sum to
the badge and neither number moves when a subtree is folded. Filing an intake
item — `tasks move`, which accepts a PROPOSED item — moves it between groups.
Grouping is presentation: selection
still follows task identity, the decision walk still advances through the
proposal queue as painted, and `tasks inbox` and `tasks list --proposed` are
unchanged flat listings.

The final tab label always shows both scoped counts, including zeroes, with the
Inbox count first and approval count second: `Inbox 4 | 2`. Both counts use the
active `@` context group and `/` text filter. The Inbox count additionally uses
the current unavailable-shown setting and the same INBOX-and-available rule the
`inbox` command applies;
proposals remain visible regardless of availability because they await an
owner decision. So the label never advertises work the current filters hide,
and the Inbox number is what `tasks inbox` would list. It is deliberately *not*
a count
of painted rows, and on the list views the two differ in both directions: tree
mode rides non-matching descendants along under a matching anchor for context
(they are on screen but are not that tab's work), and collapsing an anchor hides
its descendant rows without emptying the inbox (the fold's own `(n)` marker
accounts for those). A zero count renders no badge at all.

**Editable task-panel behavior.** With a read-only task panel open, `e` enters
editing at the first editable field and `Shift-Tab` enters at the last. `Tab`
continues to focus the agent prompt. In edit mode, `Tab` and `Shift-Tab`
traverse in their respective directions. Leaving a changed field validates and
immediately saves that semantic field before focus moves; an unchanged field
moves without IO.
Validation errors and conflicts retain focus and the pending, copyable buffer.
Opening a picker, scrolling, resizing the terminal, or resizing the panel is
not blur and never saves.

Edit-mode keys are fixed as follows:

| Key | Contract |
|---|---|
| `Tab` / `Shift-Tab` | Validate and save on blur, then move forward/backward only after success. |
| `Ctrl-S` | Save the focused field in place. |
| `Ctrl-O` | Save the focused field if needed and finish editing, returning to the read panel. |
| `Ctrl-K` / `Ctrl-L` | Grow/shrink through compact → standard → wide → focus without blur; in task-edit text fields `Ctrl-K` intentionally shadows kill-to-end, while the agent prompt keeps its current `Ctrl-K`. |
| `Escape` | Close an inner picker first. A dirty field requires a confirming second Escape before only that buffer is reverted; a clean field leaves edit mode. |

Return on a scheduled or deadline row opens one structured temporal control.
It combines a calendar, 15-minute time adjustment, all-day/floating/fixed mode,
searchable full IANA zones, and an earlier/later fold choice that appears only
for an ambiguous civil time. Closing the control changes only the field buffer;
the complete temporal value is validated and saved atomically by the normal
save-on-blur rules. Direct text entry remains available.

The key reader treats `Shift-Tab` (`\e[Z`), CSI keys, and ESC-prefixed Alt
bindings as complete sequences, including when input arrives across reads, so
a partial sequence cannot become a destructive lone Escape. The editor is
bound to the selected task's stable ID. External changes to the same owned semantic slice conflict;
unrelated task or same-task field changes may be adopted without overwriting an
active buffer. Missing targets are never rebound to a neighboring row.

Quitting with `Ctrl-C`, or `q` while a resize-suspended editor exists, requires
an explicit visible confirmation before any unsaved field buffer is discarded.
Repeated quit keys do not confirm that prompt; `y`/Return confirms and
`n`/Escape cancels while retaining the draft.

Field ownership and order are contractual: Title owns `title`; Priority owns
`priority`; Available from owns `scheduled`; On hold owns only the indefinite
`defer` marker; Deadline owns `deadline`; each date owns its documented
INBOX/recurrence side effects; Recurrence owns
`recur`; Lead time owns `lead` (and nothing else — the anchor stays the two date
fields'); Contexts owns `@` tags; Tags owns other non-`defer` tags; Notes owns
exact raw `body`; and State owns `state`, `closed`, recurrence completion, and
documented lifecycle effects. State is last, keeping high-impact changes out of
ordinary traversal. Parent/subtree placement is not an editor field: nesting is
handled at the store/move level. Manual ordering will use dedicated structure
actions in the unfiltered Outline tab described under [Nesting](#nesting), not
an editable form field.

Panel sizing uses named modes with content-cell breakpoints: 48 or more cells
may render short labels and controls inline; 32–47 cells stack them; 32 cells is
the editable minimum. Below that, the layout promotes to focus mode when it can
supply the minimum, otherwise it stays read-only and reports the required
width. Resize preserves task identity, focus, buffer, cursor, errors, picker
state, scroll, and edit-session identity.

Every successful blur is durable immediately. Consecutive writes in one edit
session may coalesce into one undo entry only when their non-nil session key
matches and the new exact `before` bytes equal the journal tip's exact `after`
bytes. CLI/external writes, undo/redo, reopening the editor, or any byte mismatch
breaks the group. If a successful Location or State patch removes the task from
the current view, the app immediately exits editing, selects a deterministic
nearby row, returns to the read panel or list, and explains where the task went.

The generated `?` help comes from `internal/tui/term/shortcuts` and includes the
detail-panel entry keys, every editor-owned key, and the panel resize actions.
The terminal form boundary is tested independently under `internal/tui/termform`.

`x` previews the number of completed roots and descendants that would move to
`archive.jsonl`; `y` confirms, while `n` or Escape cancels without writing.

`#` (and the Delete key) hard-deletes the selected live task — the TUI surface
of `tasks delete`. It always confirms first: a leaf asks once, a parent with
descendants opens a cascade confirm that names counts (children are removed, not
reparented). Recurring tasks are removed entirely rather than rolled forward.
`n` or Escape cancels without writing; after a successful delete, `u` / ctrl-r
undo and redo through the shared journal.

**Queued TUI agent requests.** Return in the agent prompt accepts the request
even while another request is running. The TUI executes accepted requests one
at a time in FIFO order; at most one autonomous harness may mutate the task
files at once. Each request snapshots the selected `provider:model` at submit
time, so `M` affects only subsequently submitted requests. The waiting queue is
capped at 100; a full queue or an unavailable selected harness leaves the
prompt intact and focused.

The footer streams the active request and reports the pending count. `A` opens
a scrollable, filterable Agent activity modal containing every retained prompt,
status, provider/model, and transcript. Results are session-only: the latest 50
finished requests plus every active/pending request remain available until the
TUI exits. Escape cancels only the active request and continues with the next
queued request. The action palette can cancel all waiting requests without
touching the active one. Quit with active or pending work requires explicit
confirmation, then cancels the live process group and discards the queue.

### LLM agent settings

`-p` and the TUI hand your request to an **agent** — an autonomous harness
(the local `claude` CLI, the Hermes agent, …) that acts on `tasks.jsonl` itself
through this CLI. Which harness and model are chosen from the same config file;
all keys optional, unknown keys ignored:

```
llm_provider = hermes            # selected harness (default: claude-cli)
llm_model    = qwen3.6:35b-a3b   # selected model (default: provider's first model)
claude-cli_models = sonnet,opus,haiku   # override a provider's model list
hermes_models     = qwen3.6:35b-a3b      # override Hermes' model list
cursor-cli_models = composer-2.5-fast    # override Cursor CLI's model list
hermes_command    = hermes       # override the binary a provider spawns
cursor-cli_command = agent       # override the Cursor CLI binary
hermes_provider   = ollama-launch # Hermes inference provider (passed as --provider)
ollama_url        = http://127.0.0.1:11434  # endpoint Hermes' availability probe hits
```

Built-in providers are `claude-cli` (models `sonnet/opus/haiku`), `hermes`
(default model `qwen3.6:35b-a3b`, driving a local Ollama model via Hermes' own
config), and `cursor-cli` (default model `composer-2.5-fast`). Cursor CLI uses
the local `agent` binary in non-interactive force mode; authenticate first with
`agent login` or `CURSOR_API_KEY`, and run `agent --list-models` to discover
model ids available to the current account. Its text output contains the final
assistant message rather than structured tool progress. The overall default
stays `claude-cli:sonnet`. The TUI's `M` key cycles the flattened
`(provider, model)` list. The header and agent activity use concise display
aliases for known entries (for example `claude:sonnet`, `cursor:grok`,
`cursor:composer`, and `hermes:qwen`) while configuration and CLI flags retain
the exact provider/model ids; unknown ids fall back to their full names. Adding
a new harness is one adapter class in `lib/llm/` plus a `Registry::DEFAULTS`
entry — see `docs/plans/llm-adapter-pattern.md`.

**Local models:** a pre-JSONL eval of models behind Hermes
(`eval/llm/results-2026-07-02.md`) selected `qwen3.6:35b-a3b` as the default
Hermes model. It was the only candidate that handled every tested task type
without corrupting the Org store, but it took roughly 2–4 minutes per request.
The overall default remains `claude-cli:sonnet`. Treat those scores as
historical until the harness is rerun against `tasks.jsonl`.

**Task refs.** Mutations take a `<ref>` — a case-insensitive substring of the
task title. Resolution rules:

- Exactly one open task matches → act on it.
- Zero matches → exit 2, message `no match: <ref>`.
- Multiple matches → exit 2, listing each candidate as `L<line>: <headline>`.
  The agent retries with a longer substring or an exact `L<line>` ref.
- `L<line>` (e.g. `L42`) targets the record on that 1-based file line — precise,
  but only valid until the file changes. Prefer titles.
- An exact `id` (e.g. `7f3a9c2e`) resolves unambiguously and is stable across
  edits — it wins over fuzzy title matching. Get one with `tasks id <ref>`.
- By default refs match **open** tasks only; `--include-done` widens.

**Task IDs.** Every record carries a stable 8-hex `id` field — the durable handle
for that task no matter how lines shift or the title changes. Migration and
`capture` mint them; `tasks id <ref>` is the repair path for a record somehow
missing one. Mutations locate their target by id (falling back to line + title
otherwise), so an out-of-band reflow or retitle can't misfire an edit onto the
wrong task. IDs must be unique — `check` reports a collision as an error.

**Dates and times.** Anywhere a date is accepted: `2026-07-15`, `2026/07/15`,
`07-15`, `7/15`, `7/15/2026`, `7/15/26`, `aug 1`, `august 1st`, `1 aug 2026`,
`aug 1, 2026`, `fri`/`friday`, `next fri`, `today`, `tomorrow`, `+3` (days from
today), `two weeks`/`in two weeks`/`two weeks from now`, and equivalent phrases
using digits or English number words with seconds, minutes, hours, days, weeks,
months, or years. Calendar units also have compact forms: `2d`, `2w`, `2m`
(months), and `2y`. `next week`, `next month` (same day next month, clamped to
the last day if the target month is shorter), and `next year` remain convenient
one-unit spellings. The CLI and TUI share `internal/temporal`. Bare
month-day (numeric or by name) in the past rolls forward a year; an explicit
year is always respected as-is.

Bare numeric dates with no 4-digit year (`7/15`, `7/15/26`) are ambiguous
between month-first and day-first — `date_order = mdy` (the default, US
month/day/year) or `date_order = dmy` in the config file, or `TASKS_DATE_ORDER`
env, picks the reading. `tasks config` reports the resolved value, the TUI's
date fields honor it, and the HTTP API publishes it as `/meta` `date_order`.

Second-, minute-, and hour-relative phrases create a timed value from the
current instant. Stored times have minute precision, so a result carrying
seconds rounds up to the next minute rather than becoming earlier than the
requested boundary. A clock-relative duration already identifies an exact side
of a DST overlap, so combining it with `--fold` is refused. `due`, `schedule`,
and timed `defer` also accept `today
5pm`, `tomorrow at 09:30`, `fri noon`, `2026-07-20 17:00`, and
`2026-07-20T17:00`. A time without a zone is floating in the configured
evaluation zone. `--timezone
Europe/London` makes it fixed; `--floating` explicitly selects floating mode;
`--fold later` selects the later instant during an ambiguous DST fold. A bare
time is rejected, as are explicit wall-clock seconds, time-zone abbreviations,
numeric offsets, unknown IANA zones, and nonexistent local times.

The same three modifiers can also be written as trailing words — an IANA zone
id, `UTC` (any case), or `floating`, then optionally `fold=earlier` / `fold=later`
(`fri 4pm Europe/Berlin`, `2026-11-01 01:30 America/New_York fold=later`). That
is the only spelling a single text field has, so the TUI's date fields and
`GET /dates/parse` use it, and `due`, `schedule`, `defer`, `capture
--due/--scheduled`, and `due --explain` accept it too. Naming the zone or the
fold both as a flag and as a word is refused. A zone word must contain a
letter, so a numeric date such as `7/15` is never mistaken for one. The shared
reader is `temporal.ParseText`.
`TASKS_TIMEZONE` overrides the config's
`timezone`; `time_format = 12|24` affects human output only.
If a later configuration-zone change makes a stored floating civil time
nonexistent, CLI/API reads fail safely with a corrective error instead of a
trace or partial result. The TUI reports the same error and temporarily
projects in UTC so the value can be edited.

**Availability and deferral.** `scheduled` is the task's single
available-from/start/defer-until value; `deadline` is its independent due value.
An open task is available on and after the exact `scheduled` boundary, and a future value filters it
out of `agenda`, `next`, `quadrants`, `inbox`, and the default `list`. The
semantic `defer` marker now means an indefinite **On Hold** state
(Someday/Maybe), not another date. A task retains its lifecycle state while
unavailable.

Availability is ancestor-aware. A task is available only when neither it nor
any task ancestor has a future available-from date or an On Hold marker. Closed
ancestor rows are skipped for lifecycle rendering and their open descendants
are hoisted, but those ancestors remain in the ancestry chain for availability:
their timed and On Hold constraints still propagate. When several timed
ancestors block a task, the latest boundary wins; an On Hold marker wins over every
date or time. `defer <ref> <date-or-date-time>` sets availability without moving `deadline`;
`someday <ref>` holds indefinitely; `activate <ref>` clears the task's own hold
and any own future available-from date (over HTTP, `POST
/api/v1/tasks/{id}/activate` runs the same application operation). `list --unavailable` (`--deferred/-D`
compatibility alias) reviews all effective blockers, while
`list --someday`/`--on-hold` matches only an own indefinite marker. In the TUI,
`Z` reveals unavailable rows and `z` accepts a date/time, `someday`, or `now`.

**Proposals and approval.** `PROPOSED` is a lifecycle category separate from
accepted open work. `propose` creates an inert task, while `approve` transitions
it to INBOX and `reject` transitions it to CANCELLED with a `closed` date.
Repeatable `--note` on `reject` (and on `cancel`) records withdrawal rationale
on the body, visible in `show` — the same join semantics as `propose --note`.
A reject also stamps `rejected` with the day the decision was made, in the same
write as the state change. That marker is the whole difference between a declined
proposal and an ordinary cancellation — `CANCELLED` alone cannot say which — and
it is what the `--rejected` scope and `unreject` both read. It is valid only on a
`CANCELLED` task: any write that moves the task off that state drops it, `check`
reports it as an error anywhere else, and the merge driver carries it with the
winning state exactly as it carries `closed`. "Recent", for both `list
--rejected` and the TUI's reveal, means declined within the last **30 days** of
the reader's today (`taskquery.RejectedRecentDays`, one constant both surfaces
read).

Proposals appear only through the explicit `list --proposed` scope, direct
`show`, and the approval section of the final TUI Inbox tab. The proposed scope
is a decision QUEUE, so it is handed over in the shared **triage order** —
priority `A` > `B` > `C` > none, then the soonest deadline-or-scheduled boundary
inside a band, undated after dated inside that band, canonical file/DFS order
breaking a full tie. Priority strictly dominates the date: a `C` due tomorrow
still sorts below an undated `A`. The same order applies to `list --proposed`
(text and `--json`), the TUI Inbox Approvals section, and
`GET /api/v1/tasks?scope=proposed`, because all three call one core function
(`taskquery.Queries.RankByPriorityThenDue`, which also ranks `--agent-ready`).
The default `--open` list, agenda, and Outline are unaffected and stay in
file/DFS order. Proposals stay out of agenda, next, quadrants,
inbox, project rollups, Outline, and the default open list. `priority`,
`retitle`, `tag`, `note`, and `move` all resolve a proposal so its presentation
and its place in the tree can be corrected before the decision; none of them
changes its state. They cannot recur
or transition directly to DONE. Approval/rejection are checked atomic Store
mutations with revision support in the application/API, undo history, and
leaves-first handling for proposal trees. A proposal is retained live until it
is approved or rejected; archive sweep treats it as a non-closed descendant,
so it cannot disappear inside a closed ancestor.

`approve` and `reject` take one ref or several, up to 200. Several refs are one
decision about several proposals: every ref is resolved first, then one write
decides them all, so there is one history entry (`approve 3 proposals`) and one
`undo` restores every one of them to `PROPOSED`. The batch is all or nothing. A
ref that does not resolve exits 2 before anything is written, as it does alone.
A task that cannot take the decision refuses every ref: it is not a proposal,
it is named more than once, it has a proposed descendant the command leaves
out, or (with `--done`) completing it would close a task beneath it that has
follow-ups, a weather hold or a place in a chain, or that repeats by a value a
newer Tasks wrote. stderr then has one line per task at fault, `<id> <title>:
<reason>`, followed by `no proposal was <verb> (nothing was written)`, where
`<verb>` is `approved`, `approved + completed` (with `--done`) or `rejected`,
and the exit code is 1. The id leads each line because two proposals may share
a title. Refusals are reported in two stages: when any ref fails its own checks
(not a proposal, named twice, a proposed descendant left out), only those are
named, and a ref that would be refused only when the write is committed (the
`--done` cases above) is named on the retry. More than 200 refs is a refusal of the command
as a whole: the reason, then the same closing line. Leaves-first is asked of the
refs together, so a proposal tree named whole is decided in one step whatever
order its refs are given in. `--done` and `--note` apply to every ref.

With `--json`, a refused batch also prints one error object on stdout:
`{"error", "action", "ids": [<id>…], "items": [{"id", "title", "error",
"message", "proposed_descendant_ids"?}…], "message"}`. `ids` and `items` name
the tasks at fault in the order the refs were given and are empty when the
refusal is about the command as a whole; `message` is the text stderr got.

A single ref behaves exactly as before, down to its history label (`approve
proposal: <title>`) and its refusal, which is the bare reason on stderr with
nothing on stdout.

In the TUI's Inbox tab, `R` shows/hides the recent declines inside APPROVALS
(hidden by default, and the reveal is per-session rather than durable), and `a`
on a revealed live reject restores it — the same one-write restore as `tasks
unreject`. An archived reject is shown for the record, labelled, and not
restorable.

HTTP clients use `scope=proposed` or `scope=rejected` and the explicit
`POST /api/v1/tasks/{id}/approve`, `/reject`, or `/unreject` intent routes with
`If-Match`; all three return the transitioned task plus its new ETag. Reject may
optionally carry a `notes` body field; approve may carry a `delegate` body field
(see Approve and delegate above; any other member is `422`) and unreject takes
no body.
Approve additionally accepts `?complete=true`, which completes the accepted task
in the same write and returns it `DONE`.

**Approve and delegate.** An approval can also delegate the accepted task in
the same write, which is one journal entry and one undo step, single or batch:

```sh
tasks approve <ref>... --delegate <mode> [--agent <name>] [--note <text> | --note-file <path|->]
tasks approve <ref>... --agent <name>          # agent decides (stored as mode open)
tasks approve <ref>... --to <email> [--delegate <mode>] [--keep-state] [--note …]
```

The delegation inputs are the `delegate` verb's and are held to its rules
(mode vocabulary, address shape, agent-name grammar, note length) once, before
anything is read; a bad one refuses the whole decision with the `delegate`
verb's own sentence. With `--agent` the mode may be left out: the agent decides
how far to go (`mode: open`). The pool always needs a mode. Every task decided in the write lands in **TODO**, not
INBOX: delegating is the triage. The **roots** of the decision (decided tasks
with no decided ancestor) carry the marker; a proposed child decided with its
parent is approved beneath it, undelegated. A root delegated to a person lands
in **WAITING** unless `--keep-state`. `--done` is refused alongside a
delegation (`a completed task cannot be delegated`), and so is a delegation on
`reject`. Output: `approved → agent-ready (research) for clara: <title>`,
`approved → delegated → pat@example.com (refine, WAITING): <title>`, or for
several refs `approved 3 proposals → agent-ready (research) for clara`; with no
mode, `approved → agent-ready (agent decides) for clara: <title>`. The
history label is `approve and delegate proposal: <title> → clara (research)`
or `approve and delegate 3 proposals → clara (research)`; the pool reads
`agent pool (research)` and a person their address (plus ` (<mode>)` when
given). `undo` restores PROPOSED with no marker, byte for byte. A refused batch
reports like any other batch refusal. HTTP: an optional `{"delegate": {…}}` body
on `POST /api/v1/tasks/{id}/approve` and a `delegate` member on `POST
/api/v1/proposals/decisions`, the same object `POST /tasks/{id}/delegate`
takes; `?complete=true` (or `"complete": true`) with a delegation is `422`. The
mutation summary's action is `approve_delegate`.

Several proposals are decided in one write with `POST
/api/v1/proposals/decisions`: `{"action": "approve" | "reject", "items":
[{"id", "revision"}], "complete": true, "notes": ...}`. It is the same
application command several CLI refs run, with the same all-or-nothing rule,
history label and single undo step. Each item carries the `revision` its task
was read with, in place of `If-Match`, and a refusal names every refused item
in `details.ids` and `details.items`, in the same two stages as the CLI: items
refused only at commit are named once every item passes its own checks. `capabilities.batch_decisions` advertises
it. `cmd/tasks` parity tests drive both surfaces over the same files and
compare the bytes they write.

**Delegation and pickup.** An accepted live task can carry one optional
`delegation` object naming who holds the next action: a person (`kind: human`,
an email `assignee`, status `delegated`) or the agent pool (`kind: agent`,
status `ready` until a worker claims it and `claimed` after).

A delegation has three orthogonal parts: **who** (the person or the pool),
**mode** (what kind of delegation this is — `refine`, `research`, or
`implement` by default, and whatever `delegation_modes` says on a configured
store), and **note** (the briefing the receiver reads). The mode is
required for an agent, which needs to know its authority before it picks the
task up, and **optional for a person**: a human delegation carrying
`mode: refine` means "Pat, this is a refine — tighten the task, don't build
it", exactly as it does for an agent. It changes no lifecycle rule and grants
no permission the person did not have; it is a statement of what was asked
for, and it is what makes a human and an agent delegation the same shape. The
mode vocabulary is one set for both kinds, read from a single seam carried on
the store, so configuring it changes both at once — and every surface that
quotes it, including `tasks help`, the `delegate` usage line, the TUI `?`
overlay, and the API's vocabulary document. The `note` is free
text for the receiver — how to work on it, where the work should land, what to
avoid — at most 2000 characters, paragraphs allowed, control characters
refused. It is primarily read by agents.

All three parts are written by **one** `delegate`, which is one store write and
therefore **one undo step**. No surface composes a delegation out of a delegate
followed by a note write.

| spelling | effect |
| --- | --- |
| `delegate <ref> <mode>` | agent-ready at that mode; an existing note is kept |
| `delegate <ref> <mode> --note "<text>"` | the same, plus the briefing |
| `delegate <ref> <mode> --note-file <path>` | the briefing read from a file |
| `delegate <ref> <mode> --note-file -` | the briefing read from stdin |
| `delegate <ref> --to <email> [<mode>]` | hand to a person; sets WAITING unless `--keep-state` |
| `delegate <ref> --note <text\|off>` | rewrite or clear the briefing on the delegation that already exists |
| `delegate <ref> <mode> --agent <name>` | agent-ready, reserved for one named agent |
| `delegate <ref> --agent <name>` | reserved for that agent, agent decides how far to go (`mode: open`) |
| `delegate <ref> <mode> --agent any` | back to the unreserved pool (`none`, `off`, `pool` too) |

`--note` and `--note-file` are mutually exclusive; passing both is refused
rather than resolved, because a caller that passed both meant one of them.
`--note-file -` exists so an agent writing a long briefing does not have to
fight shell quoting.

**Clearing a note** uses the work reference's words: `--note off`, `--note
none` (case-insensitive), or an empty `--note ""`. Those two words are
reserved mode names (see `delegation_modes` under Global conventions), so a clear instruction can never be
mistaken for a mode — and one clearing spelling across the delegation surface
is one thing to remember rather than two. The cost is that a briefing whose
entire text is the word `off` is not expressible, which is the trade `work_ref`
already makes. Over HTTP the canonical spelling is `"note": null` or `""`;
`off`/`none` are accepted there too so the surfaces agree.

**An omitted note is not a cleared note.** `delegate <ref> implement` on a task
that already carries a briefing keeps it: silently erasing instructions because
the owner restated the mode would be the worst reading of an absent field. Over
HTTP that is the difference between the `note` member being absent and being
`null`.

The three parts render everywhere: `show` prints the mode and the briefing in
full (a briefing the receiver must act on is not truncated where it is read),
`list --delegated` and `list --agent-ready` print the mode in the headline and
a one-line preview of the note beneath it, and `--json` carries both as members
of the `delegation` object on every one of those commands. The `--agent-ready`
JSON is what an agent heartbeat reads, so the note is present there in full.

**The transition stamp is stored in UTC and read locally.** `delegation.at` is
written as an RFC 3339 UTC instant (`2026-08-28T00:46:44Z`) and keeps that
spelling on disk, in every `--json`, and in every API payload — a machine
reader must never have to guess the viewer's zone to compare two claims. Every
**human** print of it projects into the configured `timezone` and `time_format`,
the same path deadlines and scheduled values already take: `show` prints
`(since thu 08-27 5:46p)`, or `(since thu 08-27 17:46)` under `time_format =
24`; the TUI detail panel paints that same rendering; and a conflict that names
a holder names the same local instant on stderr. A stamp from a year other than
the reader's own carries that year (`since sun 2023-08-27 5:46p`), so an old
handoff can never render as yesterday's. "When did I hand this off?" is
the one delegation question, and answering it in UTC made it a timezone
conversion on a screen where every other date was already projected. A stored
`at` this build cannot parse is printed exactly as stored rather than dropped —
a field a person can see and question beats a field that quietly vanished.

**Named agents.** An agent delegation may carry an optional `agent`, which
reserves the task for one named agent: `delegate <ref> <mode> --agent clara`.
The name follows a grammar of its own, `[A-Za-z][A-Za-z0-9._-]{0,63}`: no `@`,
so a mistyped email or a context can never become an agent, and `any`, `none`,
`off` and `pool` are reserved because they are the clearing and filter words.
Names compare case-insensitively and are stored as written. A `ready` marker
with `agent` can be claimed only by a worker whose agent, read from its id by
the identity rule in [agent-slug.md](agent-slug.md), is that agent
(case-insensitively): `clara` and `clara/claude-opus-5/9a11d0c2` both claim a
task reserved for `Clara`. A worker id that names no agent or another agent gets `conflict: reserved for clara` (exit
1; `--json` adds `"reserved_for"` with `"holder": null`). A claim keeps `agent`
beside the claiming `assignee` as provenance, `release` returns to `ready` with
it kept, and `undelegate` clears all of it. A `delegate` that omits `--agent`
keeps an existing reservation (the note's rule), `--agent any` (or `none`,
`off`, `pool`) clears it back to the pool (with no mode it keeps the task's
current agent mode, unless that is `open`), and handing the task to a person
drops it. `--agent` with `--to` is refused. A recurring task carries `agent`
forward with the mode. Over HTTP the `delegate` body's `agent` member follows the
note's three cases: absent keeps, `null` or a clearing word clears, a name
reserves.

**Agent decides: `mode: open`.** `--agent <name>` with no mode (or an HTTP
`agent` with no `mode`, or the mode `open` stated) reserves the task and leaves
it to that agent how far to go. It is stored as the built-in mode word `open`
rather than as a missing mode, because a Tasks before 1.26 refuses an agent
marker with no mode (and with it every write to the library) while it only
warns about a well-shaped mode outside its vocabulary. `open` is valid only on
an agent delegation with a named agent: on the pool or on a person it is
refused (`an agent-pool delegation needs a mode, one of refine/research/implement;
name an agent (--agent) to leave the mode to it`). It is accepted whatever
`delegation_modes` says and is reserved, so a configured vocabulary that lists
`open` is ignored with a warning like one that lists `off`. The pool always
needs a real mode: `delegate <ref> --agent any` with no mode restates the
task's current agent mode, and is refused when that is `open`. A stated mode is
what is written: `delegate <ref> --agent clara` on a task delegated in
`research` leaves the mode to clara. Rows print `agent-ready (agent decides)
for clara: <title>`, `show` prints `agent-ready (agent decides) for clara`, and
`--json` keeps `"mode":"open"`.

`list --agent-ready --agent clara` lists only the tasks reserved for clara,
`--agent none` (or `off`, `pool`) only the unreserved pool, and `--agent any`
everything, which is also what `--agent-ready` alone lists. `--agent` is valid
only with `--agent-ready`. A reserved row prints `agent-ready (research) for
clara: <title>`, and `--json` carries `delegation.agent`. HTTP: `GET
/api/v1/tasks?scope=agent_ready&agent=clara` (`agent` only with
`scope=agent_ready`, `422` otherwise).

**Older Tasks and reservations.** A Tasks before 1.26 keeps `agent` on most
rewrites, but its `delegate` rebuilds the marker from the fields it knows (so
restating the mode there drops `agent`) and its `claim` ignores the
reservation. A reservation is therefore enforced only when every writer of the
library runs 1.26 or later. Nothing becomes unreadable: an older `check`
reports `agent` as an unknown delegation key and `open` as a mode outside its
vocabulary (warnings), and a claim an older writer took by another worker id is
not an error here either. An older release cannot make its own delegation
writes (claim, note, work reference) on a task whose mode is `open`, because it
checks the marker it writes against its vocabulary; its other writes, and
`undelegate`, work.

**Recent targets.** `tasks delegation-targets [--json]` lists where work was
recently delegated: newest first, one entry per target (a named agent, the
unreserved pool, or a person; names and addresses compared case-insensitively)
with the mode it was last used with, from live and archived markers, at most
12. `--json` is an array of `{"kind", "agent", "assignee", "mode", "at"}`, with
`agent` null for the pool and for a person, `assignee` null for an agent, and
`mode` null for a person given none (`open` for an agent left to decide). It is read from the task data rather than
config, so it syncs: a phone that never saw `delegation_agents` still offers an
agent once anything was sent to it. Agents also introduce themselves: an agent named in a proposal's
`proposed_by` (kind `agent`) or holding a claim joins the list, deduplicated
with past delegations, so an agent that has proposed or claimed anything is
offered on every device with no config. Agent names are reported lowercase
(clients capitalize for display). A proposer name or worker id names its agent
by the shared identity rule in [agent-slug.md](agent-slug.md): a worker id
`claude-code/claude-opus-5/9a11d0c2` names its first path segment when that is
a valid agent name, a name that is already a valid agent name is kept, and
any other display name is slugged (`Claude Code` is `claude-code`). An identity that names no agent (`42`,
`Claude Code/x/1`) is left out. A target's `at` is its newest activity of any kind;
its `mode` is the mode of its newest delegation, null for an agent that has
only proposed or claimed. HTTP: `delegation_targets` in `GET
/api/v1/snapshot`.

`PROPOSED`, closed, and archived tasks refuse delegation with an error naming
the state. Approval and delegation are two owner decisions, which `approve
--delegate` can make in one write (see Approve and delegate). Human delegation sets WAITING by default
(`--keep-state` opts out) because that is exactly what WAITING encodes, and
replacing that person with the agent pool leaves WAITING again — agent-ready
work is actionable. Agent delegation otherwise never changes lifecycle state,
and a WAITING the owner set on an undelegated task is left alone. Closing a
task clears an
unclaimed marker (nothing happened yet) and retains a claimed or human one
verbatim as provenance into the archive, `work_ref` included.

**Recurring tasks roll the standing intent forward.** Completing a delegated
recurring task does not close it, so there is nothing to keep as provenance:
the next occurrence inherits the *intent* — the agent `mode`, or the person the
task is delegated to — always **unclaimed**, with a fresh `at` and **no**
`work_ref`. Anything saying the work already started belongs to the cycle that
just finished; carrying a claim over would hand the new occurrence to a worker
who never picked it up (invisible to `--agent-ready`, unpickupable by anyone
else). To stop a standing delegation, the owner `undelegate`s — completing a
cycle will not.

**Identity and reference validation.** `assignee`, the worker id, and
`work_ref` all refuse C0 controls, `DEL`, the C1 block, and Unicode whitespace
(NBSP, U+2028/U+2029, and the ideographic space are not separators, so a
plain "no whitespace" rule let all of those through). These strings are
rendered raw by `show`, `list --delegated`, the TUI detail panel, and the
conflict line that names a holder, so a worker id carrying `\e[2K\e[1A` would
rewrite the terminal of the agent that *lost* a claim race; the bytes are
refused at the schema boundary instead of sanitized at four surfaces. A human
`assignee` must additionally be address-*shaped* — non-empty local part,
exactly one `@`, dotted domain — so `@work` (muscle memory from the TUI's
context filter, one keystroke from silently moving a task to WAITING) and
`pat@localhost` are refused. `assignee`/worker ids are bounded at 200
characters, `work_ref` at 500, and the delegation `note` at 2000 — enough for a
real briefing, and short enough to keep one JSONL line readable; longer content
is task content and belongs in the body. The note may contain paragraphs
(newlines are escaped in JSONL) but no other control characters, for the same
terminal-safety reason as the identifiers above. A `mode` on either kind of
delegation must be a member of the mode vocabulary at the moment it is
**written**; a refusal quotes the set back. Membership on disk is a softer
rule: a stored mode of the wrong SHAPE is an error, but a well-shaped mode the
current vocabulary does not list is a `check` warning and nothing more, because
which words are listed is a setting and settings change. Nested keys inside `delegation` that this binary does not know are **preserved** across a rewrite (a claim from an older binary
cannot silently drop a newer one's field) and reported by `check` as a WARNING,
not an error — the same forward-compatible posture the top-level schema has.

The one hard guarantee is **single pickup**: `claim` is a compare-and-set from
`ready` to `claimed` performed under the store mutation lock, so two workers
can never both believe they own a task; a list read never grants ownership, and
the loser gets a conflict naming the holder. There are deliberately no leases,
renewals, or liveness tracking — a crashed agent leaves a visibly claimed task
until the owner clears it with `undelegate` or `release --force`. `release`
requires the matching worker id unless the owner forces it, and revocation
wins: after `undelegate` a stale worker's `release`/`workref` fail their
worker-match precondition.

**Handing work in and sending it back.** The worker holding a claim can say what
it is doing and hand its work in; the owner then accepts it or returns it.

- Both writes name the claim they belong to: `--worker`, and `--claimed-at` with the
  `delegation.at` the claim returned. The same worker can hold the task again after
  a send back, and a late retry must not answer the new round. Either one not
  matching is a `conflict`.
- `progress <ref> "<line>" --worker <id> --claimed-at <stamp>` keeps one line, the latest. At most one
  is written every 15 seconds per claim, because each rewrites the file and goes
  to every device. One sent sooner exits 0 without writing and says when the next
  will be taken (`"written": false, "retry_after_seconds": n`). Nobody needs to
  wait or retry. It makes no undo step and changes neither the task's revision
  nor `updated`, so an open editor is not disturbed. Refused once a result waits.
- `result <ref> "<summary>" --worker <id> --claimed-at <stamp>` stores the result and leaves the task
  open and `claimed`. That is the awaiting review state; there is no fourth
  status. A claim hands in once: sending the same result again writes nothing, and a
  different one is refused. A worker takes a result back with `release`.
- The owner **accepts** with `done`, like any other task. The result and its claim
  are part of the state baseline `done` checks, so a result that changed since it
  was read is not accepted unseen. A one-time task keeps
  the result on its marker into the archive.
- `send-back <ref> --note "<text>"` returns the marker to `ready` with the note in
  `delegation.sent_back`, a fresh `at`, no `assignee`, and a reservation for the
  agent that did the work (an existing reservation is kept). One undo step.
  Refused when no result is waiting.
- A result is never dropped silently. `send-back`, `undelegate`, `release` and a
  recurring completion add `- Result from <agent>: <summary>` to the
  notes, and `send-back` adds `- Sent back: <note>`. The
  entries have no date, so two devices filing one result write the same text.
- The next claim keeps `sent_back`, so the worker reads it beside the briefing.
  A new `delegate` to the same kind keeps it too; one to a person drops it.
- `send-back`, and accepting a claimed recurring task, add one to
  `delegation.round` in the file, which is how the decision beats the claim it
  ended on another device. Only the merge reads it and no surface prints it.

The engine does not stop a worker from completing a task itself, because a
completion does not say who made it. The agent contract does: an agent hands in a
result and leaves the completion to the owner unless the briefing says otherwise.

Single pickup is guaranteed on *this* device. Across devices the holder is
chosen by a single total order (see Multi-device Git merge plumbing above), and
only `undelegate`, a removal, always wins there. In particular an owner's
`release --force` racing a worker's concurrent write on another device **loses**
the merge, because a `claimed` marker outranks a non-claimed one; a one-sided
release can be overturned when the devices meet. Use `undelegate` when you mean
"this is no longer theirs, whatever else happened".

All nine operations are revision-aware typed
shared application commands (`delegate`, `undelegate`,
`claim_task`, `release_task`, `set_work_ref`, `set_delegation_note`,
`report_progress`, `submit_result`, `send_back`), journaled and, progress aside,
undoable; the two composed ones (the WAITING default, a release note) fold
their second write into the same undo step. Heartbeat agents discover work
through `list --agent-ready --json` and read their authority from
`claim --json`.

**Over HTTP** the same nine are `POST /api/v1/tasks/{id}/{delegate,undelegate,
claim,release,send_back}` and `PUT /api/v1/tasks/{id}/{work_ref,delegation_note,
progress,result}`. Each requires `If-Match` like every
other task write (`progress` and `result` also take `If-Match: *`, because the
matching claim is their precondition), and the precondition is compared inside the store's own
delegation transaction — it is honoured, not accepted and dropped. A success is
`200` with the whole canonical task and a fresh `ETag`, so a worker claims and
reads its authority in one round trip. A claim on a task reserved for another
agent is `409 conflict` with `details.reserved_for`. A lost claim race is `409 conflict` with
`holder` and `at` as their own detail fields rather than as prose an agent
would have to re-parse; a stale precondition is `412`; a mode outside the
configured vocabulary is `422` quoting the set that was actually enforced. The
`delegate` body's `kind` is inferred when unambiguous (an `assignee` means
`human`, a bare `mode` means `agent`) and an explicit `kind` always wins.

Normal create, move, and state operations cannot strand accepted descendants
beneath a proposed task — `move --under` a proposal is offered only to another
proposal, and the store refuses the accepted case outright. In particular, transitioning an accepted parent to
PROPOSED refuses while any accepted descendant remains. The explicit
leaf-first approval command is the narrow exception: it may temporarily accept
a proposed leaf beneath a proposed parent so the parent can be decided next.

Date-only deadlines remain on time for their whole calendar date. Timed
deadlines become overdue strictly after their resolved instant and sort by that
instant; same-day all-day deadlines sort after timed ones. Times affect task
semantics only. They do not schedule reminders or notifications.

#### Restore an archived task or section

```sh
tasks restore --sections --json
tasks restore aaaaaaaa --dry-run --json
tasks restore aaaaaaaa --if-match "$revision" --json
```

Use the archived ID of the task or section. Preview with `--dry-run`.
Inspect `data.destination_title`, `data.fallback`, `data.state` and
`data.descendant_count`. For a section, `data.destination_kind` says what
it lands in (`area`, `projects_root`, `subsection`, `top_level`, ...): an
archived project marked `"role":"project"` goes back under its area while
that area is live and open, and under the Projects heading otherwise,
keeping its marker. A section that would come back as a project or area
whose title another live project or area has is refused. Pass the preview’s `meta.store_revision` to
`--if-match` to reject intervening changes. Without that flag the CLI
reads the revision immediately before writing. `--keep-closed` preserves
the selected record's status. Use the same flags when previewing and
applying. HTTP offers `GET /archive/sections` plus `GET` and `POST` on
`/archive/{id}/restore` with optional `?keep_closed=true`. POST requires
the quoted preview revision in If-Match and an empty body.

Restoring moves that record and its descendants. IDs, notes, dates and
descendant statuses survive. A selected closed task reopens in TODO or
INBOX. A declined proposal returns to PROPOSED. A selected closed section
reopens. The original parent is preferred when present, open and eligible.
If absent, still archived or unknown on a legacy record, tasks go to Inbox
and sections go to Projects. The write can create a missing fallback
heading. A name collision between sections, duplicate live ID, unusable
fallback or excessive subtree depth stops the move. One undo restores
both files.

#### Import from other apps

```sh
tasks import preview export.csv --json
tasks import apply export.csv --token "$token" --json
tasks import preview export.csv --select 1,4,7 --duplicates keep --completed exclude
tasks import apply export.csv --token "$token" --select 1,4,7 --duplicates keep --completed exclude
```

`import preview <file>` reads a task file from another app and prints a
proposal. It writes nothing. `import apply <file> --token T` writes exactly
that proposal in one undo step. Pass `-` to read the file from standard
input. The engine reads UTF-8. A file, or standard input, that starts with a
UTF-16 byte order mark is converted to UTF-8 before it is read, and the
token binds the converted text, so a UTF-16 export previews and applies
like the same text in UTF-8; UTF-16 that is not whole is refused, and
without the mark nothing is assumed. Formats, what each one loses, the codes
of losses and warnings and the JSON interchange format are in
[Importing tasks from other apps](import-format.md).

Options for both commands, which must be the same on the preview and the
apply because the token covers them:

| Option | Meaning |
|---|---|
| `--format todoist\|json\|ics\|csv\|text` | Declare the format. Without it the format is detected from the file's structure, and a file that matches none is refused. Plain one-task-per-line text is never detected and must be declared. |
| `--into <section>` | File everything under this project or section (an id, or a name matched like a capture's `--project`). Without it, tasks go to Inbox and source lists become projects under Projects. |
| `--column field=Header` | Generic CSV only, repeatable: feed an import field from a named column. `field=-` leaves a field unmapped. |
| `--date-order mdy\|dmy` | How to read an all-numeric date. Defaults to the configured `date_order`. |

The selection, for both commands. On a preview it is the choice whose
outcome the proposal states; on an apply it is what is written. It is not
part of the token, so one proposal can be previewed with several selections
and applied with any:

| Option | Meaning |
|---|---|
| `--select 1,4,7` | Import only these proposal refs. Without it, every item. |
| `--duplicates skip\|keep` | `skip` (the default) leaves out tasks flagged as likely duplicates. Projects are never duplicated: an existing open project of the same name takes the new tasks. |
| `--completed include\|exclude` | `include` (the default) imports completed and cancelled tasks as closed. |
| `--ancestors carry\|flat` | What happens to the parents of an imported item that are not imported themselves. `carry` (the default) creates each one as an open container with its title only, so the item keeps its place. `flat` files the item under the nearest parent that is imported or exists, and failing that at the destination. A parent that matches a task or project already in the library is never carried: the item goes under the existing one. A carried parent is filled in when a later import includes the parent itself. |

For `apply` only:

| Option | Meaning |
|---|---|
| `--token T` | Required. The `data.token` a preview printed. |

`import preview --json` prints `{data, meta: {store_revision}}`. `data` holds:

- `token`, `format`, `format_detected`
- `destination`: `{default, tasks: {id, title, exists}, projects: {…}}`. An
  `id` of `null` with `exists: false` is a heading the apply will create.
- `selection`: `{refs, duplicates, completed, ancestors}`, the selection the
  outcomes describe with its defaults spelled out; `refs` is `null` when
  every item is chosen
- `counts`: `items`, `tasks`, `projects`, `completed`, `duplicates` (every
  likely duplicate, a matched project included), `duplicate_tasks` and
  `duplicate_projects` (the two kinds apart; they add up to the total),
  `duplicates_in_library`, `duplicates_in_file`, `untitled_skipped` (items
  of a `tasks-import/1` document left out because they had nothing in them,
  reported once by an `empty_item_skipped` warning; an item that only lacks
  a title is imported as "Untitled" and is not counted), `items_with_losses`,
  `losses`, `warnings`, `will_create` (how many records applying the
  selection creates, carried parents included), `will_carry` (how many of
  those are carried parents), `will_detach` (how many items would be
  filed away from their parent in the file) and `will_fill` (how many
  containers an earlier import brought along are filled in; they are
  changed, not created, and are not part of `will_create`),
  `will_show_in_inbox` (of the tasks written, how many end in the state
  `INBOX`) and `will_show_by_date` (how many are open and have a start
  date or a deadline; a dated task filed in the Inbox is `TODO` and shows
  by its date, not among the Inbox items)
- `limits`: `max_bytes`, `max_items`, `max_depth`
- `mapping`: `[{source, target, rule}]`, the rules this format was read by,
  in words
- `columns`: `[{column, field}]` for generic CSV; `field` is `null` for a
  column that is not imported
- `items`: one object per task or project in file order, with `ref`,
  `parent_ref`, `kind` (`task` or `project`), `title`, `state`, `priority`,
  `tags`, `scheduled` and `deadline` (`{date, time?, timezone?}` or `null`),
  `recurrence` (`{source, rule, description, next, from_completion,
  next_assumption}`; `next` is the three dates the engine would roll to, and
  for a repeat counted from completion `next_assumption` says in words that
  they assume on-time completion), `notes`, `links`, `completed`, `closed`,
  `source_id`, `line`, `depth`, `losses` (`[{code, field, value, kind,
  reason}]` with `kind` `dropped` or `changed`; `code` is the stable name
  of the reason and `reason` a sentence about the file that names no
  application, so a host may show it as it is or map the code to its own
  words), `warnings` (`[{code, message, field, value, line}]`; the codes of
  both are listed in [the format document](import-format.md#codes)), `duplicate` (`{of, reason, matched_id, matched_in,
  matched_ref, container}` or `null`; `of` is `library` or `file`, `reason`
  is `source_id` or `title`, and `container` is `closed`, `archived` or
  `unavailable` when the matched task is a container an earlier import
  brought along that is no longer filled in, and `null` otherwise), `fills`
  (`{id, sets, kept}` or `null`: set when the item is the rest of a
  container an earlier import brought along with its title only; `sets`
  names the fields the container would be given and `kept` the fields it
  keeps its own value for, each of which is also one of the item's
  `losses`) and `outcome` (`{action, reason, under, detached, state, dated}`:
  `action` is `create`, `skip`, `carry` or `fill`; `reason` says why a
  skipped or carried item is not imported as itself; `under` is `{kind, ref,
  id, title}` with `kind` `item`, `existing` or `heading`, or `null` for a
  skipped item and for one that fills a container; `detached` is true when
  the item is filed away from its parent in the file; `state` is the state
  the task has once the selection is applied, which for a carried item is
  the open state it is created in whatever the item's own `state` says,
  and is `null` for a project and for a skipped item; `dated` is true when
  the task is open and has a start date or a deadline once applied)
- `losses`: `[{field, kind, count, reasons: [{code, reason, count, example}]}]`,
  every loss counted by field, with every distinct reason for that field
  and how often
- `file_losses`: losses that belong to no single item
- `warnings`: warnings about the file as a whole, such as an unmapped column

`import apply --json` prints `{data, meta: {store_revision, changed}}` with
`data.created` (`[{ref, id, kind, parent_id, parent_ref, carried,
carried_for?, detached}]`: `parent_ref` is the proposal item the parent was
created for, `carried` marks a parent created as an open container, and
`detached` an item filed away from its parent in the file), `created_ids`,
`created_headings` (`[{id, title}]` for a destination heading it had to
create), `filled` (`[{ref, id, kind, sets, kept}]`: the containers an
earlier import brought along that this one filled in, which are changed
records and not in `created`), `skipped` (`[{ref, reason}]`; `reason` is
`duplicate`, `completed`, `not_selected`, `merged_into_existing_project` or
`empty_project`), `counts` (`created`, `created_tasks`, `created_projects`,
`skipped`, `carried`, `detached`, `filled`), `selection` and `format`. When
nothing is created and nothing is filled in, nothing is written, `changed`
is false and no undo step is recorded.

Without `--json`, `preview` prints the proposal as an outline with each
item's losses and warnings beneath it, the losses counted by field with
every reason for a field and how often, and the exact `apply` command, with
the preview's options, the selection and the path quoted for a shell. A loss
that affects most of the file is listed once in the summary. An item that is
not created where the outline shows it says so on its line: brought along as
an open container, filling in a container an earlier import brought along
(with the fields it sets and the fields the task keeps), not imported and
why, or landing away from its parent. Likely duplicates are counted as
tasks and projects apart. When tasks are written, one line says how many
will be Inbox items and how many have a date, because a dated task filed in
the Inbox is `TODO` and shows by its date. A line shows what would be written:
a carried item's line has its open state and its title and none of the
priority, dates, repeat or tags the file gives it, with only what concerns
the title beneath it, and the line of an item that fills a container shows
only the fields it sets. A duplicate of a container the person has closed
or archived says that it is not filled in.
The dates of a repeat counted from completion end with `if each is completed
on the day it is due`. Control characters and characters that reorder or
hide text (bidirectional controls, zero-width spaces) are printed as escapes
such as `\u{202e}`, and a line break or a tab inside a value as `\n` or
`\t`, because a loss quotes the file's original value and a value must not
be able to start a line of its own. `--json` carries the text unchanged.
`apply` prints one line with what was created, filled in and skipped, and
one more each for values a filled-in task kept as its own, for carried
parents and for detached items when there are any.

The token covers the file's bytes, the options, the day and time zone the
dates were read in, the nesting limit and the revision of both library files.
It does not cover the selection. An apply whose token no longer matches
exits 1 with `error: stale` and writes nothing; preview again. A token is
not single-use: applying an import changes the library, so the same token
cannot be applied twice in a row, but `tasks undo` puts the library back as
it was and **the same token then applies again**. That is intended: a person
who undoes an import may apply it again and gets exactly the proposal they
saw.

A file the engine cannot import exits 1 with `error: import_refused` and a
`reason` of `too_large`, `too_many_items`, `too_many_losses`, `too_deep`,
`malformed_source`, `unsupported_format`, `invalid_options` or
`unknown_destination`, plus the source `line` when there is one. Limits
refuse the whole file, as it is read. Nothing is truncated.

Every imported task carries `Imported [date] from <format> (source <id>).`
as the first line of its notes. A later import of the same file finds those
tasks by that identifier, in the live file or the archive, even after they
were renamed or moved. A parent brought along as a container has that line
ending `as a container, with its title only.` until a later import that
includes the parent fills it in: each field the file has is set where the
container has none, a field a person set on it since is kept and the file's
value reported as a loss, and one `undo` puts the container back. See
[Filling in a carried parent](import-format.md#filling-in-a-carried-parent).
HTTP offers the same two operations as `POST
/imports/preview` and `POST /imports`, with the file's text in `source`. The
`data` documents are identical and a token from one surface applies on the
other.

The TUI has no import screen. That is deliberate for now: an import needs a
file picker and a long scrolling review, which the CLI preview and the apps'
own screens serve better. Nothing in the engine is CLI-only, so a TUI screen
can be added over the same operation.

#### Follow-up tasks

```sh
tasks flow show aaaaaaaa --json
tasks flow set aaaaaaaa --file - --json <<'JSON'
{"current_id":"a","steps":[
  {"id":"a","title":"Plant","next":[{"id":"b"},{"id":"c"}]},
  {"id":"b","title":"Water","next":[{"id":"d","delay_days":3}]},
  {"id":"c","title":"Mulch","next":[{"id":"d"}]},
  {"id":"d","title":"Inspect","checklist":["Roots","Stems"]}
]}
JSON
tasks done aaaaaaaa --json
```

Give an open leaf task a template graph using its stable task ID and a file
path or stdin. The current step must have an outgoing edge. Step IDs are
unique within this graph. Titles and checklist entries each take a single
nonblank line. Existing notes stay intact. Chains and ordinary recurrence
cannot share a task with follow-up rules.

Completion closes this task and creates one fresh TODO sibling per outgoing
edge, in order, scheduled for the completion day plus `delay_days` (default
zero). New tasks get their template titles and checklist notes. In the
example B and C can each create a distinct D. Cycles are allowed. Only an
explicit completion advances a step. One undo restores the whole handoff.
Each instance with future steps carries its own graph. Editing one leaves
other branches alone. `tasks flow clear <id>` removes its future rules.

Set a step's `max_open` to a positive integer to cap open instances of that
step within the same flow. Omitted or zero allows any number. Refused edges
are skipped, never queued. `done --json` returns `touched` tasks and any
`skipped_steps` template IDs. Closing an instance frees its slot.

An edge can include `"weather":{"city":"2988507","condition":"dry"}`.
Supply a numeric GeoNames city ID and one of `clear`, `dry`, `rain`, `snow`,
`frost`. That task starts on hold. A person or authorized weather client
confirms the condition with `tasks flow weather-ready <id>`, preserving the
scheduled date. Tasks performs no network lookup or script execution.

`flow show --json` returns `id`, `revision` and any `flow`, `flow_origin` or
`weather_hold`. Pass `--if-match <revision>` to guard any flow mutation or
let the CLI read the token itself. HTTP clients use a task If-Match on
`PUT` or `DELETE /api/v1/flows/{id}` and
`POST /api/v1/tasks/{id}/weather_ready`. Read the graph from the task.
Completion returns fresh IDs and skips under `meta.effects` when applicable.

#### Task chains

```sh
tasks chain set aaaaaaaa:3 bbbbbbbb cccccccc:5 --json
tasks chain show bbbbbbbb --json
tasks done aaaaaaaa --json
tasks chain clear cccccccc --json
```

Pass stable IDs in order. Each optional `:days` means whole calendar days
after completing that step. In this example B starts three days after A,
C starts on the day B finishes, and A returns five days after C. Delays must
be nonnegative and yield a start date on or before December 31, 9999.

Use distinct open tasks without children, delegation, deadline, recurrence,
lead time or an existing hold. Only the first step may already be scheduled.
Waiting steps remain undated and unavailable. The chain owns their hold.
`done` and `state … DONE` accept only the current step, record the completion
in its notes, remove its start date and time and put it back on hold. The
successor gets an all-day scheduled date based on the actual local completion
day. An inbox successor becomes TODO as with ordinary scheduling. The current
step may be completed early. In a repeating chain each task keeps its identity
and stays open.

For a one-time sequence, use `tasks chain set --once aaaaaaaa:3 bbbbbbbb
cccccccc --json`. Omit the last delay or set it to zero. Completed steps leave
the chain, enter DONE and can be archived normally. The last step becomes an
ordinary scheduled task as soon as its predecessor is complete. Completing
it ends the sequence. One undo restores both sides of a handoff.

Run `set` again with the same current step first to reorder, add or remove
waiting steps. `clear` takes any member ID. Removed steps become ordinary
open tasks. Remove the chain before deleting or closing a member or its
project. Each edit, completion or removal takes one undo.

`chain show --json` returns `store_revision`, `repeat` and `steps` in order starting
with the current one. Pass `--once` again when replacing a one-time chain.
Each step has `id`, `title` and `delay_days`. Pass
`--if-match <store_revision>` to `set` or `clear` when you want to guard
the edit against intervening changes. Both return `touched` task resources
and the new `store_revision` under `--json`. Task JSON carries optional
`chain` metadata with `next_id`, `delay_days`, `active` and `repeating`. A one-time
terminal's `next_id` is empty. HTTP clients use `PUT` or
`DELETE /api/v1/chains/{id}`. The PUT body accepts `"repeat": false` for
a sequence that ends.

**Recurrence.** A task *recurs* when it carries a `recur` schedule alongside a
`scheduled`/`deadline` date. The stamp on the task **is** the next occurrence;
the schedule only says how it advances on completion — nothing is materialized
ahead of time. One scalar field holds two stored shapes:

*Interval cookies* — `.+1w`, `++1m`, `+2d`. The prefix sets what the interval is
measured from on completion: `+` fixed (stored date + interval, one hop), `++`
catch-up (repeated until strictly future), `.+` from-completion (today +
interval). The suffix is a count plus a unit (`d`/`w`/`m`/`y`; months/years step
by calendar with day-clamp, so Jan 31 `+1m` → Feb 28).

*Calendar schedules* — advance to the next matching calendar date:
`w:mon,wed` (weekly on a day set), `2w:mon` (every Nth week, parity anchored on
the stamp's ISO week when the schedule is set and preserved by every roll),
`m:15` / `m:last` / `m:2tue` / `m:lastfri` (monthly by day-of-month, last day, or
ordinal weekday, comma-separable), `y:07-04` / `y:02:2tue` (yearly, also
comma-separable: `y:02-01,03-01,04-01` or the phrase `every year on feb 1, mar 1
and apr 1` rolls through those dates and on into the next year). Only two
prefixes exist, because "from completion" and "catch-up" coincide when the dates
are calendar-fixed: bare (the default) advances to the next match strictly after
**today**; `+` (one-hop) advances to the next match strictly after the **stored
date**, which may stay in the past when every missed occurrence must be
processed. `.+`/`++` on a calendar schedule are rejected with that explanation.
Edge rules: a numeric day the month lacks clamps to the month's last day (`m:31`
in April = April 30); an ordinal weekday the month lacks skips to the next month
that has one (`m:5fri`); `y:02-29` clamps to Feb 28 in non-leap years.

Input never has to be canonical. `recur`, `capture --recur`, and the API take
natural phrases (`every monday`, `every mon wed fri`, `weekdays`, `weekends`,
`the 15th`, `last day of the month`, `2nd tuesday`, `every 2 weeks on monday`,
`every july 4`; case-insensitive, filler words ignored) as well as the canonical
grammar, and one parser normalizes both to the single stored spelling. Bare
intervals (`weekly`, `2w`, `every 3 days`) default to `.+`; bare calendar input
defaults to the prefixless catch-up form. `off`/`none`/`never` clear the
schedule. Unparsable stored values degrade to non-recurring on read and are
reported by `check`, never auto-repaired.

Timed `++` catch-up compares the exact release/due boundary, and `.+` uses the
completion date in the value's effective zone. A nonexistent recurring wall time
(DST gap) skips to the next occurrence without changing its clock time or fixed
zone. With both dates, the deadline carries the schedule by default.
`recur_anchor: "scheduled"` selects the start instead. The other date keeps its
calendar-day offset from the selected anchor. Every date, repeat or anchor edit
is checked against the final anchor (clearing the start date of a start-anchored
repeat switches it to the deadline). A `recur_anchor` without `recur`, which an
older Tasks leaves when it clears the repeat, is a `check` warning, ignored and
dropped on the next edit of that task.

Completing a recurring task (`done`, or `state … DONE`) rolls its date forward
and **leaves it open** instead of setting `closed`; it logs a `- Did [date]` line
to the body since the task never closes, and unchecks every `checklist` entry
(and, in a library not yet migrated, every `- [x] ` body line) so the next
occurrence starts fresh. Subtasks are not reopened: a subtask closed during one occurrence
keeps its own completion. Steps that repeat with the task belong in its
checklist. `cancel` still truly closes it
(stopping the recurrence). `recur <ref> <schedule>` sets/replaces the schedule
(`--from schedule` switches a bare *interval* to `+`; it does not apply to
calendar schedules); `recur <ref> off` clears it; `recur <ref>` with no schedule
previews the stamp and the occurrences after it; `recur --explain "<schedule>"` parses and projects
any schedule without touching the store; `list --recurring` reviews them. A
schedule that could never fire from the task's stamp — or would roll past the
storable year range — is refused at write time with the engine's reason, so
nothing lands that `done` could not roll. Dating commands
(`due`/`schedule`/`reschedule`) preserve an existing schedule. In the TUI, `r`
opens a recurrence popup on the selected task, a `↻` badge marks recurring
tasks, and completing one rolls it forward in place.

**Lead time.** A dated task can carry a `lead` span — a positive count and a
calendar unit (`3w`, `2d`, `1m`, `10y`), or a clock duration in hours (`5h`) —
saying how long *before* its occurrence date it becomes visible. The **anchor**
is the task's `deadline` if it has one, otherwise its `scheduled` date (the same
precedence a recurrence roll uses), and the window opens at midnight of
`anchor - lead` **in the anchor's own effective zone** — a deadline that lives in
Tokyo has a window that starts in Tokyo, whoever is reading; an all-day or
floating anchor has no zone of its own and opens at the reader's local midnight.
(The *date* a surface prints for a zoned gate is that anchor-zone date; a reader
far enough west sees it release during their previous evening. `available_at` is
always the exact instant.)
Month and year spans clamp exactly as recurrence intervals do (`1m` before Mar 31
= Feb 28 in a common year), and a calendar lead keeps its wall date across a DST
change.

The lead **owns the task's own timed gate**: it replaces the available-from date
rather than joining it. On a deadline-anchored task that hides work which would
otherwise be available today; on a scheduled-anchored task it *releases* the task
early, before its available-from date. One rule — `anchor - lead` — produces both.
Nothing else about availability changes: the task is timed-unavailable like any
deferred one (`availability_reason: "scheduled"`, `available_at` at the derived
gate), `list --unavailable`/`--deferred` and the TUI reveal toggle show it, an
ancestor's lead gates its whole subtree, and an own or inherited indefinite hold
still outranks it.

Input never has to be canonical: `lead`, `capture --lead`, and the API take
phrases (`3 weeks`, `a week`, `10 days`, `a quarter`, `5 hours`) as well as the
stored spelling, and `off`/`none`/`never` clear the window. Five rules are
refused at write time on every surface, each naming the fix:

1. **A lead needs an anchor** — a task with neither date is refused.
2. **A lead may not sit beside a two-date window.** A task carrying *both* a
   deadline and an available-from date already expresses that window with its
   two dates; a lead there would be a second spelling of one gate. Refused from
   either direction — setting the lead, or adding the second date to a lead
   task.
3. **While a lead is set, the available-from date is not a manual defer gate.**
   `defer <ref> <date>` is refused on any lead task, and `schedule` is refused
   on a deadline-anchored one; on a scheduled-anchored lead task `schedule`
   still means "move the occurrence", which is a legitimate anchor edit.
4. **A lead longer than the recurrence period is allowed** with no warning: it
   simply means the task is always visible. No validation invents a policy the
   user did not ask for.
5. **Clearing the anchor clears the lead**, in the same changeset, exactly as it
   already retires a `recur` cookie — a lead is an intent about a date and
   cannot outlive the last one.

There is deliberately no *state* rule: a lead rides with the date fields, so a
proposal takes one on the same terms it takes `--due`. One further guard, not
one of the five: a span whose derived date would fall outside the storable
four-digit year range is refused, the same range check recurrence has.

*Clock leads.* `h` is the one clock unit, and `m` always means months — never
minutes — because the lead grammar shares its unit letters with the recurrence
grammar. A clock lead measures a real duration back from the anchor's own
**instant**, so it opens partway through a day: an all-day anchor resolves to the
first instant of its date, making `5h` before June 1 **19:00 on May 31** local.
Because it is a duration, a DST change inside the window moves the wall time (the
opposite of a calendar lead, which holds its wall date). The gate stays a raw
instant — never rebuilt from a local time, which a fall-back hour would make
ambiguous — so `available_at` is exact; `lead <ref>`'s `opens_at` and the API's
`lead_opens_at` carry it. An idle TUI picks up a passing gate instant on its next
minute boundary, exactly as it already does for a timed available-from date.

`activate` on a lead-gated task releases **this occurrence only**, stamping the
internal `lead_skip` with the current anchor date and keeping every date the task
has; the next `done` roll (or any anchor edit) retires the stamp and the window
re-arms. This is the one path that behaves differently: for every other task,
including a recurring one with no lead, `activate` keeps its long-standing
meaning of clearing a future available-from date.

A **recurring capture with a lead and no date** seeds the schedule's first
occurrence rather than today (`tasks capture "clean gutters" --recur y:06-01
--lead 17d` anchors on June 1 and hides until May 15). Anchoring on today would
put the window in the past and show the task immediately, which is the opposite
of what a lead asks for.

An older binary round-trips `lead`/`lead_skip` untouched and simply does not
apply the gate — the task reads as available. Nothing is lost, and a current
binary re-applies the window on the next read.

**Cascading completion.** Completing a parent completes its whole open subtree.
`done` (or `state … DONE`) on a task closes every open descendant
(INBOX/TODO/NEXT/WAITING) with the same `closed` date and drops any `defer`
tag. A recurring descendant closes **outright** — its `recur` cookie is retired,
not rolled forward: finishing the project finishes the sub-item (no date hop, no
`- Did` log). Already-closed descendants (DONE/CANCELLED) keep their existing
`closed`. The whole cascade is a single journal entry, so one `undo` restores
the subtree exactly. Completing a **recurring parent** is the exception: it rolls
its own date forward, stays open, and does **not** cascade (an occurrence, not
the project). `cancel` (and `state … CANCELLED`) never cascades — it closes only
the target. Reopening a cascaded parent (e.g. `state … TODO`) does **not**
reopen its descendants; reopen those individually. (Pre-existing caveat:
`archive` refuses the whole sweep when a DONE/CANCELLED root still has an open
descendant. Complete, cancel, move, or unnest the open descendant first; a
closed subtree only moves as one unit once every descendant is closed.)

**Nesting.** Tasks form a tree via their `parent` ids; the CLI both reads that
hierarchy (`list` groups it, `show` reports each task's `project` — unchanged
here) and edits it. Two depth terms govern the mutations:

- **task-depth** — the number of TASK records on a task's parent chain,
  counting itself. A task filed directly under a section is depth 1; sections
  don't count.
- **subtree height** — over the span `records[ri...subtree_end)` of a subtree,
  `max(task_depth) − task_depth(root) + 1` (a lone task has height 1).

The `max_depth` config (default 4; see [Global conventions](#global-conventions),
env `TASKS_MAX_DEPTH`) caps how deep tasks may nest, enforced only at these mutation
points (never in `check`, so a deeper legacy file still validates and rolls
back cleanly):

- `capture --under P` requires `task_depth(P) + 1 ≤ max_depth`.
- `move <ref> --under P` of subtree S requires `task_depth(P) + height(S) ≤
  max_depth`.
- Moves to a section, `--top` and `--root` skip the depth check. They cannot
  increase task depth, even in a legacy file already deeper than the cap.

`capture --under <ref>` files the new task as the last child of an existing task
(mutually exclusive with `--project`, which files under a section). `move`'s
explicit destinations are a positional section, `--under <ref>` (nest the
whole subtree below another task), `--top` (unnest to the section level)
and `--root` (unfile). A lone `--before` infers the destination.
`move` resolves a PROPOSED source as readily as an open one — relocating a
proposal never changes its state — and, like `capture --under`, opens its
destination refs to proposals only when the moving subtree is itself proposed,
because accepted work may not sit under an undecided proposal.
Over-cap moves/captures exit 1 with a depth message and write nothing; nesting a
task under itself or a descendant exits 1 (a cycle); `move --top` on an
already-top-level task is a no-op (prints "already at top level", exit 0, burns
no undo slot). Completion still cascades over the whole subtree regardless of
depth (see Cascading completion).

In the TUI tree views, an open task under a *closed* (DONE/CANCELLED) ancestor
is **hoisted** to top level rather than dropped with its pruned parent — so a
reopened child, or a task captured under a since-completed project, still shows.
An *unavailable* ancestor is different: it still hides its whole subtree (unless
`Z` reveals unavailable tasks), and availability hiding wins over hoisting — a
closed node below an unavailable parent stays hidden with it. Conversely, a
closed ancestor that itself owns a future date or On Hold marker remains an
availability blocker even though its row is transparent and its open descendants
would otherwise be hoisted.

`h`/`l` collapse/expand the selected subtree (a collapsed node shows `▸` and a
dim count of hidden descendants; a second `h` on a leaf or already-collapsed
node climbs to the parent), and `H`/`L` collapse/expand every subtree at once.
The collapsed set persists across restarts alongside the active view (pruned to
tasks that still exist), in `$XDG_STATE_HOME/tasks/tui.json`.

**Manual sibling placement.** The exact CLI forms are:

```text
tasks move <ref> --before <anchor-ref> [--store-revision REV]
tasks move <ref> --under <parent-ref> [--before <anchor-ref>] [--store-revision REV]
tasks move <ref> "Section" [--before <anchor-ref>] [--store-revision REV]
tasks move <ref> --root [--before <anchor-ref>] [--store-revision REV]
```

`--before` alone infers the anchor's direct parent, including the file root
for unfiled tasks. With an explicit destination, the anchor must be a task
directly under it. Use `--root` to remove the subtree's parent and place it
among unfiled tasks. Without an anchor the subtree goes at the end of the
destination, after any intervening sections and their children. At most one
explicit destination is allowed. The separate `--top` operation unnests to
the enclosing section and accepts neither `--before` nor `--store-revision`.

To guard the displayed order, read `store_revision` from `tasks history --json`
before reviewing the destination. Pass it as `--store-revision REV` on the
move. A missing or blank value exits 1. The store checks the live and archive
bytes under its write lock. A mismatch refuses even an append or a no-op
(exit 1, `error: "stale"` with `--json`). Reload before retrying. Without a pin
a change to another parent's child order alone will not block the move.

Source, parent, and anchor task refs use normal exact-id/line/fuzzy resolution:
no match or ambiguity exits 2. A PROPOSED source resolves like an open one; a
proposed parent or anchor resolves only when the source is itself proposed, and
is otherwise refused — by ref resolution (exit 2, naming the state) or, when a
flag such as `--include-done` widens the ref scope past it, by the store's
placement backstop (exit 1). Missing flag values, contradictory destinations,
a missing section, a self-anchor, an anchor outside the requested parent,
cycles, and excessive depth exit 1 and write nothing. A placement that already
describes the exact slot succeeds with exit 0, writes nothing, and creates no
undo entry.

Moves with `--before`, `--root` or `--store-revision` print a summary and
the task's post-write headline. The summary names the task and destination
and adds `before "<anchor>"` for anchored moves. `--dry-run` checks the same
placement against a temporary copy, prints `would move` and the current
headline, and takes precedence over `--json` on success.

Successful `--json` output includes `touched` and a `placement` object with
`parent_id`, `parent_type` (`task`, `section` or `root`), `parent_title`,
`before_id` and `before_title`. The root uses `parent_id: "root"` and a null
title. The two anchor fields are null for appends. The legacy positional
section, `--under` and `--top` forms used alone retain their existing output
without a placement summary.

**A view's own order.** A list that mixes tasks from several projects, such
as a client's Today, can keep its own order without moving anything in the
file ([ADR 0019](adr/0019-list-order.md)):

```text
tasks order <view> <ref> [<ref>...] [--store-revision REV] [--json]
tasks order <view> --clear [--store-revision REV] [--json]
```

`<view>` is the client's key for the list: 1 to 100 of `a-z`, `0-9`, `:` and
`-`, starting with a letter or digit, such as `today` or `smart:<uuid>`. The
refs name the tasks in the order the view should show them; any live task
resolves, closed and proposed ones included. The tasks that already sort in
that order keep their ranks and the others get new ones between them, so
moving one task re-ranks only that task. Tasks not listed keep their ranks.
`--clear` removes the view's rank from every live task. Either write is one
undo step; a list already in that order, or a clear with nothing to clear,
prints so, exits 0 and writes nothing. `--store-revision` pins the write as
it does for `move`. A bad view, a repeated task, more than 5000 tasks and a
stale pin exit 1 and write nothing. `--json` prints `{"view", "task_ids",
"changed"}`, where `task_ids` are the re-ranked tasks in file order. The order
is stored in each task's `ranks` field, which `show --json` and every task
read include.

Agenda, Next, Quadrants, Inbox, and Projects are not eligible for ordering:
they filter, regroup, or sort away live siblings. The fifth **Outline** tab
renders every live section and task in canonical DFS order, including
unavailable tasks and tasks whose `state` is malformed or absent — the Outline
is the repair view, so a defective row must stay findable. `PROPOSED` rows
never appear (Inbox/Approvals owns them), and closed (`DONE`/`CANCELLED`) rows
are hidden by default: `C` shows and hides them, session-only like `Z`, and the
header says `closed shown` while they are revealed.

A hidden row is transparent rather than pruned — an open task under a completed
parent is hoisted into the parent's place, the same way the other tree views
hoist. Section badges and folded-row counts state what the view is *showing*;
what the toggle is holding back is named beside the badge as `4 · 1 closed`, so
a section whose children are all closed keeps its heading and its history
instead of reading as an empty project. Where there is no section row to carry
that — a `/` or `@` filter drops the tab into its flat shape, and closed
section-less roots have no heading at all — one muted line at the foot of the
list reads `N closed hidden · C shows`, so neither an empty search nor a blank
pane can imply the work is gone. A fold marker follows what is *painted*: a row
whose only children are hidden wears a leaf marker, and a fold saved on a node
that later becomes hidden or unfoldable is discarded rather than respected.
Apart from that, only collapse may hide descendants.

The **Projects** tab reads the same tree from the other end, and `C` governs it
too — Outline is the working tree, Projects is the project history. Its default
is unchanged: open work only, closed ancestors pruned with their open
descendants hoisted into their place, and every project with nothing live rolled
into the one-line dormant tail. With the toggle on, `DONE` and `CANCELLED` rows
appear beneath the project they are filed under, in the Outline's own row
vocabulary (`●`, muted, `· cancelled`); a project whose only live children are
closed stops being a name on the tail and becomes a real foldable heading; and
the tab shows the tree the *file* holds rather than hoisting, so a closed parent
is painted with its open child nested under it. A finished project drops the
`⚠ stuck` warning — no open NEXT is the point of a commitment that is over, not
a stall. Unfiled/Inbox work stays out either way (Projects lists commitments,
and an unfiled capture has no project to sit beneath), and `archive.jsonl` stays
out: this is closed rows still in the live file, which is what `x` has not swept
yet. `Z` and `C` compose — a `Z`-hidden parent still takes its whole subtree
with it, history included, so the reveal cannot hoist a finished task out of a
parked parent. A state that is neither open nor closed — a malformed or absent
`state` — is not project history and is never revealed by `C`; it surfaces in
the Outline, which is the repair view. Badges follow the Outline's rule: the
project row carries `· N closed` for work it is holding back, the section badge
reads `1/4 open` and becomes `2/4 shown` while closed rows are revealed, and the
flat `/`-search shape carries the same `N closed hidden · C shows` foot line for
the projects that produce no group at all. The reveal does not widen the
*listing*: an area is by definition a top-level list that currently holds open
work, so one whose work is all finished has already left `Queries.Projects`
(and `tasks projects`, and `GET /api/v1/projects`) and `C` does not bring it
back — nor does the foot line count it, because the note only ever promises
rows the keystroke can produce. Projects proper are listed even when empty, so
a finished project always has a heading to come back to.

`Alt+↑`/`Alt+k`, `Alt+↓`/`Alt+j`, `>`, and `<` reorder, indent, and outdent in
that unfiltered tab. They anchor on the nearest *visible* sibling, so a row the
Outline is hiding is stepped over rather than onto: one press is always one
visible step, and `>` can never file an open task under a hidden proposal or a
hidden closed task. The hidden rows keep their own relative places in the file.
In another tab, or while `/` text or `@` context filtering is active, those
keys are consumed and the footer directs the user to the unfiltered Outline
tab. Up/down stay within the current direct sibling list; indent appends under
the preceding sibling; outdent places the subtree immediately after its old
parent. Each action is one checked placement changeset and one undo entry,
while boundary/refusal cases write nothing.

**Output.** Human-readable by default. Read commands and mutations accept
`--json`; shapes below. Mutations always print (or return in JSON) the full
new headline of every task they touched — a single mutation may touch several
(a completion cascade closes the whole open subtree; every touched headline
prints, in file order) — so the agent can verify the result without a
follow-up read.

**Exit codes.** `0` success · `1` error (bad args, validation failure,
file corrupt) · `2` ref resolution failure (no match / ambiguous). Code 2 is
distinct so agents can branch: refine the ref rather than abort.

**Safety.** Every mutation validates the file afterward and rolls back if it
would introduce a structural error. `--dry-run` on any mutation prints what
would change and writes nothing.

### Task-set agent memory

A task set may carry an optional Markdown sidecar, `agent-memory.md`, holding
durable, user-approved defaults for managing that list ("garden tasks use
`@home`"). It travels with the task data, not this checkout, so a private task
repo can commit `tasks.jsonl`, `archive.jsonl`, and `agent-memory.md` together
and cloning brings the right defaults along. The file is human-authored
Markdown — read and diffable in Git; it is *not* a structured store and does not
relax the CLI-only rule for `tasks.jsonl`/`archive.jsonl`.

When present and non-empty, its contents are appended to the agent's system
context (below `TASK_AGENT.md` and the Current environment / file-locations
blocks, inside a delimited block) on **every** `-p` run and
every TUI request — read fresh each time, never cached, so a default saved by
one request is visible to the next and an out-of-band edit or `git pull` is
picked up without a restart. An absent file simply means "no saved defaults";
the CLI never creates it as a side effect of running an agent. Agents create or
edit it only when a user explicitly asks to remember, change, or forget a
default (the policy lives in the embedded
[`TASK_AGENT.md`](../internal/agentcontext/TASK_AGENT.md)).

Resolution adds `memory` to the config paths, highest precedence first:

| Precedence | Location | Purpose |
| --- | --- | --- |
| 1 | `TASKS_MEMORY` env var | One-run or test override. |
| 2 | `memory = /path/to/agent-memory.md` in the config file | Intentional nonstandard location (`~`/relative expanded). |
| 3 | `agent-memory.md` beside the resolved `tasks.jsonl` | Normal per-task-set default. |

The default is derived from the **final** `tasks.jsonl` path, so a `TASKS_FILE`
override selects its sibling `agent-memory.md` even when the base dir or archive
resolve elsewhere. An empty `TASKS_MEMORY` is ignored (falls through to the next
level).

**Size budget and errors.** Before injection the sidecar is capped at 16 KiB
UTF-8. If it exists but is oversize, unreadable, invalid UTF-8, or contains one
of the reserved `----- BEGIN/END AGENT MEMORY -----` delimiter lines (which
could escape the fence that marks the block as data), the run fails loudly with
the path and reason rather than silently dropping the user's defaults: `-p`
aborts before starting the agent (exit 1), and in the TUI the request surfaces
as a failed queue event carrying the same message — never a crash and never a
run without the defaults.

**Diff.** After a `-p` run in a git-backed task set, the change summary includes
`agent-memory.md` alongside the task files, so a saved default shows up in the
same diff as the captured task. A sidecar relocated by `TASKS_MEMORY`/`memory`
to *outside* the task-data repo can't be diffed there; instead a one-line notice
points at its path.

**`tasks config`.** Reports the resolved memory path, its source, and whether
the file exists. `--json` adds `memory` (the path), `memory_exists` (boolean),
and `sources.memory` (`"TASKS_MEMORY env"` / `"config file"` /
`"beside tasks.jsonl"`, or `"pinned"` under a hermetic sandbox).

## Structured output (`--json`) coverage

Every command in the dispatch table either emits a machine-readable result under
`--json` or is an explicit opt-out with a stated reason. There is no third
category: a command that accepted `--json` and printed human text would be
indistinguishable, to a caller, from a command that produced no result.

This table is the contract, and it is enforced rather than maintained by hand.
`cmd/tasks/registry.go` and `cmd/tasks/help.go` form the dispatch registry;
`tasks help --json` emits it, and command tests exercise every
command listed here and fails if its stdout is not exactly one JSON document, if
this table and the registry disagree, or if a new command arrives without a
decision recorded in both.

**Refusals are only partly structured, and the honest rule is: branch on the
exit code, not on stdout.** A nonzero exit means the command refused; stdout may
be empty. Some refusals additionally print one error object on stdout —
`{"error": "<code>", "action": "<command>", …, "message": "<the same sentence
stderr got>"}` — but most still print the human sentence to stderr only. The
commands that emit the error object today:

| Command | Error codes |
|---|---|
| **every `--json` command** | `unsupported_schema_version` (see the schema version gate below) |
| `claim`, `release`, `delegate`, `undelegate`, `workref`, `progress`, `result`, `send-back` | `conflict` (lost race / worker mismatch; on `claim`, a task reserved for another agent adds `reserved_for`) |
| `archive` | `conflict` (with `reason`: `open_descendants`, `archive_conflict`, `preview_changed`, `write_failed`) |
| `undo`, `redo` | `empty`, `conflict` (with `reason`: `journal_conflict`, `stale_store_revision`) |
| `history` | `unavailable` |
| `open` | `not_found`, `ambiguous`, `unavailable` |
| `import preview`, `import apply` | `import_refused` (with `reason` and `line`), `stale` (apply only) |
| `approve`, `reject` with several refs | `invalid`, `conflict`, `not_found` (with `ids` and `items`, the tasks at fault) |

`unsupported_schema_version` is the first row because it is the one refusal
every `--json` command answers structurally, and CLI coverage tests
enumerates all of them against an unsupported store to prove it. It used to be
three commands: the rest printed prose with empty stdout, so `tasks done
--json` handed a caller an unparseable empty result on exactly the path it most
needed to branch on.

The taskless previews — `recur --explain`, `due`/`schedule --explain`, and
`lead --explain` — are different: unreadable input comes back as
`{"input": …, "error": "<prose reason>"}` with exit 1 and no
`action`/`message`, the same shape the matching HTTP preview answers with.
Everything else — an unknown state, an unparseable date, a depth or cycle
refusal, a blank title, a `lead` with no anchor date, a `delete` needing
`--cascade` — exits nonzero with prose on stderr and nothing on stdout.
Ref resolution is the same for every command alike: no-match/ambiguous exits 2
with the candidate list on stderr (see Global conventions).

Extending the envelope to the remaining refusal paths is a deliberate follow-up,
not part of this contract: doing it needs a decision about error codes for the
whole domain, and the enumeration test below asserts what is true today rather
than what would be nicer.

| Command | `--json` | Result on success |
|---|---|---|
| `agenda` | ✅ | array of task objects |
| `next` | ✅ | array of task objects |
| `quadrants` | ✅ | array of task objects, each with `quadrant` |
| `inbox` | ✅ | array of task objects |
| `projects` | ✅ | array of project objects |
| `list` | ✅ | array of task objects |
| `show` | ✅ | one canonical task resource |
| `links` | ✅ | `{links: [{url, label, system, link_source, task, id, line, source}]}`; `link_source` is `formal`, `title`, or `body`; the established task `source` remains `live` or `archive`. |
| `open` | ✅ | `{id, line, title, url, label, system, source, opened}` — `opened` is false under `--print`. Errors: `not_found` (no links / no such index), `ambiguous` (several links, carrying `links`), `unavailable` (no browser launcher). |
| `id` | ✅ | `{id, touched: [task]}` |
| `check` | ✅ | the check result object (`errors`, `warnings`, …) |
| `project create` | ✅ | the project object |
| `project show` | ✅ | the project object |
| `project complete` | ✅ | `{touched: [task]}` |
| `project drop` | ✅ | `{touched: [task]}` |
| `project reopen` | ✅ | the reopened project object |
| `project archive` | ✅ | `{archived, moved_ids}` |
| `project rename` | ✅ | the project object |
| `project note` | ✅ | the project object |
| `project move` | ✅ | the project object |
| `project place` | ✅ | the project object; with `--all-in`, `{area_id, dry_run, placed: [{id, title}]}` |
| `project remove` | ✅ | `{removed: id}` |
| `capture` | ✅ | `{touched: [task]}` |
| `propose` | ✅ | `{touched: [task]}` |
| `approve` | ✅ | `{touched: [task]}`; with several refs, every decided task in file order, or an error object naming the tasks at fault |
| `reject` | ✅ | `{touched: [task]}`; with several refs, every decided task in file order, or an error object naming the tasks at fault |
| `unreject` | ✅ | `{touched: [task]}` |
| `delegate` | ✅ | `{touched: [task]}`; conflict error object on a lost race |
| `undelegate` | ✅ | `{touched: [task]}` |
| `workref` | ✅ | `{touched: [task]}` |
| `claim` | ✅ | the full canonical task resource; `conflict` error object on a lost race or a reservation for another agent |
| `delegation-targets` | ✅ | an array of `{kind, agent, assignee, mode, at}`, newest first, at most 12 |
| `release` | ✅ | `{touched: [task]}`; `conflict` error object on a worker mismatch |
| `progress`, `result`, `send-back` | ✅ | `{touched: [task], written}`, and `retry_after_seconds` on a progress line that came too soon; `conflict` error object on a worker mismatch |
| `done` | ✅ | `{touched: [task]}` |
| `due` | ✅ | `{touched: [task]}`; `--explain`: the `/dates/parse` payload |
| `schedule` | ✅ | `{touched: [task]}`; `--explain`: the `/dates/parse` payload |
| `undate` | ✅ | `{touched: [task]}` |
| `state` | ✅ | `{touched: [task]}` |
| `cancel` | ✅ | `{touched: [task]}` |
| `priority` | ✅ | `{touched: [task]}` |
| `retitle` | ✅ | `{touched: [task]}` |
| `tag` | ✅ | `{touched: [task]}` |
| `note` | ✅ | `{touched: [task]}` |
| `checklist` (a change) | ✅ | `{touched: [task]}` |
| `checklist` (listing) | ✅ | `{id, checklist}` |
| `migrate checklists` | ✅ | `{migrated_ids, skipped_ids}` |
| `migrate cancelled-checklist-items` | ✅ | `{migrated_ids, skipped_ids}` |
| `move` | ✅ | `{touched: [task]}`; `--before`, `--root` or `--store-revision` adds `placement: {…}` |
| `order` | ✅ | `{view, task_ids, changed}` |
| `delete` | ✅ | `{deleted: [task]}` (pre-delete headlines) |
| `recur` | ✅ | setting: `{touched: [task], next}`; reading: the preview payload; `--explain`: the engine payload |
| `lead` | ✅ | setting: `{touched: [task]}`; reading: the window preview payload; `--explain`: the `/lead/explain` payload |
| `defer` | ✅ | `{touched: [task]}` |
| `someday` | ✅ | `{touched: [task]}` |
| `activate` | ✅ | `{touched: [task]}` |
| `archive` | ✅ | `{roots, records, moved_ids}` — `roots` is what the human line counts, `records` the whole swept subtree (what `moved_ids` lists). Deliberately not named `archived`: the sibling `project archive --json` uses that word for its record count. `--dry-run`: the preview `{roots, descendants, records, candidate_ids, open_descendants, blocked: [{root_id, root_title, open_ids, open_titles}], fingerprint}`, exit 0 even when roots are blocked. Refusals: `conflict` with `reason` = `open_descendants` (carrying `blocked` + `open_descendants`), `archive_conflict` (carrying `conflicting_ids`), `preview_changed` (the store changed while the sweep was being prepared — retry; under `--fingerprint` it also carries the current `fingerprint`), or `write_failed`; `unsupported_schema_version` on a store whose declared schema version this build does not implement. |
| `import preview` | ✅ | `{data: <proposal>, meta: {store_revision}}`; see [Import from other apps](#import-from-other-apps) |
| `import apply` | ✅ | `{data: {format, selection, created, created_ids, created_headings, filled, skipped, counts}, meta: {store_revision, changed}}` |
| `repair` | ✅ | `{action: "repair", ok, status, dry_run, written, fixes: [{file, line, kind, message, id?}], blockers: [{file, line, message}]}`. `kind` is `minted_id` or `dropped_temporal_keys`; `message` restates the `check` error the fix answers, so the two reports read line for line. `id` appears only on a pass that actually wrote — a dry run and a refused pass both mint an id to prove the file would validate and then discard it. Errors: `unrepairable` (carrying the same `fixes`/`blockers` document), `unsupported_schema_version`. |
| `history` | ✅ | `{undo, redo, store_revision}` — each label a string or `null`; errors `unavailable`, `unsupported_schema_version` |
| `undo` | ✅ | `{action: "undo", label, store_revision}` (the revision after the step); errors `empty`, `conflict` (`reason` = `journal_conflict` carrying `label`, or `stale_store_revision` carrying the current `store_revision`), `unsupported_schema_version` |
| `redo` | ✅ | `{action: "redo", label, store_revision}`; errors as `undo` |
| `config` | ✅ | the resolved settings object |
| `help` | ✅ | `{commands: [{name, aliases, json, json_reason}]}` — this table, as data |
| `-p` | ❌ | Opt-out: the result is an LLM harness's free-form transcript, not a value this CLI computes; the mutations it makes are readable through the commands that do emit JSON. A leading `--json` is **rejected** (exit 1) rather than folded into the prompt. |
| `merge-driver` | ❌ | Opt-out: Git plumbing. Git supplies the three merge-stage paths and reads the merged file and the exit code; stdout is not a result surface. |

`--json` reporting the ids that moved is why `archive --json` pins the sweep to
the preview it just took: a store that changed in between refuses (`conflict`
with `reason: preview_changed`) rather than reporting a stale list. The human
form takes no preview and is unaffected. Retrying is always the right response,
including for the one benign case — a sweep prepared either side of local
midnight, whose day stamp is part of the fingerprint.

`archive`, `history`, `undo`, and `redo` reject stray positional arguments (`tasks archive x`
is now `usage:` + exit 1, where it used to ignore the extra word). `help` is the
deliberate exception: it accepts anything and prints the reference, because it is
the command you reach for when you are already unsure.

**API parity.** The HTTP adapter is JSON-only, so structured output is not a
capability that can drift there — what can drift is which capabilities it routes
at all. `GET /api/v1/meta` advertises that honestly (`capabilities.projects`,
`.undo`, `.redo`, `.archive_sweep`, `.events`, `.views`, `.activate`,
`.patch_deltas`, `.date_parse`, `.lead_explain`, `.outline`, `.import`,
`.batch_decisions`, `.project_filter`), and API adapter
tests hold every flag to an endpoint the adapter really dispatches.

**Manager vocabulary: one set of words on both surfaces.** The history and
archive-sweep routes landed after the CLI's `--json` documents, and they adopt
the CLI's names; the OpenAPI's earlier drafts (`data.swept`, a bare `blocked`
count) were retired rather than carried as aliases. Each HTTP route has a CLI
spelling, and the documents are byte-identical where both surfaces answer one
question (`cmd/tasks` parity tests drive both over the same files):

| Concept | CLI | HTTP |
|---|---|---|
| peek next undo/redo | `tasks history --json` → `{undo, redo, store_revision}` | `GET /history` → `data` is the same document |
| guarded undo/redo | `undo --store-revision REV --json` → `{action, label, store_revision}` | `POST /history/undo` `{store_revision}` → `data: {label, store_revision}` |
| store moved since the peek | `error: conflict`, `reason: stale_store_revision`, `store_revision` | `409 conflict`, `details.reason: stale_store_revision`, `details.store_revision` |
| files edited outside the journal | `error: conflict`, `reason: journal_conflict`, `label` | `409 conflict`, `details.reason: journal_conflict`, `details.label` |
| nothing to undo | `error: empty` | `409 conflict`, `details.reason: empty` |
| sweep preview | `tasks archive --dry-run --json` | `GET /archive-preview` → `data` is the same document |
| pinned sweep | `archive --fingerprint FP --json` → `{roots, records, moved_ids}` | `POST /archive-sweeps` `{fingerprint}` → `data` is the same document |
| preview changed | `reason: preview_changed` (+ `fingerprint` under `--fingerprint`) | `details.reason: preview_changed`, `details.fingerprint` |
| blocked sweep | `reason: open_descendants`, `open_descendants`, `blocked: [{root_id, root_title, open_ids, open_titles}]` | `details` with the same three members |
| partial archive overlap | `reason: archive_conflict`, `conflicting_ids` | `details.reason: archive_conflict`, `details.conflicting_ids` |
| rolled-back sweep | `reason: write_failed` | `503` (`unavailable`, or `store_invalid` for a validation rollback), `details.reason: write_failed` |
| unreadable schema version | `error: unsupported_schema_version` | `503 unsupported_schema_version` |
| import proposal | `tasks import preview FILE --json` | `POST /imports/preview` `{source, …, select}` → `data` is the same document, token and outcomes included |
| apply an import | `import apply FILE --token T --json` | `POST /imports` `{source, token, select}` → `data` is the same document |
| proposal no longer current | `error: stale` | `412 stale_revision` |
| file cannot be imported | `error: import_refused`, `reason`, `line` | `422 import_refused` (`413 payload_too_large`, `409 too_deep`, `404 not_found` for those reasons), `details.reason`, `details.line` |
| too many imports at once | not applicable: one process, one import | `503 unavailable`, `details.reason: import_limit`, `Retry-After: 1`, before the body is read |

The transport differences are deliberate: HTTP spells every refusal as the
`conflict` code with a `details.reason`, where the CLI keeps its older
`empty` error code for an exhausted journal; and the plain CLI `undo` and
`archive` stay unguarded, because a local caller acts on the store as it stands,
while the HTTP routes require the precondition, because a remote caller's view
may be stale by the time it clicks.

**Change detection.** `GET /api/v1/meta` answers `If-None-Match` with `304` from
a digest of the files alone (its opaque ETag also covers the process's
configuration and build, so a restart under new settings never 304s), and `GET /api/v1/events` streams `store.changed`
frames carrying the new `store_revision`; see the OpenAPI for the stream budget
and heartbeat. The CLI has no equivalent to either: a local caller reads
`tasks history --json` (or any read) when it wants the current revision.

## Read commands

| Command | Alias | Status | Description |
|---|---|---|---|
| `list [filters]` | `l` | ✅ | All tasks grouped by state. Filters compose: `@context`, `+tag`, `/text` or bare word, `-A/-B/-C`, lifecycle scope `--open/-o` (default), `--proposed` (ranked in triage order, priority, then soonest deadline-or-scheduled boundary, then file order, in both the text and `--json` forms), `--done/-d`, `--archived/-x`, `--rejected`, or `--all/-a` (mutually exclusive). `--rejected` is the declined-proposal review scope: `CANCELLED` tasks carrying the `rejected` marker, live plus recently archived, declined within the last 30 days, printed as one flat newest-first list (`<rejected date>  <headline>`, archived rows labelled) with the `tasks unreject` hint instead of the state-grouped view; ties keep the live row ahead of the archived one and otherwise file order. Effectively unavailable tasks are hidden from the default open scope; `--unavailable` (compatibility alias `--deferred/-D`) lists timed, inherited, and indefinite blockers; `--someday/--on-hold` selects tasks carrying their own indefinite marker. `--deferred` and `--someday` are mutually exclusive; `--unavailable --someday` is accepted and keeps the on-hold tasks that are unavailable. With a closed/archive scope, legacy `--deferred` and `--someday` filter the own marker; explicit `--unavailable` is rejected because every closed task is unavailable for lifecycle reasons. `--recurring/-R` lists tasks with a schedule; every list row with one shows `↻ <humanized schedule>`. `--delegated` selects tasks carrying a delegation (human or agent, ready or claimed) in file order and composes with any lifecycle scope, but only *within* that scope, so it is not "every delegated task": under the default `--open` it still inherits the open scope's availability rule, and a delegated task with a future `scheduled` date or a blocked/on-hold ancestor is hidden until you ask for it (`--all --delegated`, which also reviews closed provenance, or `--unavailable --delegated`, which lists exactly the hidden ones). `--agent-ready` lists the claimable queue, agent kind, unclaimed, accepted live state, and available under the ordinary prerequisite/ancestor rules, ranked by priority, then soonest deadline-or-scheduled boundary, then file order; it is only valid with `--open` and is mutually exclusive with `--delegated`. `--agent <name|none|any>` narrows it to one reservation (only valid with `--agent-ready`; see Named agents). `--awaiting-review` lists the results agents handed in that the owner has not decided, in the same order, under the same two restrictions. All three print one flat line per task (`agent-ready (<mode>): …`, `agent-ready (<mode>) for <agent>: …`, `delegated → <email> (<STATE>): …`, `claimed by <id>: …`, `result from <id>: …`) with a one-line preview of the briefing, the send-back note and the progress or result beneath, instead of the state-grouped view. `--body/-b` widens text matching into notes. `--project <ref>` limits any of that to the tasks **inside one project or area, or a list inside one**, see Listing one project's tasks below. `--json` |
| `agenda` | `a` | ✅ | Available dated items, soonest first. `--json` |
| `delegation-targets` | | ✅ | Recent delegation targets, newest first, one per named agent, the unreserved pool, or person, with the mode last used; live and archived markers, at most 12. Human lines `clara · research`, `clara · agent decides`, `any agent · implement`, `pat@example.com`. `--json` is an array of `{kind, agent, assignee, mode, at}`. See Recent targets under Delegation and pickup. HTTP: `delegation_targets` in `/snapshot`. |
| `next` | `n` | ✅ | NEXT actions by context. With none, prints a one-line empty state rather than nothing — dating lands work in `TODO`, so an empty NEXT list commonly sits beside a full agenda. The pointer at the agenda is only made when `agenda` really has rows: `No next actions. Dated work is on the agenda; mark one with: tasks state <ref> NEXT`, else `No next actions. Mark one with: tasks state <ref> NEXT`. `--json` is unaffected (an empty array). |
| `quadrants` | `q` | ✅ | Covey 2×2 from priority (A/B ⇒ important) + a `DEADLINE` within `urgent_days` (default 3, overdue counts) ⇒ urgent, with `important`/`urgent` tags as overrides. `--json` adds `quadrant`. |
| `inbox` | `i` | ✅ | Unprocessed INBOX items. `--json` |
| `projects [--closed\|--all] [--file-order]` | `pj` | ✅ | Projects and areas rolled up over their open, non-deferred tasks (at any depth). Projects are the section children of the top-level "Projects" heading (listed even when empty while open); areas are the other top-level sections that currently hold open work (Inbox excluded). Closed projects are excluded by default, `--closed` selects them, and `--all` includes open and closed projects; the area rule is unchanged. Each resource carries open/NEXT counts, the soonest deadline-or-scheduled value, and a `stuck` flag; a closed project is never stuck, and an area never is (its projects carry their own next actions). Projects inside areas (marked `"role":"project"`) list as projects with the area as `parent_id`, and an area's rollup counts only its own tasks, never its projects'. Ordered projects-before-areas, open before closed, then by soonest boundary (nil last) and title. `--json` adds `next_time` and `next_at` beside the compatibility `next_date`, plus `state` and `closed` when present. The command remains a **rollup, not a task listing**: task rows are read with `tasks list --project <ref>` (by default the open tasks available now, which leaves out the future-dated ones this rollup counts; `--unavailable` lists those and the held ones, `--done`/`--all` the closed ones; an area's listing includes the tasks of the projects inside it, which this rollup leaves to those projects), and `project show --json` names the open rollup's members in `task_ids`. `--file-order` lists instead every project (closed ones when asked for) and then every area, including an area with no open work, each in file order: the order a person set with `project move` (HTTP `?order=file`, which `/snapshot` uses). |
| `show <ref>` | `s` | ✅ | One task in full. `--archived`/`-x` (the `list` flag) resolves the ref against `archive.jsonl` instead of the live file; `L<line>` then names an archive line, and an ambiguity listing says so. Without it, a ref that is exactly an archived task's id (case-insensitive) falls back to the archive when nothing in the live file — no id, no title — matches the ref. That is a stricter form of `GET /api/v1/tasks/{id}`'s fallback, which takes stable ids only and falls back whenever no live task has the id. An archived task prints `source: archive` and no project, and `--json` carries `"source":"archive"`. `--archived` and `--include-done` are exclusive. Live resolution includes PROPOSED without an extra flag: rendered headline + body/notes + links. Human output labels `scheduled` as `available from`, reports exact effective availability, and prints a delegation's transition stamp in the configured zone and clock format (`delegation: agent-ready (research) (since thu 08-27 5:46p)`) while `--json` keeps the stored UTC instant. `--json` keeps nullable ISO `scheduled`/`deadline` and adds nullable `scheduled_time`/`deadline_time` plus `available_at`; time objects carry `local`, stored `timezone`, `fold`, `effective_timezone`, and derived UTC `instant`. Reasons remain `available`, `proposed`, `scheduled`, `on_hold`, `ancestor_scheduled`, `ancestor_on_hold`, or `closed`. |
| `id <ref> [--json]` | | ✅ | Print a task's stable `id`, minting one if absent (post-migration every record already has one — this is the repair path). Idempotent. Resolves refs regardless of state. |
| `links [<ref>]` | `urls` | ✅ | The openable union: stored formal links first, then links found in task titles/notes, deduplicated by URL and classified by system. One task's links with `<ref>`; every open task's otherwise. `--system <name>` filters, `--all` widens to done + archived, `--url <url>` keeps only the tasks carrying that link (matched by `links.MatchKey`, the rule `GET /api/v1/tasks?link=` uses: scheme/host case, `www.`, default port, fragment, trailing slash, tracking parameters and Slack's `thread_ts`/`cid` are ignored, the remaining query compares order-insensitively), and `--json` emits `{links: [{url, label, system, link_source, task, id, line, source}]}` where link_source is `formal`, `title`, or `body`, while source remains the task's `live` or `archive`. Derived links recognize org links, bare URLs, and configured shorthands. |
| `open <ref> [n]` | `o` | ✅ | Open a task's link in the browser (macOS `open` / `xdg-open`; `TASKS_OPENER` overrides). One link opens directly; several are listed numbered (exit 1) unless picked by 1-based `n` or `--system <name>`. `--print` prints the URL instead of launching. `--json` reports which link it resolved to (`{id, line, title, url, label, system, opened}`) and, on the branches that refuse, a `not_found`/`ambiguous`/`unavailable` error object; the ambiguous one carries the numbered `links` so a caller can pick without re-running. Resolves refs regardless of state (live file). |
| `check [--json] [--all-files]` | `k` | ✅ | Validate `tasks.jsonl` structure (records, ids, DFS order, dates). `--all-files` also validates `archive.jsonl` and rejects any stable id present in both files; sync automation uses this after a merge. A `recur` or `lead` value a newer Tasks wrote (a well-formed token this build's grammar rejects) is a WARNING, not an error: the value is kept on every write this engine makes, the task neither rolls nor hides here, and a write that would change that value or complete a task repeating by it is refused with "written by a newer Tasks; upgrade Tasks to ..." (ADR 0020, conventions § Keys and values a newer Tasks wrote). Exit 1 if errors — including an unreadable schema version: this build reads schema v2 only, and any other declared `meta` version (an older v1 store, or one written by a newer binary) fails with `unsupported meta version <n> (expected 2)`. The **version** header of `archive.jsonl` is consulted even without `--all-files` (its structure still is not), because a foreign archive makes every other command refuse the whole store — see The schema version gate. There is no conversion command in either direction; every read and every mutation refuses such a store without writing, on the CLI, the TUI, and the API (`503 unsupported_schema_version`). `check` itself is one of four commands exempt from that refusal, since it is where the refusal sends you. The escape hatch after any out-of-band edit — and see Repairing an invalid record below for how a mutation can fix the broken record it names, or `repair` for the defects no mutation can reach. |

JSON list shape (`--json` on list/agenda/next/quadrants/inbox) — a flat array,
already sorted the way the text view sorts:
`[{"state": "NEXT", "rejected": null, "priority": "A", "title": "…", "tags": [..], "contexts": [..], "deferred": false, "scheduled": null, "scheduled_time": null, "deadline": "2026-07-02", "deadline_time": null, "available": true, "available_at": null, "availability_reason": "available", "availability_blocker_id": null, "recur": null, "recur_human": null, "lead": null, "lead_human": null, "lead_opens": null, "lead_opens_at": null, "line": 17, "source": "live", "headline": "NEXT [#A] …"}]`
(`headline` is the star-less summary rendered from the record's fields; `source`
is `"live"` or `"archive"`; `recur` is the stored canonical schedule, e.g.
`".+1w"` or `"w:mon,wed"`, or `null`, and `recur_human` is that same value
rendered once for display (`"every Mon, Wed"`, `null` when `recur` is) so no
consumer re-implements the grammar; proposals report
`availability_reason: "proposed"`. `rejected` is the declined-proposal marker —
the ISO day a PROPOSED task was rejected, `null` on everything else — so a reader
can tell a decline from an ordinary cancellation without a second call; the HTTP
task resource carries the same member beside `closed`.)
Every row also carries `"project"` and `"delegation"` — the latter is the
delegation object verbatim (`{kind, mode?, status, assignee?, at, work_ref?}`)
or `null`. That is what makes `list --agent-ready --json` a complete heartbeat
entrypoint: id, title, mode, priority, dates, project, and marker, with no
display text to parse.
`quadrants --json` adds `"quadrant": "Q1".."Q4"` per item. Empty result → `[]`.

### Listing one project's tasks

`tasks list --project <ref>` keeps only the tasks inside one section: a
project, an area, or a list inside either. One call each answers "what can be
worked on in X" (`tasks list --project X`), "what else is open in X"
(`tasks list --project X --unavailable`) and "what did X finish"
(`tasks list --project X --done`), without reading the store file.

What a section is comes from the one classifier every reader shares
([Sections and their lifecycle](conventions.md#sections-and-their-lifecycle)),
and the listing uses its words: `project` (a child of the Projects heading, or
a section marked `"role":"project"` inside an area), `area`, `list` (a saved
list such as Next Actions), `subsection` (a plain list inside an area, or a
list nested inside a project or another list), `inbox`, and `projects_root`
(the Projects heading). They are the `kind` values `GET /sections` publishes.

- **The default is open and available now, not everything open.** `list`'s
  default scope hides open tasks that cannot be worked yet, and it does so
  inside a project too: a task behind a future start date, on hold, or under
  an ancestor that is. `--unavailable` lists exactly those, so the two calls
  together are every open task in the section. The `projects` rollup counts
  differently: its open count leaves out held tasks (`held_count`) but
  includes future-dated ones, so it can be larger than this listing. To keep
  the default from reading as "all that is open", the human form ends with one
  line when it hid anything: `2 more open, not available now (--unavailable)`
  (`2 open, …` when nothing else is listed). Under `--json` stdout stays the
  rows and the same line goes to stderr. The count is of the section named,
  by the same membership as the rows: for an area it includes the hidden
  tasks of the projects inside it.
- **`--done` is closed work still in the live file**, as it is without the
  flag. Once `tasks archive` has swept it, `--archived` lists it, and `--all`
  lists everything in the section: open, closed and archived.
- **Inside is the whole subtree.** Tasks filed directly in the section, in
  the projects and subsections inside it at any depth, and their subtasks
  (`capture --project` and `move` file under any of them). So:
  - **an area lists the tasks of the projects inside it**, along with its own
    tasks and those of its plain lists;
  - **a project inside an area lists only that project**: its tasks and the
    lists nested in it, nothing else from the area;
  - `--project Projects` lists the projects filed under the Projects heading,
    and none that sit in an area.

  This is wider than the `projects` rollup for an area. The rollup stops at
  the area's projects, because a task is reviewed under one owner; the listing
  says where tasks are. An area with 2 open tasks of its own and a project
  holding 3 shows `2 open` in `projects` and lists 5 here (across the default
  and `--unavailable`). Each row's `project` says which section it is in.
- **It is a filter, so it composes.** Every scope (`--open`, `--proposed`,
  `--done`, `--archived`, `--all`, `--rejected`), every refinement
  (`--unavailable`, `--someday`, `--recurring`, `--delegated`, `--agent-ready`)
  and every other filter (`@context`, `+tag`, `/text`, `-A/-B/-C`, `--body`)
  means what it means without the flag, counted inside the section. No
  combination ignores it. The flag goes anywhere on the line and takes the
  next argument as its value, as a title and never as a filter (`--project
  @home` looks for a project titled `@home`). It is given once: a missing
  value (nothing follows, or another `--flag` does) or a second `--project`
  exits 1.
- **An archived task is placed by the parent it was swept from.** Under the
  scopes that read `archive.jsonl` (`--archived`, `--all`, `--rejected`), the
  sweep's record of each root's former parent (`archived_parent`, an id) says
  where the root and its archived descendants belong. The id is followed to
  wherever that parent is now: a parent that has since been moved to another
  project takes its archived children with it, a project placed into or out
  of an area (`project place`) takes all of its archived tasks, and a parent
  that was itself swept later is followed through the archive to where that
  one came from. So a project archived whole out of an area is still part of
  what `--project <area> --archived` lists. A root swept from the top level
  belongs to no section.
- **Only tasks archived by v1.20.0 or later record where they were filed.**
  Earlier sweeps recorded no origin, so on an archive written before then
  those tasks are inside no section, whichever kind is named: `--project X
  --archived` lists none of them and `--all` leaves them out. That would look
  exactly like a section that never archived anything, so when the listing
  would otherwise have selected some, a note on stderr says how many, in the
  human and the `--json` form alike: `note: 12 archived tasks cannot be
  placed and are not listed here: they were archived before v1.20.0, or what
  they were filed under was deleted`. A task whose former parent was deleted
  after the sweep is counted the same way, since its origin no longer names
  anything. The count respects the scope and the other filters, and it is the
  same for a project, its area, or a list in it, since nothing says which of
  them such a task came from. `tasks list --archived /<text>` still finds
  such a task.
- **The ref names a project first, then a subsection.** A ref that names a
  project names the same one here as for `project show <ref>` (Project refs,
  below): `L<line>`, exact 8-hex section id, exact title, then a title
  substring, closed projects included. A project inside an area resolves
  there like any other, and so do areas and saved lists. This read is wider
  in three ways. `Inbox` and `Projects` resolve as themselves, by their
  `L<line>` or exact title only, so a fragment such as `box` names the
  project it names for `project show`, never the Inbox. The exact id
  of any live section resolves, a subsection's included. And when none of
  those matches, a subsection is found the same way: by `L<line>`, by exact
  title, then by a title substring, the title a row's `project` member
  carries and `capture --project` files under. Projects are always matched
  ahead of subsections, so `--project Garden` names a project titled "Garden
  shed" before a plain list titled "Garden"; name that list by its id or
  `L<line>`, or make it a project (`project place`), after which its exact
  title wins. (`capture --project` takes the first section it finds and
  prefers an exact title anywhere over a substring; this read refuses rather
  than guess.) Nothing, or more than one match in the tier that matched,
  exits 2 with the candidates on stderr as `L<line>: <title>` (a
  subsection's line adds ` (in <parent title>)`, since two lists may share a
  title) and the `not_found`/`ambiguous` object on stdout under `--json`, as
  a project verb does. Each candidate's `kind` there is the classifier's word
  for that section, the one the listing prints. Projects and areas share one
  title namespace, so the tools never create two with one title; a fragment
  two of them share is still ambiguous, and so is a title two of them share
  in a file written before that rule. A project that was archived whole is
  no longer a live section and cannot be named; `tasks list --archived
  /<text>` still finds its tasks, and so does `--project` with the area or
  the Projects heading it was archived from.
- **Output.** `--json` is the standard list array, the same rows in the same
  order the unlimited listing would give, and `[]` when nothing matches. Each
  live row's `project` is the title of the nearest container (the section or
  open parent task it sits under, which for a task filed directly in the
  project is the project itself); an archived row's is `null`, as on `show`.
  The human form opens with the section the ref resolved to and its kind, as
  `project show` does (`Website relaunch  [project]`, `Household  [area]`;
  also `[list]`, `[subsection]`, `[inbox]`, `[projects_root]`), a blank line,
  then the usual listing for the scope. With no rows it prints `No matching
  tasks in "<title>".`
- **A store that fails its check is refused**, as `projects` and the project
  verbs refuse it: a subtree computed from a damaged tree would be a guess.
  The listing is computed from the same read that passed the check, exit 1
  otherwise: `task file is invalid — run `tasks check``, or, when the archive
  is the only file at fault, `archive file is invalid — run `tasks check
  --all-files`` (plain `check` does not read the archive). Plain `list` keeps
  its forgiving read.

HTTP: `GET /api/v1/tasks?project=<section id>` with the same `scope` and filter
parameters (`?project=<id>&scope=done`), and the same request as a stdio frame.
It takes a stable section id only (any live section, whatever its kind); a
malformed value is `422 validation_failed`, and a well-formed id that names no
live section is `404 not_found` rather than an empty list. The default scope
hides unavailable open tasks there too (`available=false` lists them), and
`meta.archived_without_origin` carries the count the CLI prints on stderr
(pre-v1.20.0 tasks and tasks whose former parent was deleted),
omitted when it is zero. `/meta` advertises the parameter as
`capabilities.project_filter`, beside `area_projects`. The CLI and the route
answer from one predicate (`query.Filter` → `taskquery.Queries.List`), and
`cmd/tasks` parity tests hold them to the same rows and the same count over
the same files, and the CLI's kind words to the ones `/sections` publishes.

## Create

| Command | Alias | Status | Description |
|---|---|---|---|
| `capture "text"` | `add`, `c` | ✅ | New accepted INBOX item. `--due` and `--scheduled` accept complete date/time expressions. Each has independent `--due-timezone`/`--scheduled-timezone`, `--due-floating`/`--scheduled-floating`, and `--due-fold`/`--scheduled-fold` modifiers; a modifier without its matching value is rejected. Other flags remain `--priority`, repeatable tags/contexts/notes, `--no-host-context`, state, project/under, recurrence, dry-run, and JSON. `--lead <span>` sets a lead-time window on the new task and needs one of the two dates (`off` is rejected here — a new task has no window to clear); a lead beside BOTH dates is refused. `propose` accepts `--lead` on the same terms. `--recur` takes every input form `recur` does (intervals, natural calendar phrases, canonical grammar — see Recurrence) and stores the canonical value; `off` is rejected here since a new task has no schedule to clear, and a recurring capture with no date is scheduled today so it has something to repeat from. A configured host context is additive with explicit contexts unless suppressed. A capture with either temporal value lands as TODO unless state is explicit. `--link URL` is repeatable and may be followed immediately by `--label TEXT` to label that one link; the links are stored in the order given, validated exactly as `link add` validates them (shorthands expand and become the default label; a non-web or duplicate URL refuses the whole capture before anything is written), and installed in the SAME write and the same undo step as the task. A title whose LAST whitespace-separated word is already a valid `http`/`https` URL lifts that URL into a formal link and keeps the remaining words as the title; trailing sentence punctuation is peeled off the URL by the same rule link extraction uses and stays on the title; a title that is only a URL keeps its title and still gains the link, and a URL already named by `--link` is not lifted twice. Both conveniences — shorthand expansion and title-URL lifting — live in the application layer, so `POST /api/v1/tasks` (`links`, `title`) and TUI captures apply them identically. |
| `propose "text"` | | ✅ | New inert PROPOSED task for owner review. Shares capture's dates, priority, repeatable tags/contexts/notes, repeatable `--link`/`--label` (same write, same undo, same title-URL lifting), project/under, dry-run, and JSON behavior, but rejects explicit state and recurrence. Unlike `capture`, it does not add the configured host context; an explicit `--context` still tags (`--no-host-context` is accepted and has nothing left to suppress). `--by NAME [--by-kind agent|human]` records who proposed it as `proposed_by`; without `--by`, `TASKS_PROPOSER` (and `TASKS_PROPOSER_KIND`) supply it, then `TASKS_WORKER_ID` as an `agent`, and otherwise nothing is recorded. An invalid name or kind from any source refuses the create. `capture --state PROPOSED` takes the same flags and environment; `--by` on any other capture is refused. `show` prints `proposed by: Wren (agent)`, `list --proposed` rows end `(proposed by Wren)`, and every `--json` row carries `proposed_by` (`{"name","kind"}` or null). HTTP: `proposed_by` on `POST /api/v1/tasks`. Agent-authored proposals should use `--note` for concise rationale/evidence. |

## Update (all take `<ref>`, all support `--dry-run` and `--json`)

`recur <ref> <schedule> --anchor scheduled|deadline` chooses the start date or
the default deadline anchor. `capture --recur <schedule> --recur-anchor scheduled`
sets the same field on creation. Both dates keep their calendar-day gap as the
selected anchor advances. Clearing recurrence clears the anchor. JSON task rows
and repeat previews expose `recur_anchor` (`"scheduled"` or `null`); the API uses
the same `recur_anchor` field on create/PATCH, with `null` restoring the default.
The TUI editor offers Start / Deadline beside a repeat with both dates.


| Command | Alias/synonyms | Status | Description |
|---|---|---|---|
| `done <ref>` | `complete`, `close`, `d` | ✅ | Mark DONE + `closed` date, cascading to every open descendant (see Cascading completion); recurring descendants close outright and their recur cookie is retired. A recurring task (recur cookie on its date) rolls forward and stays open instead — output shows `↻ <title> → next <date>` — and does **not** cascade. `--dry-run` also previews how many open descendants would close. |
| `cancel <ref> [--note "text"]` | `drop` | ✅ | Mark CANCELLED + `closed` date. Repeatable `--note` appends withdrawal rationale to the body (same join semantics as `propose --note`), visible in `show`. |
| `approve <ref>... [--done]` | | ✅ | Accept a PROPOSED task into INBOX. A live non-proposal resolves normally and reports its current state as the semantic error; a proposal with proposed descendants refuses so decisions proceed leaves first. Undoable. `--done` accepts **and** completes it in the same write — one journal entry, so `undo` restores `PROPOSED` exactly — for a proposal whose work is already finished; rejecting would record a decline, which is the wrong history. The completion cascades to accepted open descendants like `done`. HTTP: `POST /api/v1/tasks/{id}/approve?complete=true`. Several refs (at most 200) are decided in ONE write and one undo step, all or nothing: an unresolvable ref exits 2 and a task that cannot be approved exits 1, naming each such task by id and title on stderr (and in an error object under `--json`), with nothing written either way. HTTP: `POST /api/v1/proposals/decisions`. `--delegate <mode> [--agent <name>]`, `--agent <name>`, or `--to <email> [--delegate <mode>] [--keep-state]`, with `--note`/`--note-file`, approves **and** delegates in the same write and undo step; the tasks land in TODO (a person's root in WAITING) and only the roots carry the marker. `--done` is exclusive with a delegation. See Approve and delegate. |
| `reject <ref>... [--note "text"]` | | ✅ | Decline a PROPOSED task into CANCELLED and stamp `closed`. Repeatable `--note` records withdrawal rationale on the body in the same write (mirrors `propose --note`). Uses the same broad live-ref/current-state/refusal/undo contract as `approve`, including several refs in one write and one undo step; the notes are recorded on every rejected task. |
| `unreject <ref>` | | ✅ | Restore one declined proposal to `PROPOSED` in place: same id, title, body (including the withdrawal note the reject appended), tags and links. Nothing is created, so a restore can never mint a second id for work that already has one. Refuses anything that is not a live task that is `CANCELLED` **and** carries the `rejected` marker — an ordinary cancellation was never a review decision — and refuses an archived reject, which cannot be restored in place. Clears `closed` and the `rejected` marker, and inherits the PROPOSED rules (no recurrence, no delegation, no accepted descendants). Undoable. `--json` reports the touched task. HTTP: `POST /api/v1/tasks/{id}/unreject` with `If-Match`, no body.
| `state <ref> <STATE>` | `mv` | ✅ | Any state transition (PROPOSED/INBOX/TODO/NEXT/WAITING/DONE/CANCELLED). Enforces: entering DONE/CANCELLED sets `closed`; leaving them clears it. A proposal cannot transition directly to DONE or carry recurrence; use `approve`/`reject` for review intent. Entering DONE cascades to accepted open descendants (see Cascading completion); entering CANCELLED does not. Resolves refs across proposed, open, and closed live tasks so you can repair state explicitly. |
| `due <ref> <date-or-date-time>` | `deadline`, `reschedule` | ✅ | Atomically replace `deadline`; accepts `--timezone ZONE` or `--floating`, plus `--fold earlier\|later`. Omitting time creates an all-day value and clears old time metadata. INBOX items promote to TODO. |
| `schedule <ref> <date-or-date-time>` | | ✅ | Atomically replace `scheduled` with the same temporal flags. A future exact boundary hides the task, but this command does not clear an On Hold marker; callers that mean deferral use `defer`. Same INBOX promotion. |
| `due --explain "<date-or-date-time>"` | `schedule --explain` | ✅ | Taskless parse/preview: no ref, no store access, the CLI twin of `GET /dates/parse`. Reads the expression with the free-text grammar (friendly date, optional wall time, optional trailing zone word and `fold=` word — see Dates) in the configured `date_order`; `--timezone`/`--floating`/`--fold` apply as they do on a write and a trailing word overrides them. Prints `<value> — <human>` (`2026-10-02 16:00 — Fri 2 Oct, 4:00p`) and exits 0; unreadable input prints the reason on stderr and exits 1. `--json` emits `{"input","date","time":{"local","timezone","fold"}\|null,"human"}` or `{"input","error"}` (exit 1) — the HTTP `data` member exactly. Rejects `--dry-run`/`--include-done`. |
| `undate <ref>` | | ✅ | Remove `scheduled` and/or `deadline` (`--kind deadline\|scheduled` to pick one). |
| `priority <ref> <A\|B\|C\|none>` | `pri` | ✅ | Set or clear the `priority` field. Resolves accepted open tasks and PROPOSED tasks so a proposal's presentation can be corrected before its lifecycle decision. |
| `retitle <ref> "new title"` | `rename` | ✅ | Replace the `title`; tags/priority/state untouched. Resolves accepted open tasks and PROPOSED tasks. |
| `tag <ref> +foo -bar @ctx -@old` | | ✅ | Add/remove tags and contexts in one call. `+t`/`@ctx` add, `-t`/`-@ctx` remove. Resolves accepted open tasks and PROPOSED tasks. Over HTTP: `PATCH` with `add_tags`/`remove_tags`/`add_contexts`/`remove_contexts` (the same store delta). |
| `link add <ref> <url> [--label TEXT]` | | ✅ | Append one formal link to an existing task — the after-the-fact path, unchanged; `capture`/`propose --link` is the same validation applied at create time. A configured shorthand expands before storage and becomes the default label — the same `links.ExpandFormal` rule `PATCH formal_links` and `POST /tasks` `links` apply, and `/meta` publishes the configured templates as `link_shorthands`. Duplicate and invalid/non-web URLs refuse. |
| `link rm <ref> <n\|url>` | | ✅ | Remove a formal link by 1-based formal-list position or exact stored URL. Body/title text is never edited; empty omits the stored field. |
| `link set <ref> <n> --label TEXT` | | ✅ | Replace the non-empty label on a formal link selected by its 1-based formal-list position. URL, ordering, and derived body/title links are unchanged. |
| `note <ref> "text"` | | ✅ | Append a line to the task's `body`. Resolves accepted open tasks and PROPOSED tasks. Over HTTP: `PATCH` with `append_body` (the same store append). |
| `checklist <ref> [add "text" [--note "text"] \| heading "text" \| check <n> \| uncheck <n> \| cancel <n> \| uncancel <n> \| remove <n> \| --set-json '[...]'] [--json] [--dry-run] [--include-done]` | | ✅ | The task's structured checklist ([ADR 0018](adr/0018-structured-checklists.md)). With no change it lists the items numbered from 1, headings included (`--json` → `{id, checklist}`). `add` appends an entry (optionally with its own note), `heading` appends a heading, `check`/`uncheck` set an entry's `done`, `cancel`/`uncancel` its `cancelled` (each clears the other), `remove` deletes an item, and `--set-json` replaces the whole list (`[]` clears it). Each change is one checked write against the store's own baseline, the same as HTTP `PATCH` with `checklist`. A number out of range, a heading given to `check`, or an invalid item exits 1 and writes nothing. |
| `migrate checklists [--json]` | | ✅ | Move every live and archived task's legacy checklist lines (`- [ ] `, `- [x] `, `- [X] ` at the start of a body line) into its `checklist` field, in order, in one undoable write. A task that already has the field is left alone; one whose lines can't all be entries (too long, or more than 500) is left as it was and named (`--json` → `{migrated_ids, skipped_ids}`). Keeps no state in the library: with nothing to move it writes nothing and prints `no checklists to migrate`. Daymark runs it once per device. HTTP: `POST /migrations/checklists`. |
| `migrate cancelled-checklist-items [--json]` | | ✅ | Turn every live and archived checklist entry stored as done with a ` (canceled)` or ` (cancelled)` suffix (how an earlier Things import kept cancelled items) into a cancelled entry without the suffix, in one undoable write. With nothing to convert it writes nothing. `--json` → `{migrated_ids, skipped_ids}`; a task whose checklist can't be read is skipped and named. HTTP: `POST /migrations/cancelled-checklist-items`. |
| `delegate <ref> [<mode>] [--agent <name\|any>] [--note <text>|--note-file <path|->]` | | ✅ | Mark the task agent-ready at that authority mode (`delegation: {kind: agent, status: ready, mode}`). Repeating it on an already-ready task updates the mode and keeps any `work_ref`; re-stating the mode it already has is a clean no-op (exit 0, no undo slot, no new `at`); a claimed task refuses with a conflict naming the holder (`undelegate` first). Replacing a *human* delegation is a different delegation, so its `work_ref` is dropped. Lifecycle state is untouched except when this replaces a human delegation on a WAITING task: the WAITING that delegating to a person set is undone (to `TODO`) in the same undo step, because agent-ready work is actionable again. `--keep-state` opts out (it applies to both kinds of `delegate`). Prints `agent-ready (<mode>): <title>`, or `agent-ready (<mode>) \u2192 <STATE>: <title>` when the state moved. `--note <text>`, `--note-file <path>` and `--note-file -` (stdin) write the receiver-facing briefing in the SAME store write, so the whole three-part delegation is one undo step; `--note off`/`none`/`""` clears it, and omitting the flag leaves any existing briefing alone. `--agent <name>` reserves the task for one named agent (the mode may then be omitted: the agent decides how far to go, stored as `mode: open`; a pool delegation always needs a real mode); `--agent any`/`none`/`off`/`pool` clears the reservation and omitting `--agent` keeps it. A reserved task prints `agent-ready (<mode>) for <agent>: <title>`, or `agent-ready (agent decides) for <agent>: <title>` with mode `open`. See Named agents. |
| `delegate <ref> --to <email> [<mode>] [--note …] [--keep-state]` | | ✅ | Hand the task to a person (`delegation: {kind: human, status: delegated, assignee}`) and move it to WAITING — the next action is outside the owner's control. `--keep-state` opts out. `<email>` must be a real address shape (a non-empty local part, exactly one `@`, and a dotted domain), so `@work` — one keystroke from the TUI's context filter — and `pat@localhost` are refused rather than silently parking the task in WAITING. Replaces an agent delegation (and vice versa): one delegation per task, and a change of kind drops the old `work_ref`. A `<mode>` positional is accepted and optional here — a person can be asked for a refine just as an agent can — and `--note`/`--note-file` behave exactly as they do for an agent delegation. The state change and the note are folded into the same undo step. Prints `delegated \u2192 <email> (<STATE>): <title>`, with the mode in the parenthesis when one was stated. |
| `delegate <ref> --note <text|off>` | | ✅ | Rewrite (or clear) the briefing on the delegation the task ALREADY carries, without restating who holds it or in what mode — so a correction does not read as a re-delegation. Refuses an undelegated task (`task is not delegated`). It is an owner decision: unlike `workref`, a holding worker may not rewrite its own instructions. Restamps `at` on a `delegated` or `ready` marker (owner intent, which the multi-device order resolves by later `at`) but deliberately NOT on a `claimed` one, where `at` is claim time. Prints `delegation note set: <title>` or `delegation note cleared: <title>`. |
| `undelegate <ref>` | | ✅ | Clear the marker, revoking any live claim; afterwards the stale worker's `release`/`workref` fail their worker match. Lifecycle state is left alone — undelegating does not leave WAITING. An undelegated task is a clean no-op (exit 0, no undo slot). It is also the delegation **repair** route: alone among these verbs it may strip a marker some other writer left malformed even while `tasks check` calls the file invalid — provided that record is the only thing wrong and no `expected_revision`/`If-Match` was supplied (see Repairing an invalid record). Being a repair, `undo` deliberately restores the malformed bytes. |
| `workref <ref> <url-or-id\|off\|none>` | `work-ref` | ✅ | Record the single reference to where the work lives (ticket, PR, brief, session); setting overwrites, and `off` or `none` (either word, case-insensitive, on every surface) clears it. At most 500 characters, one line, no control characters. The owner may always write it; an agent adds `--worker <id>` to prove its claim still matches (deliberately **not** defaulted from `TASKS_WORKER_ID`, so an exported worker id cannot silently change who is writing). Survives completion and archival. |
| `claim <ref> --worker <id> [--json]` | | ✅ | Atomic compare-and-set from `ready` to `claimed` under the store mutation lock — exactly one worker can ever hold a task. `--worker` defaults from `TASKS_WORKER_ID`; the flag always wins, and missing both is a usage error (exit 1). A lost race exits 1 with `conflict: already claimed by <holder> at <ts>` on stderr — `<ts>` in the reader's own zone and clock format, as every human print of `delegation.at` is — plus a `{"error":"conflict","action":"claim","id","holder","at","message"}` object on stdout under `--json`, whose `at` and `message` both keep the stored UTC instant. A task reserved for another named agent exits 1 with `conflict: reserved for <agent>`, and under `--json` `{"error":"conflict","action":"claim","id","holder":null,"at","reserved_for","message"}`. Success prints `claimed by <id>: <title>`; `--json` re-emits the **full canonical task resource** (the `show --json` shape) so an agent claims and reads its authority in one step. |
| `release <ref> --worker <id> [--note "text"] [--force]` | | ✅ | Hand a claim back (`claimed → ready`, assignee dropped, `work_ref` kept). Requires the worker id matching the live claim unless `--force` (the owner override, which needs no worker). `--note` appends a blocker line to the body through the ordinary note seam, folded into the **same undo step** as the release. A worker mismatch exits 1 with `conflict: claim is held by <holder>, not "<id>"`. Prints `released → agent-ready (<mode>): <title>`. |
| `progress <ref> "<line>" --worker <id> --claimed-at <stamp>` | | ✅ | Say what the holding worker is doing now: one line, at most 200 characters, replacing the last. `--worker` defaults from `TASKS_WORKER_ID`; `--claimed-at` is the `delegation.at` the claim returned and has no default. Written at most every 15 seconds per claim; one sent sooner exits 0 with `progress not written, …` (`--json`: `"written": false, "retry_after_seconds": n`). No undo step, no revision change. Exits 1 with a `conflict` when that is not the live claim, and 1 once a result waits. |
| `result <ref> "<summary>" \| --file <path\|-> [--work-ref <url-or-id>] --worker <id> --claimed-at <stamp>` | | ✅ | Hand the work in for review, once per claim. At most 2000 characters, paragraphs allowed; lists show the first line. The task stays open and claimed until the owner runs `done` or `send-back`. |
| `send-back <ref> --note "<text>" \| --note-file <path\|->` | | ✅ | Return a waiting result to the agent that handed it in: agent-ready again, reserved for it, with the note on the marker. The result and the note are added to the task's notes in the same undo step. Exits 1 when no result is waiting. Prints `sent back to <agent>: <title>`. |
| `move <ref> ("Section" \| --under <ref> \| --top)` | | ✅ | Relocate a task's whole subtree by re-pointing its `parent`. Exactly one destination: a positional **section** name (out of `Inbox` into `Work`), `--under <ref>` to **nest** below another task, or `--top` to **unnest** to the section level. A section name resolves in the same widening tiers as `capture --project` (exact top-level, exact any-level, substring top-level, substring any-level; case-insensitive), so a **nested project sub-section** — e.g. a project under the "Projects" root — is a valid destination, not just a top-level heading. Section and `--top` moves are never depth-checked; `--under` is capped at `max_depth` (over-cap exits 1 with a depth message). Nesting under itself or a descendant exits 1 (cycle). `--top` on an already-top-level task prints "already at top level" (exit 0, no-op). Resolves accepted open tasks and PROPOSED tasks: filing a proposal is a location change, not a decision, so the task stays PROPOSED and the destination refs may name a proposal only when the moving subtree is itself proposed (accepted work under an undecided proposal is refused — exit 2 at ref resolution, or exit 1 from the store backstop when `--include-done` widens the ref scope). See Nesting. |
| `move <ref> ["Section" \| --under <ref> \| --root] [--before <ref>] [--store-revision REV]` | | ✅ | Place the whole subtree before a sibling or append to an explicit destination. A lone anchor infers its parent. Use `--root` for unfiled tasks. A store pin guards the displayed order. See Manual sibling placement for the exact forms and output. |
| `recur <ref> <schedule>` | `repeat`, `every` | ✅ | Attach/replace the `recur` value on the task's date. `<schedule>` is any input form the one parser takes (see Recurrence): an interval cookie (`.+1w`/`+2d`/`++1m`) or friendly interval (`weekly`/`2w`/`every 3 days`), a calendar phrase (`every mon,wed`/`weekdays`/`the 15th`/`2nd tuesday`/`last day of the month`/`first and third monday` (each ordinal takes the weekday)/`every july 4`/`every year on feb 1 and mar 1`), or the canonical calendar grammar (`w:mon,wed`/`2w:mon`/`m:15`/`m:last`/`m:2tue`/`y:07-04`, optional `+` one-hop prefix); `off`/`none` clears it. Input is stored canonical, so two spellings of one schedule store identically. `--from schedule\|completion` picks `+`/`.+` for a bare **interval** (default `completion` → `.+`); with a calendar schedule it exits 1 naming the prefix the input lacks — bare input is told to write `+w:mon` for one-hop, `+`-prefixed input is told to drop the `+` for catch-up. `--on <date>` seeds a `deadline` when the task has no date yet (else it errors); the seed and the schedule land in **one checked transaction**, so a refused schedule leaves the file byte-unchanged and a successful one is a single `undo`. Unreadable input exits 1 with the parser's reason (quoting the input verbatim) plus an example line; a schedule that could never fire from the task's stamp is refused by the store with its reason. Success prints `↻ <humanized> (<canonical>) → next <date> (<Dow>)` above the touched headline, where `<date>` is the task's stamp after the write — the stamp *is* the next occurrence, the same convention `done` prints; `--json` carries that date as `"next"` beside `touched`. `--dry-run`/`--json`/`--include-done`. |
| `recur <ref>` | | ✅ | Read-only preview — no schedule argument, no write. Prints the headline, `↻ <humanized> (<canonical>)`, then `--count N` occurrence dates (default 5, max 50). The list **starts with the task's stamp** — that is its next occurrence — and projects forward from there, so `--count 5` is the stamp plus four. A task with no recurrence says so and exits 0. `--json` emits `{"id","line","title","recur","recur_human","anchor","next":[…]}` with `next` starting at the stamp likewise (`recur`/`recur_human` null when absent, `"error"` added when nothing can be projected past the stamp — the stamp itself still lists). Rejects `--from`/`--on`/`--dry-run`, which only make sense when setting. |
| `recur --explain "<schedule>"` | | ✅ | Taskless parse/preview: no ref, no store access. Prints `<canonical> — <humanized>` and the next `--count N` dates (default 5) from today. Three outcomes: understood and projected (exit 0); understood but never firing from today's anchor (dates empty, reason on stderr, exit 1); unreadable (parser reason plus the example line on stderr, exit 1). `off` reports that it clears the schedule (exit 0). `--json` emits the engine payload verbatim — `{"input","canonical","human","next":[ISO dates]}`, with `"error"` present on either failure and dates as ISO strings — on stdout, with the same exit codes. The agent-facing contract: propose a schedule, explain it, verify the dates, then commit. |
| `lead <ref> <span>` | `leadtime`, `lead-time` | ✅ | Attach/replace the `lead` window on the task's date: hide it until `<span>` before its anchor (deadline if it has one, else available-from). `<span>` is a count and a unit, canonical (`3w`/`2d`/`1m`/`10y`/`5h`) or phrased (`3 weeks`/`a week`/`10 days`/`a quarter`/`5 hours`); `off`/`none`/`never` clears it. Input stores canonical. Unreadable input exits 1 with the parser's reason plus an example line. The five rules in Lead time are refused at write time, each naming the fix. Success prints the mutation with its window (`lead time 3w on "…" (3w before 2026-11-01)`) followed by the effective availability. `--dry-run`/`--json`/`--include-done`. |
| `lead <ref>` | | ✅ | Read-only preview — no span argument, no write. Prints the headline, `⏳ <humanized> before (<canonical>)`, and `opens <date> (<Dow>) — <span> before <anchor>`, plus a note when `activate` already released the current occurrence. A task with no lead says so and exits 0. `--json` emits `{"id","line","title","lead","lead_human","anchor","opens","opens_at","lead_skip"}` — `opens` is the gate's local date and `opens_at` the exact instant, which is the only precise answer for a clock span. |
| `lead --explain "<span>" [--anchor <date>]` | | ✅ | Taskless parse/preview: no ref, no store access, the CLI twin of `GET /lead/explain`. Prints `<canonical> — <humanized> before`, plus `<anchor> — opens <date>` when `--anchor` names the date the window measures from (friendly date input accepted; an hour span has no gate date). `off` reports that it clears the lead. Unreadable input prints the reason plus the example line on stderr, exit 1. `--json` emits `{"input","canonical","human","opens"}` (`canonical` null for `off`, `opens` null without an anchor or for an hour span) or `{"input","error"}` (exit 1). `--anchor` without `--explain` is refused: a task's own date is its anchor. |
| `defer <ref> [date-or-date-time]` | `snooze` | ✅ | With a value, atomically set `scheduled` and clear the task's own indefinite marker, preserving `deadline`; accepts the same temporal flags as `schedule`. Without a value, put it On Hold indefinitely. Output and `--dry-run` report exact ancestor-aware availability. |
| `someday <ref>` | | ✅ | Canonical spelling for an indefinite Someday/Maybe / On Hold task. Adds the own `defer` marker without changing either date. Idempotent. |
| `activate <ref>` | `undefer`, `resume` | ✅ | Make the task available now: clear its own indefinite marker and clear its own `scheduled` only when that date is in the future. On a task with a `lead` — or a **recurring** task, whose future date is its next occurrence rather than a defer — it instead releases exactly that occurrence (stamping the internal `lead_skip`) and keeps every date, so the series still has an anchor to roll from and the window re-arms on the next roll. A blocker inherited from an ancestor remains effective and is reported. Resolves unavailable open tasks. |

### The schema version gate

This build reads schema **v2** and nothing else. A store whose `meta` record
declares any other Integer version — an older v1 file, or one written by a
newer binary — is **refused, on read exactly as on write**, on every surface:
the CLI, the TUI, and the API (`503 unsupported_schema_version`). There is no
conversion command in either direction; a store at another version needs the
binary that matches it, not a rewrite by this one.

On the CLI the gate runs once, at dispatch, before the command's handler:

- **Every store command is gated**. `check`, `config`, `help`, `version`,
  `install-merge-driver`, and `merge-driver` are exempt because they either
  diagnose configuration/build state or operate only on explicit Git paths.
  `check` is the diagnostic every schema refusal
  sends you to, while `config` reports where the store would resolve without
  reading it.
- The refusal is exit **1**, with one sentence on stderr leading with `check`'s
  own wording: `unsupported meta version 3 (expected 2) — this build cannot
  read this task file (nothing was written)`, prefixed `archive: ` when the
  skew is in `archive.jsonl`.
- With `--json` it is additionally one error object on stdout:
  `{"error": "unsupported_schema_version", "action": "<command>", "message": …}`.

Reads were the last surface to comply, and the case that forced it is a
structurally different store, not a v1 one. v1 and v2 differ only by optional
`*_time` keys, so a v1 store used to print plausible output. A v3 store that
renamed fields made `tasks list` print `No matching tasks.` and `list --json`
print `[]`, exit 0 — every record silently dropped, byte-identical to the
answer for an empty store. An unreadable store and an empty one must not be
indistinguishable to a caller that cannot see the file.

**Default `check` consults the archive's version header.** `tasks check`
without `--all-files` lints `tasks.jsonl` only — archive *structure* is what
`--all-files` is for. The version gate is the deliberate exception, because it
is store-wide rather than file-scoped: a v1 `archive.jsonl` under a current
`tasks.jsonl` makes every read and every mutation refuse the whole store. While
the default check could not see it, the refusal said "run `tasks check`" and
`tasks check` answered `ok — no structural errors`: a closed diagnostic loop
with the answer sitting in a file the command declined to open.

**The merge driver gates the two sides, not the base.** `merge-driver` refuses
any *side* at another version — reconciling records field by field across a
schema boundary is the silent corruption a version header exists to prevent.
The **base** is allowed to be *older*, because a base is never merged: it is
consulted only to tell "changed" from "unchanged". An ancestor predating a
schema upgrade is the ordinary shape of a `merge`, `rebase`, `cherry-pick`, or
`revert` that reaches back far enough, and refusing it aborted the whole merge
with a `CONFLICT`. A base *newer* than this build is still refused — that means
this binary is the stale one and cannot know what the ancestor's records meant.

### Repairing an invalid record

Every mutation preflights the whole file and normally refuses with a "task file
is already invalid — run `tasks check` (nothing was written)" hint when it finds
breakage, since editing on top of a broken file isn't trustworthy. The one
exception is a **targeted repair**: an update command (`schedule`, `undate`,
`due`, `retitle`, …) whose `<ref>` resolves to the *only* broken record may fix
it. Because hand-editing is forbidden and `check` only reports, this is the
supported way to clear a malformed field (e.g. `schedule <ref> 2026-08-01` over
a record with `"scheduled":"not-a-date"`, or `undate <ref>` to drop a bad
stamp).

The contract is narrow:

- Repair engages only when **every** `check` error is on the record the command
  targets. If any other record is also broken, the command still refuses with
  the "already invalid" hint and writes nothing — fix the others first (each via
  its own targeted mutation).
- Raw-safety comes first: a file that isn't valid UTF-8, or that has a line which
  isn't parseable JSON, always refuses — even when that line is the target.
- The target must not be on **line 1**. `check` reports a file's `meta` problems
  against line 1, so in a file with no meta record the first task inherits them
  and "every error is on my record" becomes true of an error the patch cannot
  fix. Such a file needs `tasks check`, not a field patch.
- After the write the file must validate **completely**, or the change rolls back
  (exit 1). A repair can't leave the file partially broken.
- `undo` of a repair faithfully restores the prior (invalid) bytes, so you can
  retry a different fix.
- Among the delegation verbs, only `undelegate` repairs, because it is the only
  one that owns the whole `delegation` field: it may strip a marker a version
  skew or a foreign writer left malformed (a `claimed` marker with no
  `assignee`, say). `delegate`, `claim`, `release`, and `workref` all keep
  refusing on an invalid file, since each of them would have to *read* the
  broken marker to decide what to write. A repair is never granted under an
  `expected_revision`/`If-Match`, whose baseline was computed over the
  malformed bytes.

### Converging a wedged store

The targeted repair above fixes **one** broken record, and it engages only when
that record is the file's last remaining error. That is a real limit, not a
detail, and it produced a dead end (td-d6ed92, td-2addce):

- `check` refuses the **whole file**, and every mutation pre- or post-flights it
  over the whole file.
- The two repairs this codebase documents are **record** repairs. `ensure_id!`
  mints an id for the one record it was asked about; `Format`'s
  `NESTED_FORWARD_COMPAT` comment says an unknown key inside a temporal object
  is "dropped on the next write … the repair path, not data loss".
- So with **two or more** instances of either defect, neither repair can ever
  land. `tasks id` mints one id, the file still fails `check` on the others, and
  the write rolls back. A mutation on a store with two unknown temporal keys
  never reaches the write that would drop them. Reads still work. The store is
  readable and unwritable, and before `repair` the only exit was a hand edit —
  which is exactly what the on-disk format exists to avoid.

`tasks repair` is the converging answer: it fixes **every** instance of every
defect it knows, across both files, and writes **once**, so the file `check`
sees afterwards is already whole. It is deliberately **additive**. No existing
command changed its behavior or its diagnostics:

- `tasks id` on a store with several id-less records still writes, still fails
  the post-write `check`, and still rolls back with `file failed validation
  after the edit — run \`tasks check\``. `ensure_id!` gained no preflight —
  that looks like a harmless optimization and would silently produce the
  *other* wording.
- A mutation on a store with unknown temporal keys still refuses before writing,
  with `task file is already invalid — run \`tasks check\` (nothing was
  written)`.

The two sentences are how a port proves it kept "refused before writing" apart
from "wrote and rolled back" — the files are byte-identical either way, so the
wording and the exit status are the only evidence. Repair tests assert
both, each against the store the porting corpus records it on, and asserts the
absence of the other.

**`updated` is never touched by a repair.** Not written, not cleared, not
bumped. A repair asserts nothing about a task's content — it converges bytes the
store refuses to write over — so stamping it would falsify "when this task last
changed"; would hand the repairing device an unearned win in the last-write-wins
merge, which for a dropped unknown temporal key means beating the newer binary
that understood the field with the copy that just discarded it; and, for a
just-minted id, would be indistinguishable from a task created now, since
`stamp_changed_tasks!` indexes originals by id and a fresh id is in no index.

**What it will not repair.** Anything whose fix requires guessing intent or
would break a reference: a malformed (not absent) `id`, since children may point
at it; a duplicate `id`, since nothing says which copy is canonical; an invalid
state, priority, date, or recur cookie; a `*_time` with no date beside it; a
missing or wrong `meta` record. Each is reported as a blocker in `check`'s own
wording and vetoes the whole pass, which writes nothing.

## Projects

`projects` (alias `pj`) lists projects and areas; the `project <verb>` command
group reads and mutates a single project or area. A fixed verb set avoids the
title ambiguity a bare `project "<ref>"` would create.

| Command | Synonyms | Status | Description |
|---|---|---|---|
| `project create <title> [--json] [--dry-run]` | `project new` | ✅ | Create a new empty project — a section filed under the top-level "Projects" root (created first if the store has none yet, so an empty/rootless file still works). A blank title, or one that duplicates an existing project or area (case-insensitive; the project-ref candidate set, so a duplicate would make later refs ambiguous), exits 1 with the reason. Success prints the new project row (`--json` emits the project object). `--dry-run` writes nothing. Then `move <ref> "<title>"` files tasks into it. `--area` creates a top-level **area** instead, appended after the existing sections, with the same title rules (it may not be the Inbox, "Projects" or a saved GTD list); HTTP: `POST /projects` with `"kind":"area"`. An empty area is listed by `projects --file-order` and resolves as a ref. `--in-area <area>` creates a **project inside that area** instead: a section marked `"role":"project"` filed as the area's last child. The area must be a live, open area (a closed one exits 1 naming its state); the title joins the same one namespace (projects anywhere and areas are unique across the library, case-insensitive). `--area` with `--in-area` exits 1. HTTP: `POST /projects` with `"area_id"`. |
| `project show <ref> [--json]` | | ✅ | One project/area in full: title, kind, rolled-up open/NEXT counts, soonest date, and body note. `--json` is the project object (same shape as a `projects` element). |
| `project complete <ref>` | `project done` | ✅ | Close every open descendant task of the project — the same cascade as `done`: DONE + today's `closed` date, `defer` dropped, and a recurring descendant retired (its cookie removed, no roll-forward). Additionally stamps the section itself DONE with today's date, in the same write. Prints every touched task's new headline (identified by line) plus a line naming the project closed. An **area** is refused (it is ongoing; completing it would close every task in it); finish its tasks, archive it, or remove it when empty. |
| `project drop <ref>` | `project cancel` | ✅ | Cancel every open descendant task — CANCELLED + today's closed date, defer dropped, recurrence retired — and stamp the section CANCELLED. One write. An area is refused, as for `project complete`. |
| `project reopen <ref>` | | ✅ | Clear state and closed from the section, leaving its tasks untouched. |
| `project archive <ref> [--force]` | | ✅ | Sweep the project's whole section subtree to `archive.jsonl` (the root section drops its `parent` and gains today's `archived` stamp). Refuses with exit 1 while the project still has open work unless `--force`; deferred/held tasks (`held_count`) count as open work too. PROPOSED descendants always refuse, even with `--force`, until approved or rejected. An area that holds any project (marked, at any depth) always refuses, even with `--force`, naming the projects: move them out (`project place`) or archive them first. The store decides both under its write lock. |
| `project rename <ref> <new title>` | | ✅ | Replace the section title (leading/trailing space trimmed). A project or area may not take a title another project or area has (case-insensitive). A title that would change what a top-level section's contents are exits 1: `Projects` while a Projects heading exists, or on a section with children while none does (it would make every list inside a project), or a saved-list title (Inbox, Next Actions, Waiting For, Someday / Maybe and their short forms) on a section holding projects. |
| `project note <ref> <text>` · `project note <ref> --clear` | | ✅ | Replace the note shown under a project or area's title (the section `body`), trimmed at both ends; `--clear`, or text that is only spaces, removes it. The Inbox and the Projects heading refuse it, as they refuse a rename. `--dry-run --json` prints `{id, title, dry_run, body}`. Writing the note it already has succeeds, reports `already has that note` and records no history. Give text or `--clear`, not both. One undo step. HTTP: `POST /api/v1/projects/{id}/note` with `{"body": "text"}` (or `null` to clear). |
| `project move <ref> --before <ref> \| --after <ref> [--json] [--dry-run]` | | ✅ | Reorder a project or area among its siblings: it moves, with everything inside it, to just before or after another section with the same parent (a project among projects, an area among top-level sections). Anything else exits 1 and writes nothing; the Inbox and the Projects heading never move. One undoable write. This is the order `projects --file-order` and Daymark's sidebar list. HTTP: `POST /projects/{id}/move`. |
| `project place <ref> --area <area> \| --no-area [--json] [--dry-run]` | | ✅ | Move a project, with everything inside it, to the end of an open area (`--area`) or to the end of the Projects heading (`--no-area`, which creates the heading in the same write when it is missing). The section is marked `"role":"project"` either way, and the marker stays when it later moves back under Projects. `<ref>` may also name a **plain list directly inside an area**: placing it into its own area marks it a project where it stands, which is the one-step conversion of an imported list. Placing a project where it already is changes nothing and exits 0. Refused (exit 1, nothing written): an area or nested list as `<ref>`, a list that itself holds a project, a closed or missing area, or a list whose title another project or area already has. One undoable write. HTTP: `POST /projects/{id}/place` with `{"area_id": id}` or `{"area_id": null}`. |
| `project place --all-in <area> [--json] [--dry-run]` | | ✅ | Mark every plain list directly inside an open area as a project, in place, in one undoable write. `--dry-run` lists them and writes nothing. If any of them holds a project or would collide with another project's or area's title, nothing is changed and every problem is named. No lists left is a clean exit 0. HTTP: `POST /projects/{id}/place_all` with `{"dry_run": bool}`. |
| `project remove <ref> [--json] [--dry-run]` | `project rm` | ✅ | Delete an **empty** project or area: one with no tasks or sub-sections, open or closed. One that holds anything exits 1 naming the reason and writes nothing (move or archive what it holds first); the Inbox and the Projects heading are refused. Archived tasks that came from it restore to the Inbox. One undoable write. HTTP: `DELETE /projects/{id}` (204). |

**Project refs.** A `<ref>` resolves against the `projects` listing including closed: an exact
8-hex section id (case-insensitive) wins, then an `L<line>` section line, then a
case-insensitive title substring across both projects and areas (closed included). Zero matches or
an ambiguous substring exits 2, listing candidates as `L<line>: <title>` — the
same contract as task refs. Every project verb accepts `--json`; all six
mutations accept `--dry-run` and write nothing in that mode.
`tasks list --project <ref>` takes the same ref to list the tasks inside one,
and falls back to a subsection's title or line when no project matches
(Listing one project's tasks, above).

`tasks projects` is the rolled-up listing. By default closed projects are hidden; `--all` includes them and `--closed` selects only closed. `--json` emits the project resource now including `state` and `closed` when present.

Over the HTTP API the same capability is `GET /api/v1/projects` (`?closed=exclude|include|only`),
`POST /api/v1/projects` (create — `{"title": …}` → 201 with the project; 422 on
a blank/duplicate title), `GET/PATCH /api/v1/projects/{id}`, and
`POST /api/v1/projects/{id}/complete`, `/drop`, `/reopen`, and `…/archive` — strict 8-hex ids only,
no fuzzy refs (a transport difference per design rule 7). See
`docs/api/openapi.yaml`.

## Lifecycle / meta

| Command | Alias | Status | Description |
|---|---|---|---|
| `archive` | `x` | ✅ | Sweep each DONE/CANCELLED subtree to `archive.jsonl` (root drops `parent`, gains `archived`). Refuses with exit 1 when any candidate root has a non-closed descendant, including PROPOSED, and explains how to resolve it. Persistence is retry-safe across interruption: the archive is installed first, and live records are removed only when the archive contains exactly one canonical copy of every moved ID; partial or conflicting overlap refuses without deleting live data. In the TUI, `x` previews root and descendant counts and requires `y` confirmation; the Store validates that exact candidate-ID/content fingerprint under the sweep lock, while `n`/`esc` cancels without writing. `--json` emits `{roots, records, moved_ids}` (`roots` matches the human count; `records` is the whole swept subtree); because only a pre-sweep preview knows which records move, the JSON form pins the sweep to that preview and refuses if the store changed in between. `--dry-run` prints that preview and writes nothing — counts, the ids that would move, every blocked root with its open children, and a `fingerprint` — and exits 0 even when roots are blocked. `--fingerprint FP` sweeps only while the preview still carries `FP` (the two-step contract of `GET /api/v1/archive-preview` + `POST /api/v1/archive-sweeps`), refusing `preview_changed` otherwise; it cannot be combined with `--dry-run`. Every refusal is an error object on stdout: `conflict` with `reason` = `open_descendants`, `archive_conflict`, `preview_changed`, or `write_failed`, or `unsupported_schema_version` on a store whose declared schema version this build does not implement. Stray positional arguments are now a usage error (exit 1). |
| `delete <ref>` | | ✅ | Undoable **hard delete** of a task's subtree from the live file — not an alias for `CANCELLED`, and it never touches `archive.jsonl`. A leaf deletes directly; a task that still has descendants is refused (exit 1) unless `--cascade` removes the whole contiguous subtree as one journal entry. Deleting never hoists or reparents children. To protect descendant notes and other content, take the `store_revision` from `tasks history --json` before reviewing the subtree and pass `--store-revision REV` when deleting it. The optional guard rejects any intervening library edit while holding the delete lock. HTTP uses the `store_revision` query parameter alongside the task’s required If-Match. PROPOSED and accepted open tasks resolve directly; `--include-done` additionally widens to closed live tasks. Archived-only ids are not found (exit 2 via ref resolution / `not_found`); a section id is rejected (delete targets tasks). Reports every removed task's pre-delete headline (`--json` → `{deleted: [..]}`); `--dry-run` prints what would be deleted, including the descendant count when cascading, and writes nothing. Undoable via `tasks undo` (restores the exact prior bytes). Cancellation/archival is usually the right call — `delete` is for genuine mistakes. In the TUI, `#` / Delete always confirm first (cascade confirm when the selection has descendants); same domain outcome and shared journal. |
| `import preview <file>` | | ✅ | Show what a task file from another app would create, what it would lose or change, likely duplicates and counts, with a token for exactly that proposal. Writes nothing. With `--select`, `--duplicates`, `--completed` and `--ancestors` it also says what applying that choice does with every item and where each lands. Formats: Todoist CSV, the `tasks-import/1` JSON interchange, iCalendar to-dos, generic CSV and text checklists. See [Import from other apps](#import-from-other-apps). |
| `import apply <file> --token T` | | ✅ | Write a previewed proposal in one journal step, so one `undo` restores both files byte for byte. Refuses when the file, the options, the day or the library changed since the preview. `--select`, `--duplicates`, `--completed` and `--ancestors` choose what is written; a chosen item brings its unchosen parents as open containers unless `--ancestors flat`, and importing such a parent later fills its container in, keeping what was set on it since. After an `undo` the same token applies again. |
| `repair [--dry-run] [--json]` | `fix` | ✅ | Converge a store `check` refuses, in **one pass, one write**. It is the only command that can: every mutation validates the whole file, so the per-record repairs the code already documents cannot land while a second instance of the same defect is present, and the store is readable but unwritable (see Converging a wedged store below). Repairs, across `tasks.jsonl` **and** `archive.jsonl`: a record with no `id` (one is minted, from a pool spanning both files); an unknown key inside `scheduled_time`/`deadline_time` (dropped, the repair `Format::NESTED_FORWARD_COMPAT` documents). Anything else is a **blocker**: the pass refuses with exit 1, reports every blocker with `check`'s own wording, and writes nothing — it never leaves a partially repaired file. A file with an unparseable line or invalid UTF-8 always refuses, since writing would delete the line this build could not read. `--dry-run` reports the same plan and writes nothing. Never touches `updated` (see below). Journaled as a **repair** step, so `undo` faithfully restores the malformed bytes. `--json`: `{action, ok, status, dry_run, written, fixes: [{file, line, kind, message, id?}], blockers: [{file, line, message}]}`; a refusal is the standard error envelope with `error` = `unrepairable` or `unsupported_schema_version`. |
| `snapshot [--closed all\|today\|none] [--archive] [--include history,capabilities] [--json]` | | ✅ | Always prints the full `GET /api/v1/snapshot` JSON envelope. Defaults to all live tasks and no archive. Add either include name, or both in either order, once each. `data.history` holds the same undo, redo and store_revision as `history --json`, under the same shared lock as the views. Its revision equals `meta.store_revision`. `data.capabilities` holds the flags from `GET /api/v1/meta`. Omitted names leave no member. Invalid selections exit 1. |
| `history [--json]` | | ✅ | Peek at the shared journal without moving it: the label the next `undo` would revert and the next `redo` would replay (`nothing to undo` / `null` when a direction is empty), plus the `store_revision` both were read at. `--json` → `{undo, redo, store_revision}`, the same document as `GET /api/v1/history`. A label is the journal's plan: a store edited out-of-band after the journal's tip still shows one, and the step itself then refuses. |
| `order <view> <ref>... \| --clear [--store-revision REV] [--json]` | | ✅ | Set or clear a view's own task order, kept in each task's `ranks` without moving anything in the file. One undoable write that re-ranks as few tasks as it can. See A view's own order. HTTP: `POST`/`DELETE /api/v1/views/{view}/order`. |
| `undo [--store-revision REV] [--json]` | | ✅ | Revert the last mutation via the on-disk journal (`internal/journal`, under `$XDG_STATE_HOME/tasks/journal/`), shared with the TUI and across CLI runs. Refuses (exit 1) if `tasks.jsonl` changed out-of-band since that edit — resolve with `git diff` / `git checkout -- tasks.jsonl`. `--store-revision REV` pins the step to the revision `tasks history` reported, refusing (`reason: stale_store_revision`, nothing written) when any write landed since — the precondition `POST /api/v1/history/undo` requires; an empty value is a usage error. `--json` emits `{action: "undo", label, store_revision}` naming the mutation it reverted and the revision it left, or an `empty`/`conflict` error object. |
| `redo [--store-revision REV] [--json]` | | ✅ | Replay the last undone mutation; same shared journal, conflict guard, and `--store-revision` pin as `undo`, including the `{action: "redo", label, store_revision}` result and its `empty`/`conflict` error objects. |
| `-p [--provider N] [--model N] "prompt"` | | ✅ | Natural-language request via a headless LLM agent (Claude CLI by default, or any configured harness). Leading `--provider`/`--model` override the config default for one run; see [LLM agent settings](#llm-agent-settings). Deliberately has no `--json` — see the opt-out in Structured output (`--json`) coverage. |
| `config [--json]` | | ✅ | Print resolved file paths, `urgent_days`, `max_depth`, theme/colors, effective `timezone`, `time_format`, `delegation_modes`, `delegation_agents`, tzdb version, fallback warning, prompt facts, and each setting's source. |
| `install-merge-driver [DATA_REPO] [--json]` | | ✅ | Verify both JSONL paths select `merge=tasksjsonl`, then idempotently configure Git with the absolute installed executable. Defaults to the configured task-data repository, else the current Git repository. |
| `version [--json]` | `--version` | ✅ | Print the executable version and optional commit metadata without resolving task data. `--json`: `{name, version, commit, reads_since}`, where `reads_since` is the oldest Tasks release that reads everything this engine writes (ADR 0020; the API's `/meta` carries the same value). |
| `help [--json]` | `-h`, `--help` | ✅ | Grouped command reference. Also printed (to stderr, exit 1) on an unknown/absent command. `--json` emits the dispatch registry with command names, aliases, JSON and schema gate support, reasons for exceptions, and optional `usage` (currently on `list`, `move` and `order`). |

Ideas beyond this spec live in `docs/ideas.md`.

## Design rules for new commands

1. **Spec first**: add/adjust the row here before implementing.
2. Keep `cmd/tasks` thin; put shared semantics in `internal/application` and
   persistence in `internal/store`.
3. Mutations use the store writer and history boundary, never direct file
   writes. That buys locking, post-write validation and rollback, persistent
   undo, and crash-safe atomic replacement.
4. Accept synonyms liberally, print the canonical name in output.
5. Every mutation's output includes the resulting headline(s).
6. Tests required: happy path, ref-not-found, ref-ambiguous, and
   a clean structural check after every mutating test.
7. **CLI/API parity by default**: user-visible task semantics belong behind
   `internal/application` and should be exposed consistently by `tasks` and
   the loopback HTTP API. Keep this spec and `docs/api/openapi.yaml` synchronized
   whenever both adapters expose the capability. CLI-only or API-only behavior
   requires an explicitly discussed product/security reason documented in the
   relevant spec (and an ADR or plan when architectural). Adapter mechanics may
   differ — fuzzy refs and friendly input on CLI, stable ids/JSON/ETags over
   HTTP — but the resulting domain behavior must not drift.
