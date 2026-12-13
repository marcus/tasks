# Embed Tasks on iOS

The iOS host can statically link Tasks and make the same requests as a
desktop client over [private pipes](stdio.md). The engine uses the checked
Go application and store in the calling process. It starts no listener or
helper process.

## Build

From this checkout on a Mac with Go and Xcode installed, run

```sh
scripts/build-ios.sh --output "$HOME/Library/Caches/ios-kit/DaymarkEngine"
```

The simulator builds first. Pass `--sdk iphonesimulator` or `--sdk iphoneos`
to build only one. Each directory contains an arm64 `libDaymarkTasks.a`
and `libDaymarkTasks.h` for iOS 26 or later. Select the matching directory
by SDK, import the generated header and link the archive with Security
and CoreFoundation. The simulator and device share a CPU architecture and
use different target platforms.

## Call

```c
char *DaymarkRequest(char *root, char *timezone, char *frame);
```

The host supplies three NUL-terminated UTF-8 strings and retains ownership
of all inputs. Call off the main thread. Copy the UTF-8 response, then use
`free()` on the returned pointer exactly once. Each call returns one response
object with `status`, optional `etag` and `body`, including on errors.

- `root` is an existing absolute directory inside the app’s private container.
  On first launch the app copies its starter `tasks.jsonl` there with a
  version 2 header and an Inbox heading. Preserve existing libraries.
  The archive is optional. Configuration lives in `.config/tasks/config`
  and the undo journal lives below `.local/state/tasks/journal` under this
  root. The engine pins both task paths even if a config file overrides them.
- `timezone` is the current IANA identifier, for example `Europe/Paris`.
  Pass it on each call. The archive bundles timezone data.
- `frame` is one JSON request such as
  `{"method":"GET","path":"/api/v1/snapshot"}`. Use the same raw
  `if_match` and `if_none_match` tokens as stdio. Streaming events require
  HTTP. Use conditional `/api/v1/meta` polls to detect external changes.

[Import frames](stdio.md#import-from-another-app) work the same way and may
be as large as a sync frame. The same entry point accepts
[private sync frames](private-sync.md) without a second ABI. The host authenticates remote data before use.

The host can exercise the bridge with fixture data on macOS via
`CGO_ENABLED=1 go test -tags daymark_embed ./cmd/tasks-api -run Daymark`.
Ordinary desktop builds omit the C entry point.
