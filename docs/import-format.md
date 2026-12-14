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

1. **Preview.** Send the file, and optionally a selection. The answer is a
   proposal: every task and project it would create, with hierarchy, state,
   dates, repeat, priority, tags, notes and links; every field it would lose
   or change, with the original value; likely duplicates; warnings; what
   applying the selection does with every item and where each lands; and a
   token. Nothing is written, and no id is minted.
2. **Apply.** Send the same file and options again, with the token and the
   selection. The engine places the file against the library again under
   the write lock. If the file, the options, the library or the day changed
   since the preview, the token no longer matches and the apply is refused
   as stale. Otherwise everything lands in one write and one journal step,
   so one Undo restores both library files byte for byte.

The engine keeps nothing between the two calls. That is why the file is sent
twice, and why a preview is safe to run as often as you like.

The file is read before the library is locked. Reading is the slow part and
needs nothing from the library, so a large file keeps no other reader or
writer waiting. Only placing it against the library, and the write, happen
under the lock.

### The token

The token covers the file's bytes, the options, the day and time zone the
dates were read in, the nesting limit and the revision of both library
files. It does not cover the selection: one proposal can be previewed with
several selections and applied with any of them.

A token is not single-use. It stops matching when something it covers
changes, and applying an import changes the library, so the same token
cannot be applied twice in a row. Undo puts both files back exactly as they
were, which is the revision the token was made for, so **after an Undo the
same token applies again**. That is intended. A person who undoes an import
may want to apply it again, and the proposal they saw is still exactly what
would be written. A client that wants a token to be used once must discard
it itself.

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

So "tasks go to the Inbox" names the section, not where every task shows. A
task with a date that is filed in the Inbox is `TODO`: it shows by its date
and is not among the unprocessed Inbox items. The proposal says which is
which, for the selection that was previewed:

- each item's `outcome.state` is the state the task has once applied, and
  `outcome.dated` is true when it is open and has a start date or a
  deadline;
- `counts.will_show_in_inbox` is how many of the tasks written (created,
  carried or filled in) end in `INBOX`, and `counts.will_show_by_date` how
  many are open and dated.

A client can use the two counts to take the person to the Inbox, to a view
by date, or to both.

### Duplicates

An item is a likely duplicate when:

- a task already in the library carries the same source identifier (see
  below), in the live file or the archive, unless that task is a container
  waiting to be filled in (see
  [Filling in a carried parent](#filling-in-a-carried-parent)); or
- the library parent it would be filed under already has a task or project
  with the same title, except that a finished task with its own source id
  is not a copy of a task an earlier import of the same format brought in
  under another id: a repeating to-do leaves one finished occurrence per day
  in a log such as Things' Logbook, and importing more of the log later
  keeps each one; or
- an earlier item in the same file has the same source id.

Titles are compared without case, with runs of spaces as one, and without
the characters that cannot be seen (see Text hygiene), so two titles a
person reads as the same are the same.

Two tasks with the same title in one file are **not** duplicates of each
other. "Call Sam" on Monday's list and again on Friday's are usually two
tasks, and each gets its own source identifier. Two *projects* with the same
name under the same parent are one project: the second joins the first, and
a project inside the second joins the project of the same name inside the
first.

`counts.duplicates` is every likely duplicate. A project that matches an
existing one is among them, because it is not created, so a file of ten
tasks can have eleven; `counts.duplicate_tasks` and
`counts.duplicate_projects` count the two kinds apart and add up to the
total, as `duplicates_in_library` and `duplicates_in_file` do.

Applying skips duplicate tasks unless the selection keeps them. A project
that matches an existing open project is never duplicated: the new tasks are
filed in the existing one. A skipped item never takes its children with it:
a new task under a parent that matched an existing task or project is filed
under that existing one.

### Choosing part of a file

A selection names the items to import by their `ref`, and may leave out
finished items (`completed: exclude`) or keep likely duplicates
(`duplicates: keep`). What happens to an item whose parent is not imported
is stated before anything is written, because a subtask that lands on its
own at the top of the Inbox is not what the file said:

- If the parent matches a task or project already in the library, the item
  is filed under that one.
- Otherwise, by default (`ancestors: carry`), the parent is **carried**: it
  is created as an open container with its title only, and so is every
  parent above it that is not imported either. A carried task has no dates,
  priority, tags, notes or repeat of its own, and is open even when the
  source had it finished, because it holds open work. It keeps its source
  identifier, marked as a container, so importing the whole file later
  finds it, files the rest under it and fills it in.
- With `ancestors: flat`, parents are not carried. The item is filed under
  the nearest parent that is imported or exists, and failing that at the
  destination. Such an item is reported as **detached**.

A preview that is given the selection says all of this per item
(`outcome`): `create`, `skip` with the reason, `carry` with the reason
the parent is not imported as itself, or `fill` (below); what the item is
filed under; whether it is detached; and the `state` the task has once the
selection is applied. That state is the open one a carried parent is created
in, whatever the item itself shows: a carried item's own state, dates,
priority, tags, notes and repeat are not written, and the CLI's outline
does not print them. The counts say how many records would be created, how
many of them are carried, how many items would be detached and how many
containers would be filled in. The apply result reports the same for what
it wrote. The same rule applies whatever kept the parent out: not selected,
finished and excluded, or a duplicate of something that cannot take new
subtasks (an archived task).

### Filling in a carried parent

A carried parent is a placeholder the import made. It has the parent's
title and nothing else of it, so an import that later includes the parent
itself does not treat it as a duplicate: it **fills it in**. The item's
`fills` names the container (`id`), the fields that would be set on it
(`sets`) and the fields that would not (`kept`), and when the item is
chosen its outcome is `fill`. Nothing is created for it. The container is
changed where it stands, in the same write and the same journal step as
everything else the import does, so one Undo puts it back byte for byte.

- **Each field is set only where the container has none.** A container is
  created with a title and nothing else, so anything else it holds now, a
  person put there. That value is kept. The file's value for the field is
  reported on the item as a loss (`kind: dropped`, with the file's value
  and a reason that names what the task holds), and the field is listed in
  `fills.kept`. Nothing is written over without saying so. Notes follow
  the same rule: notes written under the source line are kept, and the
  file's notes are reported.
- **A repeat is set only on a task with no date and no repeat of its own**,
  because a repeat is counted from the task's dates. A date is not set
  beside a date that has a lead time, which stands in for a second date.
- **The state follows the file only from `INBOX` or `TODO`**, the states a
  container is created in. A finished item closes the container on the
  file's day. A container still in `INBOX` that is given a date becomes
  `TODO`, as any Inbox item does. Any other state is one a person chose,
  and a task that was handed to someone is not closed under them: both are
  kept and reported.
- **It happens only when the item is chosen.** An item that is not
  selected, or is finished while finished items are excluded, leaves the
  container as it is, and the preview still says what choosing it would
  do. `duplicates: keep` makes no difference: the container is not a copy
  of the item, so no second task is made.
- **Once filled in, it is an imported task like any other.** Its source
  line loses the container marking, and a later import finds it as an
  ordinary duplicate.
- **A container a person closed or archived is theirs.** The item is then
  a duplicate like any other, `duplicate.container` says why it is not
  filled in (`closed`, `archived`, or `unavailable` when it or something
  above it is closed, proposed, or part of a chain or a flow), and none of
  the item's fields are written to it. A container that was deleted leaves
  nothing to find, so its item is new again, as for any deleted task.

A carried *project* is filled in the same way. A project has only a name
and notes, so the notes are what is set, and notes a person wrote on it
since are kept. A project is found by its name under the same parent, and
is filled in only from the format it was brought along from.

The fields named in `sets` and `kept` are `state`, `priority`, `tags`,
`scheduled`, `deadline`, `recurrence`, `links` and `notes`. `kept` also
names `title` when the task was renamed: the new name stays, and the
file's title is reported like any other kept value.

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

A parent that was brought along as a container carries the same line with
the marking before its full stop, and a project that was brought along,
which has no identifier of its own, carries a line that names only the
format:

```
Imported [2026-12-12] from todoist (source 88997bcc79e987ce) as a container, with its title only.
Imported [2026-12-12] from todoist as a container, with its title only.
```

The marking is what tells a container from an imported task, and it goes
when the container is filled in: a task's line becomes the plain one, with
the day it was filled in, and a project's line is removed. A plain line
reads as it always did. A line written before containers were marked is a
plain line, so a container made by a build older than this marking is an
ordinary duplicate and is not filled in. A build older than the marking
does not take a marked line for a source line and falls back to matching
by title.

A project's notes are the file's own text, first line included, so a file
could otherwise write the project line itself. When a project's notes in a
file open with exactly that line, the line is stored without its full stop
and the item reports the change.

There is no schema field for any of this. It lives in the notes so that
existing files, older binaries and the merge driver see nothing new.

### Text hygiene

A title is one line: line breaks and tabs in a source title become spaces.
Control characters are removed from titles, notes and tags, and the item
reports that as a change. An imported file is someone else's bytes, and an
escape sequence in a title would reach every terminal that lists the task.

Characters that cannot be seen are removed from titles and tags as well, and
reported the same way with the original value: the zero-width space and
other invisible characters (U+00AD, U+180E, U+200B, U+2060 to U+2064,
U+FEFF, U+FFF9 to U+FFFB) and the controls that set the direction of text
(U+061C, U+200E, U+200F, U+202A to U+202E, U+2066 to U+206F). A title
holding one can read as something it is not, and two titles that look the
same can differ by one. The two joiners (U+200C, U+200D) stay in the stored
title, because emoji sequences and several scripts are spelled with them;
they are ignored only when titles are compared. Notes keep all of these:
right-to-left prose is written with its marks.

A tag is one word, so whitespace inside a source label becomes a hyphen
(reported), and a label named `defer` is not imported because that tag means
on hold in Tasks. An imported task keeps at most 50 tags; more are reported
and not imported.

A loss or a warning quotes the original value. A value longer than 240 bytes
is cut there and ends with its full length, for example
`… (52310 bytes in all)`, so a document pasted into a cell or an attachment
written into a property does not come back whole in the report.

### Limits

Each limit refuses the whole import. Nothing is truncated.

The engine reads **UTF-8**, with or without a byte order mark. Anything else
is refused as `malformed_source`, and a source that starts with a UTF-16
byte order mark is told it is UTF-16.

A client may convert such a source before it previews, under one rule: **a
source that starts with a UTF-16 byte order mark (`FF FE` or `FE FF`) may be
converted to UTF-8, without the mark, and sent in place of the original.**
The token then binds the converted bytes, so the client must convert the
same way for the apply, which it does by converting the same file again. A
client must not guess an encoding from anything but that mark, and must
refuse text that is not whole (an odd number of bytes, or half of a
surrogate pair) instead of substituting a replacement character. The size
limit applies to the converted text. The CLI does exactly this for a file
argument and for standard input; over HTTP and stdio the source is a JSON
string, so the client has already decoded it.

| Limit | Value | Refusal reason |
| --- | --- | --- |
| Source size | 8 MiB, UTF-8 | `too_large` |
| Tasks and projects in one file | 10,000 | `too_many_items` |
| Losses and warnings in one proposal | 100,000 | `too_many_losses` |
| Nesting of tasks | the library's `max_depth` (default 4) | `too_deep` |
| Columns in a row of a delimited file | 1,000 | `malformed_source` |
| Length of a row of a delimited file, without its line ending | 1 MiB | `malformed_source` |
| Entries in one list of a JSON item (`tags`, `links`, `alarms`, `recurrence`) | 1,000 | `malformed_source` |

The limits are applied while the file is read, not after. Every format is
read one row, line, property or item at a time, and the first limit passed
ends the read there. A file far over a limit therefore costs no more memory
than one just over it: an 8 MiB file that is refused allocates between
nothing and about 50 MB in total, where reading it whole first cost between
400 MB and several gigabytes. A file with more than 100,000 values Tasks
cannot keep is not a task list (a long document with one bullet in it, for
example), which is why losses and warnings have a limit of their own.

A file that is not valid UTF-8, cannot be parsed, or is in no format the
engine can tell is refused with `malformed_source` or `unsupported_format`.
A file whose first row is too wide or too long to be a header is refused
for that limit, by name, whether its format was declared or detected.
Delimited files are read with strict quoting: a stray quote is refused with
its line, because reading past one can merge rows without a sign. A row
ends at a line feed, a carriage return and line feed, or a carriage return
alone (the three line endings a spreadsheet offers for CSV), and a line
break of any of the three inside a quoted cell is a line break of the cell.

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
| several dates in the year: several months, or one yearly rule per date with the same interval | `y:02-01,03-01,04-01` |

Not representable, and reported: an end to the repeat (after N times, or
until a date; the repeat is kept and the end is the loss), several rules on
one task other than yearly rules that merge as above, the last day of a month
in a yearly rule, hourly or finer repeats, week-of-year and day-of-year rules, days
counted back from the end of the month other than the last, "last weekday"
style positions among several days, weeks that start on a day other than
Monday for a multi-week repeat on several days, and a calendar repeat counted
from completion. A repeat on a completed task is dropped because a finished
task does not repeat.

A plain "every N months" whose date falls on day 29, 30 or 31 is stored as the
day-of-month schedule (`m:31`, `2m:30`), and a yearly repeat on 29 February as
`y:02-29`. A plain interval rolls from the date it last landed on, so from
the 31st it would land on 28 February and then stay on the 28th for good.
The day-of-month schedule uses the last day of a shorter month and returns
to the 31st afterwards.

**Months without the day.** Tasks moves a repeat on day 29, 30 or 31 to the
last day of a month that is shorter, and a repeat on 29 February to 28
February in other years. iCalendar does not: RFC 5545 skips a month or a
year that has no such day. For a rule read from iCalendar (`RRULE`, and
`@repeat-rule` in a text file) that is a different series of dates, so the
item reports the repeat as a **changed** value, quoting the rule: the task
comes up in the shorter months here and did not there. For Todoist and the
interchange format the file does not say what the source does, and the
report says what Tasks does and that the rest is open.

**The date a repeat is counted from.** When a task has both a start date and
a deadline, Tasks rolls the deadline and moves the start date with it.
iCalendar counts a repeat from `DTSTART` and moves `DUE` with it; Todoist
repeats its `DATE`; OmniFocus says which with `@repeat-anchor-date`. For a
plain interval of days or weeks both give the same dates and nothing is
reported. Where they differ (a rule on named weekdays, on a day of the
month, or a monthly or yearly interval), the item reports a **changed**
value under `<field> anchor` with both dates and both series, for example
`DTSTART 2027-01-04 and deadline 2027-01-06: deadlines 2027-01-13,
2027-01-20, 2027-01-27 counted from DTSTART, 2027-01-11, 2027-01-18,
2027-01-25 in Tasks`. The interchange format counts from `due`, as Tasks
does.

**Repeats counted from completion.** Such a repeat has no dates of its own.
The three dates a preview shows are a projection, and the proposal says what
they assume (`recurrence.from_completion` and `recurrence.next_assumption`):
that the task is completed on the day each one comes due, the first of them
today. Completing it earlier or later moves every date after it.

### What is lost, counted

The proposal counts every loss by field (`losses`). Under each field it
lists **every distinct reason** the field was lost for, each with its own
count and an example, in the order the file gave them. A `DATE` column can
be lost for one row because it is written in German and for another because
the repeat has no equivalent; both are stated, not only the first.

### Codes

Every loss and every warning has a `code`. The code names the reason and
does not change; the `reason` or `message` beside it says the same thing in
a sentence, with the particulars of the item. The sentences are about the
file and what the import does with it. They name no application and promise
nothing about the one that shows them, so a client can print them as they
are, or map each code to a sentence of its own. A client that meets a code
it does not know must still show the sentence.

Loss codes (`losses[].code`, and each reason in the summary):

| Code | Kind | What it means |
| --- | --- | --- |
| `alarm` | dropped | An alarm or reminder time. Alarms are not imported. |
| `assignee` | dropped | The person a task was assigned to. |
| `author` | dropped | Who created the task. |
| `auto_complete` | dropped | A setting that completes a task when its subtasks are done. |
| `checklist` | dropped | Entries past the checklist's 500-item limit. |
| `comment` | changed | A comment on a task. It is kept as text in the notes. |
| `completion_date` | changed | A completion date that could not be read or stored. The task is closed on the day of the import. |
| `container_line` | changed | A project's notes opened with the line that marks a carried project. Its full stop was removed. |
| `control_characters` | changed | Control characters were removed from a title or from notes. |
| `created_date` | dropped | When the task was first created. |
| `date_language` | dropped | A date written in a language other than English. |
| `date_out_of_range` | dropped | A date that cannot be stored, or one before 1900. |
| `date_unreadable` | dropped | A value that could not be read as a date. |
| `duration` | dropped | A duration or estimate. |
| `flag` | dropped | A flag. |
| `hidden_characters` | changed | Characters that cannot be seen were removed from a title. |
| `kept_on_task` | dropped | A value of the file that was not applied to a carried parent being filled in, because the task was given its own since. |
| `link_as_text` | changed | An address that is not http or https. It is kept in the notes as text. |
| `location` | changed | A location. It is kept as a line in the notes. |
| `loose_text` | dropped | Text in a checklist file that is not a task, a heading or a note under a task. |
| `modified_date` | dropped | When the task was last changed in the source. |
| `orphan_comment` | dropped | A comment on the project itself, with no task to attach to. |
| `planned_date` | dropped | A third, planned date beside the start date and the deadline. |
| `priority_unreadable` | dropped | A priority outside the source's own scale, or not a priority. |
| `project_field` | dropped | A date, status or setting on a project, which is imported as a heading. |
| `relation` | dropped | A relation between tasks other than parent and child. |
| `repeat_anchor` | changed | A repeat the source counts from the start date. It is counted from the deadline, which gives other dates. |
| `repeat_end` | dropped | The end of a repeat (a count or an end date). The repeat is kept without it. |
| `repeat_ended` | dropped | A repeat that had already ended. The task is imported once. |
| `repeat_multiple` | dropped | Several repeat rules on one task. |
| `repeat_on_finished` | dropped | A repeat on a finished task. |
| `repeat_out_of_range` | dropped | A repeat whose next date cannot be reached. |
| `repeat_short_month` | changed | A repeat on the 29th to 31st or on 29 February, which lands on the last day of a shorter month. |
| `repeat_unreadable` | dropped | A repeat rule that could not be read. |
| `repeat_unsupported` | dropped | A repeat with no exact equivalent. |
| `repeat_without_date` | dropped | A repeat on a task with no date to repeat from. |
| `repeat_without_rule` | dropped | A repeat setting with no repeat rule to apply to. |
| `repeated_property` | dropped | A second value for a property that holds one. |
| `reserved_tag` | dropped | The tag `defer`, which would put the task on hold. |
| `seconds` | changed | The seconds of a time. Times are kept to the minute. |
| `sequential` | dropped | A setting that subtasks must be done in order. |
| `status` | changed | An in-progress status. The task is imported as open. |
| `status_unknown` | dropped | A status that is not a known one. The task is imported as open. |
| `tag_changed` | changed | A tag that was rewritten as one word. |
| `time_unreadable` | dropped or changed | A time of day that could not be read or stored. The date is kept without it. |
| `too_many_links` | changed | A link past the fifty a task holds. It is kept in the notes as text. |
| `too_many_tags` | dropped | A tag past the fifty a task keeps. |
| `unknown_row` | dropped | A row of a kind the format does not define. |
| `unmapped_column` | dropped | A value in a column that feeds no import field. |
| `unsupported_property` | dropped | A property of the source with no counterpart. |
| `utc_offset` | changed | A time with a UTC offset and no zone. The same instant is stored in UTC. |
| `view_setting` | dropped | How a project was displayed in the source. |

Warning codes (`warnings[].code`):

| Code | On | What it means |
| --- | --- | --- |
| `ambiguous_date` | item | A numeric date whose day and month could be swapped, read in the configured order. |
| `relative_date` | item | A date with no year, read relative to today. |
| `unknown_column` | file | A column that feeds no import field. |
| `recurrence_start_assumed` | item | A repeat whose next date the source does not give. The first date is worked out from today. |
| `timezone_assumed` | item | A time pinned to a zone the file gives for the whole account, not for the task. |
| `unknown_timezone` | item | A zone name that is not a known zone. The time is kept without one. |
| `completion_date_unknown` | item | A finished task with no completion date. It is closed on the day of the import. |
| `untitled` | item | The source gave no title, and the item is imported as "Untitled" with everything else it has. |
| `empty_item_skipped` | file | Items of a `tasks-import/1` document that have nothing in them and are not imported. One warning for the file: `value` is how many, the sentence names the first five by path, and `counts.untitled_skipped` is the same number. |
| `structure` | item or file | The file's structure was read under an assumption: a skipped indent level, a missing or looping parent, a project under a task, a line or row that is not imported. |
| `skipped_components` | file | Components of an iCalendar file that are not to-dos. |
| `priority_scale_assumed` | file | Numeric priorities were read with 1 as the highest. |
| `unreadable_value` | item | A value that could not be read and was left at its default. |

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
  anchored on one has nothing sensible to repeat from. A completion date
  before 1900 is reported as changed, and the task is closed on the day of
  the import.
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
| `TIMEZONE` | the zone of a timed `DATE`, as an assumption (see below) |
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

`TIMEZONE` is the zone of the Todoist account that made the export. Todoist
exports no zone per task, so a task set to a floating time, or made while
travelling, is not told apart. Every timed date is pinned to that zone,
which is right for most tasks, and it is stated as an assumption and never
as a fact: each task whose time was pinned carries a `timezone_assumed`
warning naming the zone, and the proposal's mapping notes say once that the
zone is the account's, with its name. A date with no time, and a file with
no `TIMEZONE`, assume nothing.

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

Lost: `VALARM` (alarms are not imported), `STATUS:IN-PROCESS` (imported as
open, reported as changed), `PERCENT-COMPLETE`, `CREATED`, `LAST-MODIFIED`,
`RELATED-TO` with a relation other than parent, and any other property not
listed. `LOCATION` is kept as a `Location:` line in the notes. A parent that
is not in the file, or a parent chain that loops, leaves the to-do at the top
level with a warning.

A date-time is exactly `YYYYMMDDTHHMMSS` with an optional `Z`; anything else
is reported as a date Tasks cannot read, not imported in part. A to-do holds
one `UID`, `SUMMARY`, `DUE`, `DTSTART`, `PRIORITY`, `STATUS` and `COMPLETED`:
the first is kept and a later one is reported. A to-do opened inside another
is refused. Components that are not to-dos are counted by kind for the first
twenty kinds and together after that.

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
`@repeat-method` or `@repeat-schedule-type` → a repeat where exact, and
`@repeat-anchor-date(dateToStart)` → the repeat is counted from the defer
date in OmniFocus (reported where that differs from Tasks, which counts from
the deadline). Any other `@word` stays in the title, because in a Markdown
list it is ordinary text. A line with more than 200 `@` signs is not read
for parameters at all; the whole line is its title, with a warning.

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

The document is validated strictly. An unknown member, a member named
twice, a member in another letter case or a wrong type refuses the whole
document with the path of the problem
(`items[3].children[0]: kind must be "task" or "project"`).

An item with no title is not such a fault, because the stores these
documents are made from allow one: EventKit has reminders whose title is
empty. An item whose `title` is missing or blank is imported as
**"Untitled"**, as in every other format, with the `untitled` warning on the
item, and it keeps its notes, its dates, its checklist and its children.

Only an item with **nothing in it** is left out: no title, notes, `url`,
`links`, `priority` above 0, `flagged`, `tags`, `start`, `due`, `location`,
`recurrence`, `alarms`, and no checklist entry or child that is itself
imported. The members that describe an item without being part of a task
(`id`, `kind`, `list`, `completed`, `completed_at`, `created_at`,
`modified_at`) do not keep it, because an exporter stamps them on a blank
line as on any other. A checklist entry with a blank `title` is empty in the
same sense. Nothing is lost with such an item, so the file reports them once:
one warning among the proposal's `warnings` with the code
`empty_item_skipped`, the number of them as its `value` and a sentence that
names the first five by path (`2 items have nothing in them and are not
imported: items[3], items[7].checklist[0]`). `counts.untitled_skipped` is
that number. An empty item is still read and judged, so a document that is
wrong is refused on one as on any other, and a document in which every item
is empty is refused. The document is read one item
at a time and never decoded whole, so it may be as large as an import
allows; one list of an item (`tags`, `links`, `alarms`, `recurrence`) holds
at most 1,000 entries and one rule object at most 4,096 bytes.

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
| `title` | string | title. An item whose title is missing or blank is imported as "Untitled" and says so (`untitled`); one with nothing else in it either is left out (`empty_item_skipped`) |
| `kind` | `"task"` (default), `"project"`, `"heading"` or `"area"` | a project carries only `id`, `title`, `notes`, `created_at`, `modified_at`, `children` and the closing members `completed`, `cancelled` and `completed_at`; a heading carries the same, belongs inside a project, and becomes a section there holding its children; an area carries the same, is top-level only, and becomes an area (a top-level section) or joins the one of that name, with its tasks in it and any project in it as a **project inside the area** (a section marked `"role":"project"`). A `kind: "project"` is marked wherever it lands where a project lives (inside an area, or under the Projects heading); a project inside a project is refused. With `--into`, a file with an area is refused (an area belongs at the top level), and a file with a project is refused unless the destination is an area or the Projects heading: an explicit kind is kept or refused, never changed. Projects and areas share one title namespace: a project or area of the file joins the open one of that name wherever it now lives, a file that would create two of one name is refused naming both, and a finished namesake is not reused (a fresh one is created beside it). An item with no `kind` is a task, children or not |
| `id` | string | the source identifier. Use an id that is stable in the source, such as EventKit's `calendarItemExternalIdentifier` |
| `notes` | string | notes |
| `url` | string | a link when http or https; otherwise text in the notes |
| `links` | array of `{url, label?}` | links, same rule |
| `list` | string, top-level items only | top-level tasks naming the same list are filed under one project with that name |
| `priority` | integer 0–9 | the iCalendar and EventKit scale: 1–4 → A, 5 → B, 6–9 → C, 0 → none |
| `tags` | array of strings | tags. A leading `@` is kept as a context |
| `start` | date object | start date |
| `due` | date object | deadline |
| `completed` | boolean | DONE. On a project, the project is finished: its section is stamped DONE on `completed_at`'s day, as `project complete` does, and its tasks keep their own states |
| `completed_at` | RFC 3339 timestamp or `YYYY-MM-DD` | the day it was closed. Needs `completed` or `cancelled` |
| `cancelled` | boolean | CANCELLED, on `completed_at`'s day; on a project, the section is stamped CANCELLED as `project drop` does. Not with `completed`; not on a heading or an area |
| `unfiled` | boolean | a top-level task filed at the library root as TODO instead of Inbox, as Things' Anytime or Someday to-dos with no area. Not with `list` |
| `someday` | boolean | On Hold (the `defer` marker) for an open task, as Things' Someday. Not with `completed` or `cancelled`; not on a project |
| `recurrence` | array of rule objects | a repeat, where exact, counted from `due` when the item has one and from `start` otherwise, unless `recur_anchor` selects the start. More than one rule is a loss |
| `recur_anchor` | `"scheduled"` | count the repeat from `start` when present, keeping the deadline offset; requires `recurrence`. Omit for the default deadline anchor |
| `children` | array of items | subtasks, or the tasks of a project. A project cannot sit under a task |
| `checklist` | array of `{title, completed?, cancelled?, note?}` entries and `{heading}` headings | the task's own checklist ([ADR 0018](adr/0018-structured-checklists.md)): `completed` becomes `done`, a heading groups the entries after it |
| `alarms` | array of alarm objects | reported as lost (`alarm`): alarms are not imported |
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
| `title`, `notes`, `url` | `title`, `notes`, `url`. A reminder with an empty title may be sent as it is: it is imported as "Untitled", and one with nothing else in it either is left out and counted |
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
