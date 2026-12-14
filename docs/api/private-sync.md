# Private library reconciliation

The command line host uses `tasks-api --stdio`. The embedded host sends the
same frame to `DaymarkRequest`. These two operations are intentionally absent
from HTTP. They access only the live and archive files of the configured
library. Neither operation accepts a path or server address.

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

## Host responsibilities

The engine neither encrypts nor transports data. Treat task contents as
private. Authenticate and decrypt remote data before passing it to the
engine. A revision detects byte changes and cannot authenticate a peer.
Never log raw frames. Encrypt the resulting pair before publishing, use a
conditional remote write and advance the common base only after the remote
version is confirmed. On a concurrent remote write, retrieve the new
version and reconcile it. Keep encryption keys separate from the pair.
