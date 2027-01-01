package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/marcus/tasks/internal/config"
	"github.com/marcus/tasks/internal/record"
)

// modesPlaceholder is where the delegation mode vocabulary goes in the help
// text. A placeholder, not a value: helpTemplate is built during init, and a
// vocabulary read then would freeze the built-in set before any configuration
// was resolved.
const modesPlaceholder = "\x00modes\x00"

// helpText renders the reference for one vocabulary.
func helpText(modes record.ModeVocabulary) string {
	return strings.ReplaceAll(helpTemplate, modesPlaceholder,
		strings.Join(record.Modes(modes).Modes(), "|"))
}

// helpModes is the vocabulary help quotes. help is an EARLY command with no
// surface context, so it resolves configuration itself; resolution reads no
// store and cannot fail, so help still prints when the store is missing or
// broken.
//
// Resolution notes go to stderr the same way the ordinary command path emits
// them. Help is the page that tells a user what the modes ARE, so printing the
// built-in set to somebody whose configured list was ignored, with no word
// about why, is exactly where a silent degradation becomes a wrong answer.
func helpModes() record.ModeVocabulary {
	paths := config.Resolve("", env, nil)
	for _, warning := range paths.Warnings {
		fmt.Fprintln(os.Stderr, warning)
	}
	return paths.Modes()
}

// `tasks help` is REGISTRY-DRIVEN, not a hand-written page.
//
// The reference text below is prose a human reads; the table under it is the
// same dispatch data tasks resolves aliases through, and `help --json`
// emits it verbatim. That is the point: an agent scripting this CLI must be
// able to ask "what commands exist, and which of them give me a machine-
// readable result?" and get a true answer without scraping the help page.
//
// `json: false` is an explicit opt-out carrying a stated reason, and a
// schema-gate exemption carries one too. A command cannot join the set without
// someone deciding, in this file, what its structured result is.

// helpTemplate is tasks HELP, byte for byte, with one hole in it. It is
// stderr/stdout contract: `tasks` with no arguments and `tasks <typo>` both
// print it.
//
// The delegation line carries modesPlaceholder rather than a vocabulary,
// because help is printed WITHOUT A STORE — a typo'd command prints it before
// any store exists, and an unreadable or misconfigured store must still print
// help rather than fail. The vocabulary is filled in at print time from the
// CONFIG file, which is the same input the store's vocabulary comes from and
// which resolution can never fail on: a malformed list degrades to the built-in
// set with a warning. That is what stops `tasks help` and `tasks delegate` from
// giving a user two different answers about the same word.
var helpTemplate = "tasks — a plain-text GTD CLI over tasks.jsonl. Every command has a short alias." + "\n" +
	"" + "\n" +
	"Read:" + "\n" +
	"  agenda    a              dated items, soonest first" + "\n" +
	"  next      n              NEXT actions grouped by context" + "\n" +
	"  quadrants q              Covey 2x2: priority (A/B) + near deadline, or tags" + "\n" +
	"  inbox     i              unprocessed INBOX items" + "\n" +
	"  projects  pj             projects & areas rolled up over their open tasks" + "\n" +
	"                           (open/NEXT counts, date, stuck; --closed / --all)" + "\n" +
	"  list      l [filters]    tasks by state. Filters: @context /text +tag -A|-B|-C" + "\n" +
	"                           Scope: --open/-o (default) --proposed --done/-d" + "\n" +
	"                           --archived/-x --all/-a --rejected (choose one)" + "\n" +
	"                           --rejected lists proposals declined in the last 30" + "\n" +
	"                           days, newest first, live + archived (see unreject)" + "\n" +
	"                           --deferred/-D all unavailable · --unavailable canonical spelling" + "\n" +
	"                           --someday/--on-hold own indefinite holds · --recurring/-R repeating" + "\n" +
	"                           --delegated any delegation · --agent-ready claimable" + "\n" +
	"                           agent work, ranked by priority then date" + "\n" +
	"                           --agent <name|none|any> with --agent-ready: only the" + "\n" +
	"                           tasks reserved for that agent (none: unreserved pool)" + "\n" +
	"                           --awaiting-review results agents handed in, to" + "\n" +
	"                           complete (done) or send back (send-back)" + "\n" +
	"                           --body/-b widens /text search into task notes" + "\n" +
	"                           --project <ref> only the tasks inside one project" + "\n" +
	"                           or area, at any depth; an area includes the" + "\n" +
	"                           projects in it (ref as for project show; else a" + "\n" +
	"                           list inside one, by title or L<line>). Every" + "\n" +
	"                           scope and filter applies: by default its open tasks" + "\n" +
	"                           that are available now (--unavailable: the open" + "\n" +
	"                           ones behind a start date or a hold), --done what it" + "\n" +
	"                           finished, --archived what was swept out of it," + "\n" +
	"                           --all everything. Archived tasks it cannot place" + "\n" +
	"                           (archived before v1.20.0, or their parent was" + "\n" +
	"                           deleted) are counted on stderr" + "\n" +
	"  show      s <ref>        one task in full (headline + notes + links)" + "\n" +
	"                           --archived/-x reads archive.jsonl; an archived" + "\n" +
	"                           id nothing live matches also falls back there" + "\n" +
	"  links     urls [<ref>]   links in task notes, by system (slack, jira, …)" + "\n" +
	"                           --system <name> filters · --all widens the listing" + "\n" +
	"                           to done + archived (<ref> stays live-file) · --json" + "\n" +
	"                           --url <url> only tasks carrying that link" + "\n" +
	"  open      o <ref> [n]    open a task's link in the browser (n or --system" + "\n" +
	"                           picks among several; --print shows instead;" + "\n" +
	"                           --json reports the link it acted on)" + "\n" +
	"  id           <ref>       print a task's stable id (assigns one if absent)" + "\n" +
	"  check     k              validate tasks.jsonl structure" + "\n" +
	"  repair    fix            fix what check refuses, in one pass, where no" + "\n" +
	"                           other command can (id-less records, unknown keys" + "\n" +
	"                           inside scheduled_time/deadline_time)." + "\n" +
	"                           --dry-run reports without writing; --json" + "\n" +
	"" + "\n" +
	"Capture:" + "\n" +
	"  capture   c \"text\"       new item. Flags: --due --scheduled --priority" + "\n" +
	"                           --tag --context --no-host-context --state" + "\n" +
	"                           --project --under --recur --recur-anchor scheduled --lead --note" + "\n" +
	"                           --link URL [--label TEXT] (repeatable; adds formal" + "\n" +
	"                           links in the same write/undo step as the task, and" + "\n" +
	"                           a title ending in a bare URL lifts it into one)" + "\n" +
	"                           (--under <ref> nests it below a task; caps at max_depth)" + "\n" +
	"                           --recur with no date starts repeating today; adding" + "\n" +
	"                           --lead instead anchors on the schedule's FIRST" + "\n" +
	"                           occurrence, so the window opens before it rather" + "\n" +
	"                           than in the past" + "\n" +
	"  propose     \"text\"       inert PROPOSED item for owner review. Capture flags" + "\n" +
	"                           except --state/--recur; repeat --note for rationale." + "\n" +
	"                           --by NAME [--by-kind agent|human] records who" + "\n" +
	"                           proposed it (default: TASKS_PROPOSER, then" + "\n" +
	"                           TASKS_WORKER_ID as an agent). No host context" + "\n" +
	"" + "\n" +
	"Follow-up templates (--json, optional --if-match <task_revision> on writes)" + "\n" +
	"  flow set <id> --file <path|->   spawn fresh tasks when this task is done" + "\n" +
	"  flow show <id>                  show the graph, origin and weather hold" + "\n" +
	"  flow clear <id>                 remove future follow-ups from one task" + "\n" +
	"  flow weather-ready <id>         release the weather hold, keep the start" + "\n" +
	"" + "\n" +
	"Task chains (--json, optional --if-match <store_revision> on writes)" + "\n" +
	"  chain set <id>[:days] <id>[:days] ...   first is current, last leads back" + "\n" +
	"                           days after completion, omitted means immediate" + "\n" +
	"                           --once closes each step and ends after the last" + "\n" +
	"  chain show <id>          show steps in order, starting with the current one" + "\n" +
	"  chain clear <id>         remove the loop and release its waiting tasks" + "\n" +
	"" + "\n" +
	"Update (take <ref>; support --dry-run/--json/--include-done):" + "\n" +
	"  approve      <ref>...     accept PROPOSED into INBOX; --done also completes" + "\n" +
	"                           it in the same write/undo step (work already done)" + "\n" +
	"  reject       <ref>... [--note] decline PROPOSED into CANCELLED; repeat --note" + "\n" +
	"                           for withdrawal rationale (visible in `show`)" + "\n" +
	"  approve <ref>... --delegate <mode> [--agent <name>] [--note <text>]" + "\n" +
	"  approve <ref>... --agent <name>   agent decides how far to go (mode open)" + "\n" +
	"  approve <ref>... --to <email> [--delegate <mode>] [--keep-state]" + "\n" +
	"                           approve AND delegate in one write/undo step; the" + "\n" +
	"                           tasks land in TODO (a person's in WAITING), not INBOX" + "\n" +
	"                           approve and reject take several refs: one write," + "\n" +
	"                           one undo step, all or nothing (no --dry-run)" + "\n" +
	"  unreject     <ref>       restore a rejected proposal to PROPOSED in place," + "\n" +
	"                           same id, title, notes and links (see list --rejected)" + "\n" +
	"  done      d <ref>        mark DONE (cascades to open subtasks) — or roll a" + "\n" +
	"                           recurring task forward (aka complete, close)" + "\n" +
	"  cancel      <ref> [--note] mark CANCELLED (aka drop); repeat --note for reason" + "\n" +
	"  state     mv <ref> <STATE>       any state transition" + "\n" +
	"  due          <ref> <date/time>   set/replace DEADLINE   (aka deadline, reschedule)" + "\n" +
	"  schedule     <ref> <date/time>   set/replace Available from (SCHEDULED)" + "\n" +
	"  due|schedule --explain \"<date>\" parse/preview a date, no task needed" + "\n" +
	"                                   (trailing zone/floating/fold=later words ok)" + "\n" +
	"  undate       <ref> [--kind deadline|scheduled]   remove date stamp(s)" + "\n" +
	"  priority pri <ref> <A|B|C|none>  set/clear priority (incl. PROPOSED)" + "\n" +
	"  retitle rename <ref> \"title\"     replace title (incl. PROPOSED)" + "\n" +
	"  tag          <ref> +t -t @ctx -@ctx   edit tags/contexts (incl. PROPOSED)" + "\n" +
	"  link add     <ref> <url> [--label TEXT] append a formal link" + "\n" +
	"  link rm      <ref> <n|url>             remove a formal link (n is formal-only)" + "\n" +
	"  link set     <ref> <n> --label TEXT     rename a formal link (n is formal-only)" + "\n" +
	"  note         <ref> \"text\"        append a body line (incl. PROPOSED)" + "\n" +
	"  checklist    <ref> [add \"text\" [--note \"text\"] | heading \"text\" | check|uncheck|cancel|uncancel|remove <n>" + "\n" +
	"                     | --set-json '[...]']   the task's checklist, numbered from 1" + "\n" +
	"  migrate checklists   move \"- [ ]\" note lines into checklists (once; undoable)" + "\n" +
	"  migrate cancelled-checklist-items  mark items imported as \"... (canceled)\" cancelled (undoable)" + "\n" +
	"  move         <ref> \"Section\"     relocate the subtree under a heading" + "\n" +
	"                                   (top-level or a nested project section;" + "\n" +
	"                                    incl. PROPOSED — filing is not approving)" + "\n" +
	"               <ref> --under <ref> nest the subtree below another task (≤ max_depth)" + "\n" +
	"               <ref> --top         unnest the subtree back to the section level" + "\n" +
	"               <ref> [\"Section\"|--under <ref>] --before <ref>" + "\n" +
	"                                   place the subtree before a stable sibling" + "\n" +
	"               <ref> --root [--before <ref>]  move to the file root (unfiled)" + "\n" +
	"               --store-revision REV  guard any placement except --top" + "\n" +
	"                                     with the pin from history --json" + "\n" +
	"  order        <view> <ref> [<ref>...]  give the tasks this order in a view" + "\n" +
	"                                   of a client's own, e.g. today (rewrites as" + "\n" +
	"                                   few ranks as it can; --store-revision REV)" + "\n" +
	"               <view> --clear      drop the view's order from every task" + "\n" +
	"  recur repeat <ref> <schedule>    repeat on done; --anchor scheduled|deadline" + "\n" +
	"                                   calendar: every mon,wed · m:15 · 2nd tuesday ·" + "\n" +
	"                                   last day of the month · every july 4" + "\n" +
	"                                   --from schedule|completion (intervals only) ·" + "\n" +
	"                                   --on <date> seeds a stamp" + "\n" +
	"               <ref>               read-only: the schedule + its next dates" + "\n" +
	"                                   (--count N, default 5 · --json)" + "\n" +
	"               --explain \"<sched>\" parse/preview any schedule, no task needed" + "\n" +
	"  lead           <ref> <span|off>   hide until a span before its date: 3w · 2d ·" + "\n" +
	"                                   1m · 5h · \"a week\" · off (anchor = deadline" + "\n" +
	"                                   if it has one, else Available from)" + "\n" +
	"                 <ref>              read-only: the window and when it opens" + "\n" +
	"                 --explain \"<span>\" [--anchor <date>]  preview, no task needed" + "\n" +
	"  defer   snooze <ref> [date/time] defer until exact value; omitted means On Hold" + "\n" +
	"  someday        <ref>             put on indefinite hold (Someday/Maybe)" + "\n" +
	"  activate       <ref>             make available now (undefer, resume)" + "\n" +
	"  delete         <ref>             remove a mistaken task, undoable via undo" + "\n" +
	"                                   --cascade also deletes every descendant" + "\n" +
	"                                   --store-revision REV guards all task content" + "\n" +
	"                                   For ordinary work use cancel or archive." + "\n" +
	"" + "\n" +
	"Delegation (hand a task to a person or to the agent pool):" + "\n" +
	"  delegate <ref> " + modesPlaceholder + "   agent-ready at that authority" + "\n" +
	"    --agent <name>                reserve it for one named agent; only a" + "\n" +
	"                                  worker with that id may claim it. The mode" + "\n" +
	"                                  is optional: without one the agent decides" + "\n" +
	"                                  how far to go (mode open; the pool always" + "\n" +
	"                                  needs a real mode)." + "\n" +
	"                                  --agent any|none|off|pool clears it" + "\n" +
	"                                  back to the pool; leaving it out keeps it" + "\n" +
	"  delegate <ref> --to <email> [" + modesPlaceholder + "] [--keep-state]" + "\n" +
	"                                  hand to a person; sets WAITING. A mode is" + "\n" +
	"                                  optional here and says what was asked for" + "\n" +
	"    --note \"<text>\" · --note-file <path> · --note-file -   the briefing the" + "\n" +
	"                                  receiver reads, written in the SAME undo" + "\n" +
	"                                  step as the delegation (2000 chars max;" + "\n" +
	"                                  `-` reads stdin, so a long brief needn't" + "\n" +
	"                                  fight shell quoting)" + "\n" +
	"  delegate <ref> --note <text|off>  rewrite or clear the briefing on an" + "\n" +
	"                                  existing delegation (off/none clear)" + "\n" +
	"  undelegate <ref>                clear the marker (also revokes a claim)" + "\n" +
	"  workref <ref> <url-or-id|off>   record where the work lives (one reference)" + "\n" +
	"  claim <ref> --worker <id>       atomic pickup of agent-ready work; --json" + "\n" +
	"                                  re-emits the full task so an agent reads its" + "\n" +
	"                                  authority in one step" + "\n" +
	"  release <ref> --worker <id>     hand a claim back to agent-ready" + "\n" +
	"                                  --note \"blocker\" appends a note in the same" + "\n" +
	"                                  undo step · --force is the owner override" + "\n" +
	"  progress <ref> \"<one line>\" --worker <id> --claimed-at <stamp>" + "\n" +
	"                                  what the holding worker is doing" + "\n" +
	"                                  now (200 chars). One line is kept, and no undo" + "\n" +
	"                                  step is made. A line within 15 s of the last is" + "\n" +
	"                                  skipped without an error; never wait or retry" + "\n" +
	"  result <ref> \"<summary>\" --worker <id> --claimed-at <stamp>" + "\n" +
	"                                  hand the work in for review, once per claim;" + "\n" +
	"                                  the owner then uses done or send-back. Both" + "\n" +
	"                                  take the delegation.at the claim returned as" + "\n" +
	"                                  --claimed-at. Put the" + "\n" +
	"                                  answer in the first line (2000 chars max;" + "\n" +
	"                                  --file <path|-> reads it from a file or stdin)" + "\n" +
	"                                  --work-ref <url-or-id> links longer work" + "\n" +
	"  send-back <ref> --note \"<text>\"   return a result to the agent that handed it" + "\n" +
	"                                  in: agent-ready again, reserved for that agent." + "\n" +
	"                                  The result and the note are kept in the notes" + "\n" +
	"  list --delegated · --agent-ready · --awaiting-review   the delegation read" + "\n" +
	"                                  scopes; the last is results to decide" + "\n" +
	"  delegation-targets              recent targets (agent, pool, person) with" + "\n" +
	"                                  the mode last used, newest first; agents" + "\n" +
	"                                  that proposed or claimed work count too" + "\n" +
	"  --worker defaults from TASKS_WORKER_ID; the flag always wins." + "\n" +
	"  A lost claim race exits 1 with `conflict: already claimed by <id> at <ts>`" + "\n" +
	"  on stderr, <ts> in your zone and clock; --json keeps the stored UTC `at`." + "\n" +
	"  A claim on a task reserved for another agent exits 1 with" + "\n" +
	"  `conflict: reserved for <name>` (--json adds reserved_for)." + "\n" +
	"" + "\n" +
	"Projects (a project/area is a rolled-up section):" + "\n" +
	"  projects  pj             list projects & areas (see Read above)" + "\n" +
	"  project create \"title\"   new empty project under the \"Projects\" root" + "\n" +
	"                           (--area: a new top-level area instead;" + "\n" +
	"                           --in-area <area>: a project inside that area)" + "\n" +
	"  project show <ref>       one project/area in full" + "\n" +
	"  list --project <ref>     the tasks inside one: open and available now by" + "\n" +
	"                           default, which can be fewer than the open count" + "\n" +
	"                           projects shows (that one includes future-dated" + "\n" +
	"                           tasks; --unavailable lists the ones left out)." + "\n" +
	"                           An area lists its projects' tasks too, which its" + "\n" +
	"                           count in projects leaves to them. --done, --all" + "\n" +
	"                           and the other list scopes apply" + "\n" +
	"  project complete <ref>   close tasks + stamp project DONE (aka done)" + "\n" +
	"  project drop <ref>       cancel tasks + stamp project CANCELLED (aka cancel)" + "\n" +
	"  project reopen <ref>     clear project stamp; leave tasks closed" + "\n" +
	"  project archive <ref>    sweep the project's subtree to archive.jsonl" + "\n" +
	"                           (--force past remaining open tasks; an area" + "\n" +
	"                           holding projects is refused, --force too)" + "\n" +
	"  project rename <ref> \"title\"   retitle the section" + "\n" +
	"  project note <ref> \"text\"      replace the note under its title" + "\n" +
	"                           (--clear removes it)" + "\n" +
	"  project move <ref> --before|--after <ref>   reorder among its siblings" + "\n" +
	"  project place <ref> --area <area> | --no-area" + "\n" +
	"                           move a project into an area or back under Projects" + "\n" +
	"                           (a plain list inside an area becomes a project)" + "\n" +
	"  project place --all-in <area> [--dry-run]" + "\n" +
	"                           make every plain list of the area a project" + "\n" +
	"  project remove <ref>     delete an EMPTY project or area (aka rm)" + "\n" +
	"                           (refs: id · L<line> · title substring · --json/--dry-run)" + "\n" +
	"" + "\n" +
	"Import from other apps (nothing is written until you apply):" + "\n" +
	"  import preview <file>   show what a file would create, what would be lost," + "\n" +
	"                           likely duplicates, and a token for exactly that" + "\n" +
	"                           --format todoist|json|ics|csv|text (else detected)" + "\n" +
	"                           --into <section> · --column field=Header (csv)" + "\n" +
	"                           --date-order mdy|dmy · `-` reads standard input" + "\n" +
	"                           --select 1,4,7 · --duplicates skip|keep" + "\n" +
	"                           --completed include|exclude: preview that choice" + "\n" +
	"                           --ancestors carry|flat: a chosen item brings its" + "\n" +
	"                           unchosen parents as open containers, or lands flat;" + "\n" +
	"                           importing such a parent later fills it in and keeps" + "\n" +
	"                           what you set on it since" + "\n" +
	"  import apply <file> --token T   write that proposal in one undo step, with" + "\n" +
	"                           the same options; after `undo` the token applies again" + "\n" +
	"" + "\n" +
	"Lifecycle:" + "\n" +
	"  restore <id>            restore one archived task or section with descendants" + "\n" +
	"                           --dry-run previews the destination and new state" + "\n" +
	"                           --keep-closed preserves status, --if-match REV pins" + "\n" +
	"  restore --sections      list archived sections, including empty projects" + "\n" +
	"  archive   x              sweep DONE/CANCELLED to archive.jsonl" + "\n" +
	"                           (--json: {roots, records, moved_ids};" + "\n" +
	"                           --dry-run previews it, blocked roots included)" + "\n" +
	"  " + snapshotUsage + "\n" +
	"                           read tasks, views and optional history as one JSON document\n" +
	"  history                  peek the next undo/redo labels and store revision" + "\n" +
	"  undo                     revert the last mutation (shared with the TUI)" + "\n" +
	"  redo                     replay the last undone mutation" + "\n" +
	"                           (both --json: {action, label, store_revision};" + "\n" +
	"                           --store-revision REV refuses if the store moved)" + "\n" +
	"  config                   show resolved file paths and their sources" + "\n" +
	"  install-merge-driver [DATA_REPO]   configure Git's tasksjsonl driver" + "\n" +
	"  version                  print build version (--json available)" + "\n" +
	"  -p \"...\"                 hand a request to an LLM agent" + "\n" +
	"                           (-p [--provider N] [--model N] \"...\")" + "\n" +
	"  help      -h             this message (--json: the command registry —" + "\n" +
	"                           every command, its aliases, and its --json answer)" + "\n" +
	"" + "\n" +
	"Files: configure TASKS_DIR (or TASKS_FILE/TASKS_ARCHIVE) env vars, or" + "\n" +
	"~/.config/tasks/config (dir = / file = / archive = lines). With no configured" + "\n" +
	"location, tasks refuses to read or write." + "\n" +
	"Quadrants urgency window: urgent_days = N in the config file, or TASKS_URGENT_DAYS" + "\n" +
	"env (default 3) — a DEADLINE within N days counts as urgent." + "\n" +
	"TUI colors: theme = default|mono|dracula|nord|catppuccin-mocha|... and" + "\n" +
	"color.<slot> = <spec> in the config file (or TASKS_THEME env; NO_COLOR" + "\n" +
	"honored) — see docs/cli-spec.md (TUI colors)." + "\n" +
	"Link shorthands: link.jira = https://acme.atlassian.net/browse/%s in the config" + "\n" +
	"lets notes say jira:OPS-1234; system.gitlab = gitlab.acme.io names custom hosts." + "\n" +
	"Host contexts: host_context.my-mac.local = @home adds that context to new tasks" + "\n" +
	"(not to proposals)." + "\n" +
	"Named agents: delegation_agents = clara, wren (or TASKS_DELEGATION_AGENTS) lists" + "\n" +
	"agents pickers offer; a delegation is never checked against it." + "\n" +
	"" + "\n" +
	"Dates: 2026-07-15 · fri · tomorrow · two weeks · in two weeks · 2d · 2w · 2m · 2y" + "\n" +
	"       two minutes · in two minutes · two minutes from now (timed; minute precision)" + "\n" +
	"Timed values: --timezone Europe/London · --floating · --fold earlier|later" + "\n" +
	"Refs:  a case-insensitive title substring, an exact id, or L<line>." + "\n" +
	"JSON:  every command takes --json except -p and merge-driver; `tasks help" + "\n" +
	"       --json` lists them. On failure branch on the exit code — stdout is" + "\n" +
	"       often empty; some commands add an {\"error\",\"action\",\"message\"} object." + "\n" +
	"Full spec: docs/cli-spec.md" + "\n"

// helpCommand is one row of the dispatch registry.
type helpCommand struct {
	usage      string
	name       string
	aliases    []string
	json       bool
	jsonReason string
	gate       bool
	gateReason string
}

// helpCommands is Tasks::CliCommands::ALL, in declaration order — which is the
// order `help --json` publishes and the order the reference text groups by.
var helpCommands = []helpCommand{
	{name: "agenda", aliases: []string{"a"}, json: true, gate: true},
	{name: "next", aliases: []string{"n"}, json: true, gate: true},
	{name: "quadrants", aliases: []string{"q"}, json: true, gate: true},
	{name: "inbox", aliases: []string{"i"}, json: true, gate: true},
	{name: "projects", aliases: []string{"pj"}, json: true, gate: true},
	{name: "list", usage: listUsage, aliases: []string{"l"}, json: true, gate: true},
	{name: "show", aliases: []string{"s"}, json: true, gate: true},
	{name: "links", aliases: []string{"urls"}, json: true, gate: true},
	{name: "open", aliases: []string{"o"}, json: true, gate: true},
	{name: "id", json: true, gate: true},
	{name: "check", aliases: []string{"k"}, json: true, gateReason: "It is the diagnostic the refusal sends you to. A `check` that refused an unsupported store would close the loop it exists to open, leaving no command able to name the version."},
	{name: "project create", aliases: []string{"project new"}, json: true, gate: true},
	{name: "project show", json: true, gate: true},
	{name: "project complete", aliases: []string{"project done"}, json: true, gate: true},
	{name: "project drop", aliases: []string{"project cancel"}, json: true, gate: true},
	{name: "project reopen", json: true, gate: true},
	{name: "project archive", json: true, gate: true},
	{name: "project rename", json: true, gate: true},
	{name: "project note", usage: "tasks project note <ref> <text> | --clear [--dry-run] [--json]", json: true, gate: true},
	{name: "checklist", json: true, gate: true},
	{name: "migrate", json: true, gate: true},
	{name: "project move", json: true, gate: true},
	{name: "project place", json: true, gate: true},
	{name: "project remove", aliases: []string{"project rm"}, json: true, gate: true},
	{name: "capture", usage: "tasks capture <text> [--due <date>] [--scheduled <date>] [--recur <schedule>] [--recur-anchor scheduled] [--lead <span>] [--json]", aliases: []string{"add", "c"}, json: true, gate: true},
	{name: "propose", usage: "tasks propose <text> [--by <name> [--by-kind agent|human]] [--due <date>] [--scheduled <date>] [--lead <span>] [--note <text>] [--json]", json: true, gate: true},
	{name: "approve", json: true, gate: true},
	{name: "reject", json: true, gate: true},
	{name: "unreject", json: true, gate: true},
	{name: "delegate", json: true, gate: true},
	{name: "undelegate", json: true, gate: true},
	{name: "workref", aliases: []string{"work-ref"}, json: true, gate: true},
	{name: "claim", json: true, gate: true},
	{name: "release", json: true, gate: true},
	{name: "progress", usage: "tasks progress <ref> <one line> --worker <id> --claimed-at <stamp> [--json]", json: true, gate: true},
	{name: "result", usage: "tasks result <ref> <summary>|--file <path|-> [--work-ref <url-or-id>] --worker <id> --claimed-at <stamp> [--json]", json: true, gate: true},
	{name: "send-back", usage: "tasks send-back <ref> --note <text>|--note-file <path|-> [--json]", json: true, gate: true},
	{name: "delegation-targets", usage: "tasks delegation-targets [--json]", json: true, gate: true},
	{name: "done", aliases: []string{"complete", "close", "d"}, json: true, gate: true},
	{name: "due", aliases: []string{"deadline", "reschedule"}, json: true, gate: true},
	{name: "schedule", json: true, gate: true},
	{name: "undate", json: true, gate: true},
	{name: "state", aliases: []string{"mv"}, json: true, gate: true},
	{name: "cancel", aliases: []string{"drop"}, json: true, gate: true},
	{name: "priority", aliases: []string{"pri"}, json: true, gate: true},
	{name: "retitle", aliases: []string{"rename"}, json: true, gate: true},
	{name: "tag", json: true, gate: true},
	{name: "link add", json: true, gate: true},
	{name: "link rm", json: true, gate: true},
	{name: "link set", json: true, gate: true},
	{name: "note", json: true, gate: true},
	{name: "move", usage: moveUsage, json: true, gate: true},
	{name: "order", usage: orderUsage, json: true, gate: true},
	{name: "delete", json: true, gate: true},
	{name: "flow set", json: true, gate: true},
	{name: "flow clear", json: true, gate: true},
	{name: "flow show", json: true, gate: true},
	{name: "flow weather-ready", json: true, gate: true},
	{name: "chain set", json: true, gate: true},
	{name: "chain show", json: true, gate: true},
	{name: "chain clear", json: true, gate: true},
	{name: "recur", usage: recurUsage, aliases: []string{"repeat", "every"}, json: true, gate: true},
	{name: "lead", aliases: []string{"leadtime", "lead-time"}, json: true, gate: true},
	{name: "defer", aliases: []string{"snooze"}, json: true, gate: true},
	{name: "someday", json: true, gate: true},
	{name: "activate", aliases: []string{"undefer", "resume"}, json: true, gate: true},
	{name: "archive", aliases: []string{"x"}, json: true, gate: true},
	{name: "restore", json: true, gate: true},
	{name: "import preview", usage: importUsage, json: true, gate: true},
	{name: "import apply", usage: importUsage, json: true, gate: true},
	{name: "repair", aliases: []string{"fix"}, json: true, gate: true},
	{name: "snapshot", usage: snapshotUsage, json: true, gate: true},
	{name: "history", json: true, gate: true},
	{name: "undo", json: true, gate: true},
	{name: "redo", json: true, gate: true},
	{name: "config", json: true, gateReason: "It reports where the store IS, never what it contains. Finding the file is a precondition for fixing a version skew, so it must answer for a store no other command will touch."},
	{name: "install-merge-driver", json: true, gateReason: "It configures Git from explicit repository metadata and never reads the task store."},
	{name: "version", aliases: []string{"--version"}, json: true, gateReason: "It reports build metadata and never reads the task store."},
	{name: "help", aliases: []string{"-h", "--help"}, json: true, gateReason: "It reads this registry, not the store."},
	{name: "-p", aliases: []string{"--prompt"}, jsonReason: "The result is an LLM harness's free-form transcript, not a value this CLI computes; the mutations it makes are readable through the commands that do emit JSON.", gate: true},
	{name: "merge-driver", jsonReason: "Git plumbing. Git supplies the three merge-stage paths and reads the merged file and the exit code; stdout is not a result surface.", gateReason: "Git hands it three merge-stage paths and never the configured store, so there is no store to gate. JsonlMerge applies the version rule to each of those three inputs itself."},
}

// help prints the reference, or the registry itself under --json.
//
// Extra positionals are IGNORED rather than refused: `tasks help list` and
// `tasks help --anything` still print the reference. Help is the command you
// reach for when you are already unsure, so it must not be the one that
// rejects your guess.
func helpSurface(_ *surfaceContext, args []string) int {
	if !contains(args, "--json") {
		out(helpText(helpModes()))
		return 0
	}
	w := jsonWriter()
	w.BeginObject()
	w.Key("commands")
	w.BeginArray()
	for _, command := range helpCommands {
		w.BeginObject()
		w.KeyStr("name", command.name)
		if command.usage != "" {
			w.KeyStr("usage", command.usage)
		}
		w.Key("aliases")
		w.Strings(command.aliases)
		w.KeyBool("json", command.json)
		w.KeyBool("schema_gate", command.gate)
		if !command.json {
			w.KeyStr("json_reason", command.jsonReason)
		}
		if !command.gate {
			w.KeyStr("schema_gate_reason", command.gateReason)
		}
		w.EndObject()
	}
	w.EndArray()
	w.EndObject()
	if err := w.Err(); err != nil {
		return abort(err.Error())
	}
	out(w.String())
	return 0
}

func init() {
	register("help", helpSurface)
}
