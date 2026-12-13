# Tasks API over private pipes

A desktop host can start `tasks-api --stdio` as a child. It uses the same
configuration and [v1 routes](openapi.yaml) as the local HTTP server, opens
no socket and stops on stdin EOF. A missing task set configuration fails at
startup with status 1 and a diagnostic on stderr. Keep stderr separate from
the protocol.

Send one UTF-8 JSON object per line on stdin and read one line on stdout
before sending the next. Each response carries the HTTP status and the full
JSON response in `body`. For example, a health check can run from a shell.

```sh
printf '%s\n' '{"method":"GET","path":"/healthz"}' | tasks-api --stdio
# {"status":200,"body":{"status":"ok"}}
```

## Identify a library

Before opening the pipes, a desktop host can run `tasks-api --paths-json`.
This local command exits after resolving configuration. It opens no task
files and starts no listener. A configured pair returns `configured: true`,
`partial: false`, and absolute `file` and `archive` paths. Pass those back as
`TASKS_FILE` and `TASKS_ARCHIVE` to keep the same library throughout a session.
Without a complete configuration the paths are omitted. `partial: true`
means the host should ask the owner to finish configuring the pair before use.
Path discovery is never exposed to network clients.

## Read and write

- Supply an uppercase HTTP `method` and root-relative `path`, including any
  percent-encoded query string. Send a JSON object in `body` for mutations
  that take one. Omit it entirely for operations that accept no body.
- When present, `etag` is the opaque token without HTTP quotes. Pass a task's
  revision back as `if_match` for a guarded write. On status 412, keep the
  draft and compare it with `body.error.details.current` before trying again.
  The wildcard `*` has the same limits as on HTTP.
- For a move, keep the task revision in `if_match`. To guard the displayed
  order, copy `body.meta.store_revision` from that snapshot into
  `body.placement.store_revision`. Any change to the live or archive bytes
  then returns 412, even with the same task revision. Reload the destination
  before retrying. Use `"parent_id":"root"` inside `placement` for unfiled
  tasks. A null or omitted `before_id` appends at the end of that destination.
- Project creation, rename, complete, drop, reopen and archive accept an
  optional `if_match` containing the bare `body.meta.store_revision` from
  the read the user reviewed. The helper checks both files under its write
  lock. On 412 (`stale_revision`), reload and confirm the action again.
  The `etag` from `GET /api/v1/meta` includes a build digest and will fail
  this check. Omit the field for an unguarded action. An explicit empty
  or null token is rejected with 422.
- Bodyless statuses such as 204 and 304 carry `"body":null`. API errors retain
  `body.error`. Framing errors return 400 or 413 with request ID `stdio`.
  The request line limit is 1 MiB including the newline. The API still limits
  mutation bodies to 64 KiB. Response lines can be substantially larger.
- If the pipe breaks during a mutation, reload the current data before
  deciding whether to retry. The transaction may have committed.

Example frames, with the task ID and revision supplied by an earlier read.

```jsonl
{"method":"GET","path":"/api/v1/views/outline?include_closed=true"}
{"method":"PATCH","path":"/api/v1/tasks/00000001","if_match":"<revision>","body":{"placement":{"parent_id":"root","before_id":null,"store_revision":"<store_revision>"}}}
```

## Private sync

The [export and merge frames](private-sync.md) use a separate `sync` verb
and a 32 MiB limit. The helper handles them directly before HTTP dispatch.

## Refresh

Streaming `/api/v1/events` is available only over HTTP. On the pipe, request
`GET /api/v1/meta` and pass its last `etag` as `if_none_match` on later polls.
A 304 means the backing files and server description are unchanged. Refresh
date-sensitive views when time advances even if the files stay the same.
The API description still identifies the underlying handler as `loopback`.

## Private WebAssembly host

Build the same entry point for WASI Preview 1 with embedded time zones.

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -tags timetzdata -o tasks.wasm ./cmd/tasks-api
```

Run with `--stdio`, an explicit `TASKS_DIR`, `HOME`, `XDG_STATE_HOME` and
`TASKS_TIMEZONE`. Mount only that library. The host must implement two
additional synchronous imports. The module cannot start without them.

| Import | Contract |
| --- | --- |
| `tasks.lock(fd: i32, mode: i32) -> i32` | Acquire the sidecar descriptor for shared reading (1) or exclusive writing (2). Return 1 on success. Any other result refuses the operation immediately. |
| `tasks.unlock(fd: i32)` | Release that descriptor. Abort the run if the host cannot release it safely. |

For an isolated in-memory mount, start an exclusive storage transaction
**before** loading the library. Keep it across the engine call. Track locks
on this private copy, run one frame, then commit the live file, archive
and local journal together only after a successful response and clean exit.
Discard the mount on failure. Report success only after storage commits.
A per-instance flag alone cannot protect a library shared by multiple tabs.
Do not use this private-copy strategy for a directory other processes can
write directly. Native builds keep the existing kernel locks and timeout.

To check lock refusal, a successful edit and a stale retry against a temporary
fixture, run `node scripts/test-wasi.mjs tasks.wasm` with Node 22 or newer.
