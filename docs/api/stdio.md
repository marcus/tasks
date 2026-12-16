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
- For one coherent refresh, send
  `{"method":"GET","path":"/api/v1/snapshot?closed=today&include=history,capabilities"}`.
  A 200 response adds `body.data.history` (the `/history` data object) and
  `body.data.capabilities` (the `/meta` flags). The history revision equals
  `body.meta.store_revision`. Engines that reject `include` with 422 can use
  separate snapshot, history and meta requests. Retry if the revisions differ.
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
- A batch of proposal decisions (`POST /api/v1/proposals/decisions`) takes
  no `if_match`. A frame carries one token and a batch has one revision per
  proposal, so copy each task's `revision` into `body.items`. A frame that
  sends `if_match` as well is refused with 422. The whole batch is one write
  and one undo step. On 404, 409, 412 or 422 nothing was written. A refused
  decision carries `body.error.details.ids`, naming every task at fault, and
  `details.items`, giving the reason for each. Both lists are empty when no
  one task accounts for the refusal; `body.error.message` then carries the
  reason. A malformed body is a 422 with `details.fields` instead, where a
  bad item is named by its place in the list (`items[2].revision`).
- Bodyless statuses such as 204 and 304 carry `"body":null`. API errors retain
  `body.error`. Framing errors return 400 or 413 with request ID `stdio`.
  The request line limit is 1 MiB including the newline. The API still limits
  mutation bodies to 64 KiB. The two import routes are the exception: their
  line may be as long as a sync frame (32 MiB) and their body up to 16 MiB,
  because they carry a whole source file. Response lines can be
  substantially larger.
- If the pipe breaks during a mutation, reload the current data before
  deciding whether to retry. The transaction may have committed.

Example frames, with the task ID and revision supplied by an earlier read.

```jsonl
{"method":"GET","path":"/api/v1/views/outline?include_closed=true"}
{"method":"PATCH","path":"/api/v1/tasks/00000001","if_match":"<revision>","body":{"placement":{"parent_id":"root","before_id":null,"store_revision":"<store_revision>"}}}
{"method":"POST","path":"/api/v1/proposals/decisions","body":{"action":"approve","items":[{"id":"00000002","revision":"<revision>"},{"id":"00000003","revision":"<revision>"}]}}
```

## Import from another app

A host imports a task file with the same two routes as HTTP. Read the file
yourself and send its text; the engine opens no file. Preview first, show the
person the proposal, then apply with the token it carried and the same
`source` and options.

```jsonl
{"method":"POST","path":"/api/v1/imports/preview","body":{"source":"- [ ] Post the parcel\n","format":"text"}}
{"method":"POST","path":"/api/v1/imports/preview","body":{"source":"- [ ] Post the parcel\n","format":"text","select":{"refs":["1"],"ancestors":"carry"}}}
{"method":"POST","path":"/api/v1/imports","body":{"source":"- [ ] Post the parcel\n","format":"text","token":"<data.token>","select":{"refs":["1"],"duplicates":"skip","completed":"include","ancestors":"carry"}}}
```

- A preview writes nothing, so a private-copy host can discard the mount
  afterwards. An apply is one write and one journal entry; commit it like
  any other mutation. `body.meta.changed` is false when there was nothing to
  create or fill in, and no journal entry exists then.
- When the person chooses part of the file, preview again with that
  `select` before applying. Each item's `outcome` then says what the apply
  does with it and where it lands: a chosen subtask brings its unchosen
  parents along as open containers (`action: carry`), or with `ancestors:
  flat` lands away from them (`detached: true`). Show that before writing.
  The token is the same for any selection.
- A carried parent is written with its title only, in the state
  `outcome.state` gives. Do not show the item's own dates, priority, tags or
  notes as if they were imported. When a later import includes that parent,
  the item has `fills` and, when chosen, `action: fill`: show the fields in
  `fills.sets` as what is written, and tell the person about every field in
  `fills.kept`, which keeps the value they set on the task since; the
  file's value for it is in the item's `losses`. The applied document lists
  such tasks under `filled`, not `created`.
- Every loss and warning has a `code` that does not change, and a sentence
  that names no application and says nothing about what the host does. Show
  the sentence as it is, or map the code to your own; show the sentence
  for a code you do not know. The codes are listed in
  [the format document](../import-format.md#codes).
- `counts.will_show_in_inbox` and `counts.will_show_by_date` say where the
  written tasks are found afterwards, and each item's `outcome.state` and
  `outcome.dated` say it per task. A dated task filed in the Inbox is
  `TODO`, so land the person in a view by date for those, not in the Inbox.
- `source` is a JSON string, so it is already decoded. A host that reads a
  file starting with a UTF-16 byte order mark may convert it to UTF-8 and
  send that; the token binds what was sent. Do not guess an encoding from
  anything but the mark.
- Status 412 (`stale_revision`) means the library, the source or the day
  changed since the preview. Preview again and show the new proposal. A
  token is not single-use: after an undo of the import it applies again.
- The source is read before the store is locked, and a limit is refused
  while the file is being read, so a file far over a limit costs no more
  memory than one just over it.
- Status 503 `unavailable` with `details.reason: import_limit` means two
  imports are already being read. It cannot happen on one stdio pipe, which
  answers one frame at a time; it can over HTTP.
- Status 422 with `import_refused`, 413, 409 `too_deep` or 404 means the
  file itself cannot be imported. `body.error.details.reason` says why and
  `body.error.message` is a sentence to show.
- To import from a source with no export file, such as Apple Reminders
  through EventKit, build a `tasks-import/1` document and send it as
  `source` with `"format":"json"`. The format is specified in
  [Importing tasks from other apps](../import-format.md#the-tasks-import1-interchange-format).
- `GET /api/v1/meta` advertises the routes as `capabilities.import`.

## Private sync

The [export, merge and rejoin frames](private-sync.md) use a separate `sync` verb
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

### One instance for many frames

A host that keeps one instance across frames keeps the engine's parse and
read-model cache, which is keyed by each file's exact bytes. Build the
reactor instead of the command.

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -tags timetzdata,tasks_reactor -buildmode=c-shared -o tasks.wasm ./cmd/tasks-api
```

Instantiate it with the same `tasks` imports, call `_initialize` once, then
for each frame:

1. Mount the library's current bytes. The cache compares content, never
   mtime or size, so any bytes another writer left are seen.
2. Call `tasks_buffer(size)` for at least the environment plus the line and
   write both there: NUL-separated `NAME=value` entries (the same variables
   as above, read again on every call), then one request line with its
   newline.
3. Call `tasks_request(envLength, lineLength)`. It returns the length of the
   response line, which starts at `tasks_buffer(0)`, or -1 when the frame
   cannot run: a configuration the command would refuse, or one it would
   start with a warning on stderr. Read memory again after each call; it may
   have grown.

A panic or fatal error exits through `proc_exit` as in the command. Discard
that instance and its mount. Determinism sources such as pinned IDs advance
across the frames of one instance. Go does not return memory to the host,
so recycle an instance whose memory grows past what the host can afford.

`node scripts/test-wasi.mjs tasks.wasm reactor.wasm` runs the same journey
through one reactor instance, then checks an external same-length change, a
zone change and both refusals between frames.
