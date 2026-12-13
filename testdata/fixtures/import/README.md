# Import fixtures

Synthetic source files for the bulk importer (`internal/importer`). Every
file here was written by hand from the public documentation of the format it
represents. None is an export of a real account, and the names, addresses and
identifiers in them are invented.

| File | Format | Written from |
| --- | --- | --- |
| `todoist-project.csv` | Todoist project CSV | Todoist Help, "Import or export a project as a CSV file in Todoist": <https://www.todoist.com/help/articles/import-or-export-a-project-as-a-csv-file-in-todoist-YC8YvN> |
| `reminders.json` | `tasks-import/1` interchange | This repository's own specification, [`docs/import-format.md`](../../../docs/import-format.md). The fields mirror what Apple's EventKit exposes for a reminder: <https://developer.apple.com/documentation/eventkit/ekreminder>, <https://developer.apple.com/documentation/eventkit/ekrecurrencerule>, <https://developer.apple.com/documentation/eventkit/ekalarm> |
| `untitled.json` | `tasks-import/1` interchange | The same specification. Reminders with no title, which EventKit allows: one with a due date, one with children, one with only notes, and one with nothing in it at all. |
| `todos.ics` | iCalendar to-dos | RFC 5545, section 3.6.2 (VTODO) and section 3.8 (properties): <https://www.rfc-editor.org/rfc/rfc5545> |
| `generic.csv` | CSV with a header row | No vendor format. Quoting follows RFC 4180: <https://www.rfc-editor.org/rfc/rfc4180> |
| `checklist.md` | Markdown task list | GitHub Flavored Markdown, task list items: <https://github.github.com/gfm/#task-list-items-extension-> |
| `outline.taskpaper` | TaskPaper outline with OmniFocus parameters | The Omni Group, "OmniFocus TaskPaper Reference Guide": <https://support.omnigroup.com/omnifocus-taskpaper-reference/> |
| `plain.txt` | One task per line | No vendor format. |

Each fixture deliberately contains values Tasks cannot hold (a duration, an
assignee, an alarm, a repeat with no equivalent, an unknown time zone, a date
in another language) so the tests can assert that every one of them is
reported with its original value instead of being dropped.

Things has no documented export file to write a fixture from. Cultured Code
documents a SQLite database copy, printing and AppleScript as the ways to get
data out (<https://culturedcode.com/things/support/articles/2982272/>), so
Things users import through a text checklist or CSV.
