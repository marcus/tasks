# Importing tasks from other apps

Tasks reads a task file from another app, shows exactly what it would create
and what it cannot keep, and only then writes. This page covers what each
format maps to, what each one loses, and the `tasks-import/1` JSON interchange
format an app can produce from any source.

The commands are in [the CLI contract](cli-spec.md#import-from-other-apps) and
the routes in [the OpenAPI description](api/openapi.yaml). Both run the same
import core (`internal/importer`), which takes the file's bytes and opens no
file or socket of its own.

## How an import works

1. **Preview.** Send the file. The answer is a proposal: every task and
   project it would create, with hierarchy, state, dates, repeat, priority,
   tags, notes and links; every field it would lose or change, with the
   original value; likely duplicates; warnings; and a token. Nothing is
   written, and no id is minted.
2. **Apply.** Send the same file and options again, with the token and a
   selection. The engine makes the same plan under the write lock. If the
   file, the options, the library or the day changed since the preview, the
   token no longer matches and the apply is refused as stale. Otherwise
   everything lands in one write and one journal step, so one Undo restores
   both library files byte for byte.

The engine keeps nothing between the two calls. That is why the file is sent
twice, and why a preview is safe to run as often as you like.

### Destination

- By default, tasks with no list go to the top-level `Inbox`, and each source
  list, section or project becomes a project under the top-level `Projects`
  heading. A missing heading is created when the import is applied.
- With a chosen section (`--into`, or `into` over HTTP), everything is filed
  under that section and source lists become sections inside it.

A task takes the state `INBOX` only when it lands directly in the Inbox with
no date. Every other open task is `TODO`, a completed one is `DONE` and a
cancelled one is `CANCELLED`, closed on the day the source gives or, when it
gives none, on the day of the import (with a warning).

### Duplicates

An item is a likely duplicate when:

- a task already in the library carries the same source identifier (see
  below), in the live file or the archive; or
- the library parent it would be filed under already has a task or project
  with the same title, compared without case and with runs of spaces as one; or
- an earlier item in the same file has the same source id, or the same title
  under the same parent.

Applying skips duplicate tasks unless the selection keeps them. A project
that matches an existing open project is never duplicated: the new tasks are
filed in the existing one. A skipped item never takes its children with it.
A new task under a skipped parent is filed under the existing task or project
that parent matched, or under the nearest imported ancestor, or at the
destination.

### Source identifiers

Every imported task records where it came from as the first line of its
notes:

```
Imported [2026-12-12] from todoist (source 88997bcc79e987ce).
```

The identifier is a digest. For formats with stable ids (`UID` in iCalendar,
`id` in the interchange format, an `id` column in CSV) it is derived from the
format and that id. For formats without ids (Todoist CSV, text) it is derived
from the format, the destination, the item's path of titles and its position
among same-titled siblings. Importing the same file again into the same place
therefore finds each task even after it was renamed, moved, completed or
archived in Tasks. Only the first line of the notes counts, so a line like
it quoted further down (for example in notes brought in from a file) never
identifies anything. Deleting that line, or writing other text above it,
makes the task invisible to this check, and title matching is what is left.

There is no schema field for this. It lives in the notes so that existing
files, older binaries and the merge driver see nothing new.

### Text hygiene

A title is one line: line breaks and tabs in a source title become spaces.
Control characters are removed from titles, notes and tags, and the item
reports that as a change. An imported file is someone else's bytes, and an
escape sequence in a title would reach every terminal that lists the task. A
tag is one word, so whitespace inside a source label becomes a hyphen
(reported), and a label named `defer` is not imported because that tag means
on hold in Tasks.

### Limits

Each limit refuses the whole import. Nothing is truncated.

| Limit | Value | Refusal reason |
| --- | --- | --- |
| Source size | 8 MiB, UTF-8 | `too_large` |
| Tasks and projects in one file | 10,000 | `too_many_items` |
| Nesting of tasks | the library's `max_depth` (default 4) | `too_deep` |

A file that is not valid UTF-8, cannot be parsed, or is in no format the
engine can tell is refused with `malformed_source` or `unsupported_format`.
Delimited files are read with strict quoting: a stray quote is refused with
its line, because reading past one can merge rows without a sign.

### Recurrence

A repeat is stored only when the engine's own recurrence has an exact
equivalent. The candidate value goes through the engine's parser, and the
preview shows the next three dates the engine itself would roll to. Anything
else is reported as a loss with the original rule, and the task is imported
once.

| Source repeat | Stored as |
| --- | --- |
| every N days, weeks, months or years on a fixed schedule | `++Nd`, `++Nw`, `++Nm`, `++Ny`: stays on the source's dates and lands on the next one still ahead |
| every N units counted from completion | `.+Nd` and so on |
| named weekdays, every N weeks | `w:mon,wed`, `2w:sat` |
| every day, limited to named weekdays | `w:mon,tue,wed,thu,fri` |
| day of the month, or the last day | `m:15`, `m:1,15`, `m:last` |
| numbered weekday in the month | `m:2tue`, `m:lastfri` |
| a date in the year | `y:07-04` |
| numbered weekday in one month of the year | `y:11:3thu` |

Not representable, and reported: an end to the repeat (after N times, or
until a date; the repeat is kept and the end is the loss), several rules on
one task, hourly or finer repeats, week-of-year and day-of-year rules, days
counted back from the end of the month other than the last, "last weekday"
style positions among several days, weeks that start on a day other than
Monday for a multi-week repeat on several days, and a calendar repeat counted
from completion. A repeat on a completed task is dropped because a finished
task does not repeat.

A plain "every N months" whose date falls on day 29, 30 or 31 is stored as the
day-of-month schedule (`m:31`, `2m:30`), and a yearly repeat on 29 February as
`y:02-29`, each with a `recurrence_month_end` warning. A plain interval rolls
from the date it last landed on, so from the 31st it would land on 28
February and then stay on the 28th for good. The day-of-month schedule uses
the last day of a shorter month and returns to the 31st afterwards.

### Dates and time zones

- A date with no time stays a date.
- A time with a zone keeps that zone. `Z` is stored as `UTC`.
- A time with no zone stays floating: it means that clock reading wherever
  it is read.
- Times are kept to the minute. A time with seconds is imported without them
  and reported as changed.
- A zone the engine does not know leaves the time floating, with a warning.
- A UTC offset such as `+02:00` is not a zone; the instant is stored in UTC
  and reported as changed.
- A time that does not exist in its zone (a daylight-saving gap) keeps the
  date and loses the time, reported.
- A date before 1900 is reported as a loss and the task is imported without
  it. Such a date in a task export is a placeholder or damage, and a repeat
  anchored on one has nothing sensible to repeat from.
- A numeric date whose day and month could be swapped (`03/04/2027`) is read
  in the configured date order with an `ambiguous_date` warning. A date with
  no year is read relative to today with a `relative_date` warning.

## Formats

### Todoist CSV (`todoist`)

The project export described in Todoist's help article
[Import or export a project as a CSV file in Todoist](https://www.todoist.com/help/articles/import-or-export-a-project-as-a-csv-file-in-todoist-YC8YvN).

| Source | Becomes |
| --- | --- |
| `task` rows, `CONTENT` | tasks and their titles |
| `section` rows | projects; tasks before the first section are filed directly |
| `INDENT` | subtasks of the task above |
| `DESCRIPTION` | notes |
| `note` rows | text in the notes of the task above (reported as changed) |
| `PRIORITY` | 1 → A, 2 → B, 3 → C, 4 or empty → none |
| `DATE` | the deadline. When the row also has a `DEADLINE`, `DATE` becomes the start date |
| `DEADLINE` | the deadline |
| `TIMEZONE` | the zone of a timed `DATE` |
| recurring `DATE` | a repeat, where exact: `every …` keeps its schedule, `every! …` and `after …` count from completion |
| `@label` in `CONTENT` | tags, removed from the title |

Lost: `AUTHOR`, `RESPONSIBLE` (a Todoist assignee is a user name, not someone
Tasks can delegate to), `DURATION`, `meta` rows and `IS_COLLAPSED` (view
settings), comments on the project itself, a repeat with no exact equivalent,
the end of a repeat, a second time of day in a repeat, and a `DATE` written
in a language other than English unless it is numeric.

Todoist exports a repeating task as its phrase ("every monday") without the
next date. Unless the text says `starting <date>`, the first occurrence on or
after today is used and flagged `recurrence_start_assumed`. Todoist does not
export completed tasks.

### iCalendar to-dos (`ics`)

`VTODO` components as specified by
[RFC 5545](https://www.rfc-editor.org/rfc/rfc5545). Reminders-compatible apps
and many others export this. Events and journals in the same file are counted
in a warning and not imported.

| Source | Becomes |
| --- | --- |
| `SUMMARY` | title |
| `DESCRIPTION` | notes |
| `DUE` | deadline: `VALUE=DATE` is a date, `TZID` keeps the zone, `Z` is UTC, a bare local time is floating |
| `DTSTART` | start date, same rules |
| `RRULE` | a repeat, where exact |
| `PRIORITY` | 1–4 → A, 5 → B, 6–9 → C, 0 or absent → none |
| `STATUS`, `COMPLETED` | `COMPLETED` → DONE on that day, `CANCELLED` → CANCELLED, anything else open |
| `RELATED-TO` (parent) | subtask of the to-do with that `UID` |
| `CATEGORIES` | tags |
| `URL` | a link when it is http or https, otherwise text in the notes |
| `UID` | the source identifier |

Lost: `VALARM` (Tasks sends no reminders), `STATUS:IN-PROCESS` (imported as
open, reported as changed), `PERCENT-COMPLETE`, `CREATED`, `LAST-MODIFIED`,
`RELATED-TO` with a relation other than parent, and any other property not
listed. `LOCATION` is kept as a `Location:` line in the notes. A parent that
is not in the file, or a parent chain that loops, leaves the to-do at the top
level with a warning.

### Generic CSV (`csv`)

Any delimited file (comma, semicolon or tab) with a header row and one task
per row. The mapping from columns to fields is explicit. Give it yourself
(`--column title="Task Name"`), or let the engine suggest it from the header
names. Either way the proposal lists every column and the field it feeds, and
the mapping is part of the token.

| Field | Suggested from headers |
| --- | --- |
| `title` (required) | title, task, task name, name, content, summary, subject, todo, item |
| `notes` | notes, note, description, details, body, comment |
| `project` | project, list, folder, section, area, category |
| `tags` | tags, tag, labels, label, contexts, context |
| `priority` | priority, importance |
| `start` | start, start date, defer, defer date, scheduled, begin |
| `due` | due, due date, deadline, date |
| `completed` | completed, done, status, completed date, completion date |
| `url` | url, link |
| `id` | id, uid, identifier |

Map a field to `-` to leave it unmapped. Priority reads high/1/p1/A/`!!!` as
A, medium/2/p2/B/`!!` as B and low/3/p3/C/`!` as C; a numeric scale is
flagged because some apps count the other way. `completed` reads yes/true/1/x
/done as DONE today, a date as DONE on that day, and an unreadable value as
open with a warning. Tags split on commas, semicolons and vertical bars.

Lost: every column that feeds no field (each is a warning, and each non-empty
cell is a per-task loss), and hierarchy. A generic CSV is flat apart from its
project column.

### Text checklists (`text`)

Markdown task lists, plain bulleted lists, one task per line, and TaskPaper
outlines.

| Source | Becomes |
| --- | --- |
| `- [ ]`, `* [ ]`, `1. [ ]`, `- `, `* ` lines | tasks |
| `- [x]` | a DONE task, closed today with a warning (the file gives no date) |
| indentation (a tab counts as four spaces) | subtasks |
| `# Heading` and a line ending with a colon | projects |
| other text indented under a task | its notes |
| a file with no bullets, headings or colon lines | one task per line (declare `--format text`) |

The parameters OmniFocus documents for its TaskPaper export
([OmniFocus TaskPaper Reference Guide](https://support.omnigroup.com/omnifocus-taskpaper-reference/))
are read from task lines: `@due` → deadline, `@defer` → start date,
`@done(date)` → DONE on that day, `@tags(a, b)` → tags, `@repeat-rule` with
`@repeat-method` or `@repeat-schedule-type` → a repeat where exact. Any other
`@word` stays in the title, because in a Markdown list it is ordinary text.

Lost: `@flagged`, `@estimate`, `@planned`, `@parallel(false)`,
`@autodone(true)`, parameters on a project line, and text that is neither a
task, a heading nor a note under a task (each such line is reported).

### Things and OmniFocus

- **Things** documents no export file. Cultured Code's
  [Exporting Your Data](https://culturedcode.com/things/support/articles/2982272/)
  describes a copy of the SQLite database, printing and AppleScript. There is
  no stable text format to read, so there is no Things importer. Copy to-dos
  as text, or produce a CSV or a `tasks-import/1` document, and import that.
- **OmniFocus** exports plain text in TaskPaper form, whose parameters are
  documented and are read by the `text` format above. Its CSV export has no
  published column specification, so it is read as generic CSV with the
  mapping shown in the preview.

## The `tasks-import/1` interchange format

A JSON document an app produces from any source. Daymark uses it to import
Apple Reminders through EventKit on the device, so it carries what EventKit
exposes for a reminder, plus subtasks, tags and checklists for sources that
have them.

The document is validated strictly. An unknown member, a wrong type or a
missing title refuses the whole document with the path of the problem
(`items[3].children[0]: title is required`).

```json
{
  "format": "tasks-import/1",
  "source": { "app": "Apple Reminders", "exported_at": "2026-12-01T10:00:00Z" },
  "items": [
    {
      "id": "reminder-0001",
      "title": "Renew the library card",
      "notes": "Bring proof of address.",
      "url": "https://example.com/library/renew",
      "list": "Errands",
      "priority": 1,
      "tags": ["town"],
      "start": { "date": "2027-01-05" },
      "due": { "date": "2027-01-12", "time": "17:00", "timezone": "Europe/London" },
      "recurrence": [{ "frequency": "monthly", "days_of_month": [-1] }],
      "alarms": [{ "offset_seconds": -900 }]
    }
  ]
}
```

### Document

| Member | Type | |
| --- | --- | --- |
| `format` | string, required | exactly `tasks-import/1` |
| `source` | object | `app` (string) and `exported_at` (RFC 3339), both optional and informational |
| `items` | array, required, not empty | the top-level items |

### Item

| Member | Type | Maps to |
| --- | --- | --- |
| `title` | string, required, not blank | title |
| `kind` | `"task"` (default) or `"project"` | a project carries only `id`, `title`, `notes`, `created_at`, `modified_at` and `children` |
| `id` | string | the source identifier. Use an id that is stable in the source, such as EventKit's `calendarItemExternalIdentifier` |
| `notes` | string | notes |
| `url` | string | a link when http or https; otherwise text in the notes |
| `links` | array of `{url, label?}` | links, same rule |
| `list` | string, top-level items only | top-level tasks naming the same list are filed under one project with that name |
| `priority` | integer 0–9 | the iCalendar and EventKit scale: 1–4 → A, 5 → B, 6–9 → C, 0 → none |
| `tags` | array of strings | tags. A leading `@` is kept as a context |
| `start` | date object | start date |
| `due` | date object | deadline |
| `completed` | boolean | DONE |
| `completed_at` | RFC 3339 timestamp or `YYYY-MM-DD` | the day it was closed. Needs `completed: true` |
| `recurrence` | array of rule objects | a repeat, where exact. More than one rule is a loss |
| `children` | array of items | subtasks, or the tasks of a project. A project cannot sit under a task |
| `checklist` | array of `{title, completed?}` | subtasks (reported as changed: Tasks has no checklists) |
| `alarms` | array of alarm objects | reported as lost: Tasks sends no reminders |
| `location` | string | a `Location:` line in the notes, reported as changed |
| `flagged` | boolean | reported as lost |
| `created_at`, `modified_at` | RFC 3339 | reported as lost |

A **date object** is `{"date": "YYYY-MM-DD", "time": "HH:MM", "timezone":
"Area/City"}`. `date` is required. `time` is optional, on a 24-hour clock.
`timezone` is optional, needs `time`, and is an IANA name. Leave `timezone`
out for a floating time, which is what EventKit date components without a
time zone mean.

A **rule object** mirrors `EKRecurrenceRule`:

| Member | Type | |
| --- | --- | --- |
| `frequency` | `daily`, `weekly`, `monthly` or `yearly`, required | |
| `interval` | integer ≥ 1, default 1 | |
| `days_of_week` | array of `{day, week?}` | `day` is a lowercase English weekday; `week` is its position in the month (1 to 5, or -1 for the last) |
| `days_of_month` | array of integers | 1 to 31, or -1 for the last day |
| `months_of_year` | array of integers 1–12 | |
| `set_positions` | array of integers | |
| `weeks_of_year`, `days_of_year` | arrays of integers | accepted, and always reported as a loss |
| `first_day_of_week` | lowercase English weekday | |
| `end` | `{"count": N}` or `{"until": "YYYY-MM-DD"}` | reported as a loss: Tasks repeats have no end |
| `from_completion` | boolean | count the interval from completion. EventKit does not expose this; other sources do |

An **alarm object** has exactly one of `offset_seconds` (relative to the due
time, negative for before), `at` (RFC 3339), or `location` (`{title,
latitude, longitude, radius}`) with an optional `proximity` of `enter` or
`leave`.

### Producing it from EventKit

| `EKReminder` | Member |
| --- | --- |
| `title`, `notes`, `url` | `title`, `notes`, `url` |
| `calendar.title` | `list` |
| `calendarItemExternalIdentifier` | `id` |
| `startDateComponents`, `dueDateComponents` | `start`, `due`. Include `time` only when the components carry an hour and minute, and `timezone` only when they carry a time zone |
| `priority` | `priority`, unchanged |
| `isCompleted`, `completionDate` | `completed`, `completed_at` |
| `recurrenceRules` | `recurrence`, one object per rule |
| `alarms` | `alarms` |
| `location` | `location` |
| `creationDate`, `lastModifiedDate` | `created_at`, `modified_at` |

EventKit does not expose a reminder's subtasks, tags or flag. An app that can
get them another way puts them in `children`, `tags` and `flagged`.
