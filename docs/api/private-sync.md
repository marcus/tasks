# Private library reconciliation

The command line host uses `tasks-api --stdio`. The embedded host sends the
same frame to `DaymarkRequest`. The web worker runs the same command built for
WASI. These operations are intentionally absent from HTTP and from the `tasks`
command. They access only the live and archive files of the configured
library and, for a rejoin, its recovery record in the local journal. No
operation accepts a path or server address.

## Export

```json
{"sync":"export"}
```

After linking, send `{"sync":"export","body":{"base":<pair>}}` with the
last acknowledged pair on every export, including when a remote cache check
returns 304. The bare form above is for the initial link. The base lets the
helper refuse to publish a missing archive.

Success returns status 200 with `body.data` containing a pair. Its fields
are `live` and `archive`, the complete UTF-8 file contents, and `revision`,
an opaque token for those exact bytes. All three keys are required. Use
explicit JSON null for an absent archive. Preserve line endings. Local
paths, configuration, agent memory and journal files stay on the device.

## Merge and apply

Send a frame shaped like the following example, replacing the example
values with the exact exported pair and revision.

```json
{
  "sync": "merge",
  "if_match": "<current local revision>",
  "body": {
    "base": null,
    "remote": {
      "live": "<JSONL text>",
      "archive": null,
      "revision": "<remote revision>"
    }
  }
}
```

`base` is the last pair both sides acknowledged. Only a first link uses
explicit null. The helper checks the local revision under its exclusive
lock. It validates the supplied pairs, reconciles by record ID and field,
checks both trees and keeps the old and new pairs in a protected journal
checkpoint. A transfer between files writes and verifies the destination
first. Ordinary edits after sync can be undone and redone. Undo stops at
the checkpoint, so a received library cannot become a mass deletion.

A missing archive or missing archive record on either side blocks the
operation unless the affected records are verifiably back in the live
file with the same IDs and types. This allows undoing a local archive
sweep. Checks run before fast-forward and no-change paths.

Independent additions to one list keep their IDs. Common anchors keep
their relative order. A plain new Inbox or Projects heading may adopt the
existing heading ID, including changes to child references. The helper
refuses conflicting field edits, edit versus delete, contradictory order,
duplicate IDs, or simultaneous cross-file moves in opposite directions. A
task's `ranks` are the exception ([ADR 0019](../adr/0019-list-order.md)): a
view reordered on both sides takes the newer side's rank, and a reorder alone
is not an edit that keeps a task the other side deleted or archived.
These refusals leave the local files alone. The ordinary Git driver keeps
its own conflict policy.

On success, `body.data` contains the resulting pair. `body.meta.store_revision`
matches its revision. `body.meta.changed` describes the local write only.
The remote side may still need updating after a local no-op.

| Status | Host action |
| --- | --- |
| 409 `sync_conflict` | Keep both versions for review. Do not overwrite either side. |
| 409 `archive_missing` | Recover missing archive data before retrying. |
| 409 `sync_detached` | A legacy client undid a sync. Redo it if still available. If the histories diverged, preserve both copies for manual recovery. |
| 412 | Read the local library again and re-evaluate the merge. |
| 422 | Reject incomplete or invalid pairs and mismatched revisions. |
| 428 | Supply the local revision using `if_match`. |
| 503 | Check the library and local storage before retrying. |

Private sync frames are limited to 32 MiB including framing. Ordinary API
limits still apply to all other requests.

## Reviewed rejoin after Disconnect

Libraries that share history but no acknowledged base (a device that
disconnected, a forgotten browser, a restored backup) cannot use the merge
above: a shared ID with different content looks like two additions of one
ID, so `merge` with a null base answers `sync_conflict`. That request is
unchanged. A host offers a reviewed rejoin instead. The engine classifies
every ID, the person picks a whole version of each differing record, and the
engine builds the union directly. Four frames serve it. Like export and merge
they are absent from HTTP.

### Review

```json
{"sync":"review","body":{"remote":<pair>,"choices":{"<id>":"library"},"prefer":"device","detail":["<id>"]}}
```

Read-only under the shared lock, with no precondition. `remote` is required;
`choices`, `prefer` (`library` or `device`) and `detail` are optional. Status
200 returns `body.data`:

| Member | Meaning |
| --- | --- |
| `counts` | `identical`, `differs`, `device_only` (added to the library), `library_only` (added here), `blocked`. |
| `differs[]` | `id`, `kind` (`task` or `section`), `library` and `device` (each `title`, `project`, `source` `live` or `archive`, `updated`), `fields`, `suggested`, `choice`. |
| `blocked[]` | `id`, `reason` (`kind` for a task on one side and a section on the other, `starter_heading` for Inbox or Projects headings that cannot be combined), `message`. |
| `plan` | `ok`, `problems[]` (`id`, `reason`, `message`), `combined`, `will_upload`, `changes_device`, `target_revision`. |
| `token` | Digest of the local revision, the remote revision and the resolved choice for every differing ID. |
| `detail` | Only for IDs listed in `detail`: both values of each differing field, keyed by field. |

`fields` lists record keys that differ, with `source` first when the record is
live on one side and archived on the other. `updated` and `ranks` (manual
order) alone are never a difference, and a checklist compares in canonical
form. Equal records take the library's copy, including its `ranks`.
`project` is the nearest project around the record, or the nearest section
when it is in no project. `suggested` is the side with the newer `updated`
stamp, the library on a tie. `choice` is the explicit choice, else `prefer`,
else `suggested`.

`plan.ok` is true only when the resolved choices form a library that commits.
Problem reasons are `cycle` (a record would sit under itself),
`parent_archived` (an active record under an archived parent),
`parent_live` (an archived record under an active parent),
`parent_missing`, `parent_unplaced` (an ancestor cannot be placed),
`placement` (a project outside an area or Projects), `title` (two projects or
areas share a title), `invalid` (a record check, with its message) and
`install` (the moves cannot be installed safely). The section model is judged
against both real libraries with no inherited exemption. Send a new review
after every choice change and enable the commit action only while `plan.ok`
holds.

Within each parent, shared records follow the library's order, and records
only this device has follow their nearest preceding shared sibling in this
device's order, or lead the parent when none precedes them. The archive file
follows the same rule. Records deleted on either side while disconnected come
back, as on first link.

### Join

```json
{"sync":"join","if_match":"<local revision>","body":{"remote":<pair>,"choices":{...},"prefer":"library","token":"<review token>"}}
```

Exclusive lock. `token` is required. The engine recomputes the plan and
refuses, leaving both files untouched:

| Status | Code | Meaning |
| --- | --- | --- |
| 412 | `stale_revision` | The local library changed since `if_match`. |
| 422 | `validation_failed` | A choice names an ID that does not differ, or a side other than `library` or `device`; or the body is malformed. |
| 409 | `sync_conflict` | A differing ID has neither a choice nor `prefer`. `error.details.differs` lists them all. |
| 409 | `review_stale` | The libraries or the resolved choices differ from the review that issued `token`. |
| 409 | `rejoin_blocked` | Blocked IDs or plan problems. `error.details` has `blocked` and `problems`. |

A join does not fall back to `suggested`: send the choice shown for every
row, or `prefer`. Before replacing any file the engine writes a recovery
record (below). When the result moves records both ways between the live
file and the archive it installs in two steps: first archive-to-live moves
with live-to-archive moves withheld (those records stay live), then the
result. Each step is a valid library and a protected `sync library`
checkpoint, so ordinary undo cannot cross it and the legacy-undo guard is
not tripped. An interruption between the steps leaves a valid library;
keep the link's pending marker so the device reads as interrupted, and
review again.

Status 200 returns the resulting pair as `body.data`, like `merge`.
`body.meta` carries `store_revision`, `changed` (false when this device keeps
its library as it is) and `rejoin`, the recovery record ID. A join that leaves
this device unchanged still records a protected checkpoint, so ordinary undo
cannot reach past it. The intermediate library of a two-step install passes
the same section-model check as the result. Upload the pair
when its revision differs from the library's.

### Recovery record and Undo

```json
{"sync":"recovery"}
{"sync":"restore","if_match":"<joined revision>","body":{"rejoin":"<record id>"}}
```

The journal directory keeps `rejoin.json` for the latest rejoin only. It
references three journal blobs: this device's library before the join, the
library as downloaded and the result, plus the IDs settled for each side. It
is written even when this device's library does not change, because the
library's losing versions are in it. Journal pruning keeps those blobs while
the record names them. Nothing in it leaves the device.

`recovery` (shared lock, no body) returns `body.data` with `id`, `created`,
`local_revision`, `library_revision`, `target_revision`, `device_chosen`,
`library_chosen`, `restored` and `undo_available`, or `null` when there is no
record. `undo_available` holds while the local revision equals
`target_revision` and the record has not been restored, so it survives
restarts.

`restore` is Undo for this device only. It requires `if_match` equal to the
record's `target_revision`, installs the pre-join library (in two steps when
needed, each a protected checkpoint) and marks the record restored. A local
edit since the join answers 412 `stale_revision`; an unknown or replaced
record answers 404 `rejoin_missing`. The library keeps what the join sent.
Write the link's pending marker before `restore` and disconnect after it.
Success returns the restored pair with `meta.rejoin`.

## Host responsibilities

The engine neither encrypts nor transports data. Treat task contents as
private. Authenticate and decrypt remote data before passing it to the
engine. A revision detects byte changes and cannot authenticate a peer.
Never log raw frames. Encrypt the resulting pair before publishing, use a
conditional remote write and advance the common base only after the remote
version is confirmed. On a concurrent remote write, retrieve the new
version and reconcile it. Keep encryption keys separate from the pair.
