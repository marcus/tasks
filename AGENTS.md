# AGENTS.md — Tasks application development

This checkout is the Go implementation of the Tasks CLI, TUI, and loopback API.
Application work belongs in this repository; task-list operations belong in the
separate configured data directory and must go through the installed `tasks`
CLI.

## Contracts

- `AGENTS.md` is for coding agents working on the application.
- `internal/agentcontext/TASK_AGENT.md` is embedded into `tasks -p` and the TUI
  queue for agents managing personal GTD data. Change it only when the
  list-agent contract changes, and keep the Tasks skills synchronized.

## Architecture

- Shared behavior lives under `internal/`, with `internal/application` as the
  command/query boundary and `internal/store` as the persistence boundary.
- `cmd/tasks`, `cmd/tasks-tui`, and `cmd/tasks-api` are thin adapters over the
  shared core. Do not put domain behavior only in a surface.
- CLI and HTTP capabilities have semantic parity by default. CLI fuzzy refs and
  friendly input may differ from HTTP stable IDs, JSON, status codes, and ETag
  mechanics, but the shared outcome must agree.
- Keep provider, renderer, transport, and persistence seams behind interfaces.
- Preserve schema-v2 JSONL, canonical key ordering, DFS pre-order, atomic
  replacement, rollback, and journal semantics unless a separately planned
  migration explicitly changes them.

## Architecture model

`docs/diagrams/fractal/` holds the Fractal model of this system (`model.c4`,
`fractal.json`, `sequences.json`) with exported scenes and journeys under
`artifacts/`. Use it to get oriented before changing unfamiliar code: read the
`overview` scene, then the drilldown for the layer you are touching, and the
journey for the path you are changing. Non-interactive inspection (pass an
absolute `--directory`; a relative path silently resolves against the Fractal
checkout and reports Fractal's own model):

```sh
~/code/fractal/bin/fractal inspect --directory "$PWD/docs/diagrams/fractal" --json
~/code/fractal/bin/fractal search --directory "$PWD/docs/diagrams/fractal" --query store --json
~/code/fractal/bin/fractal journeys --directory "$PWD/docs/diagrams/fractal" --json
```

The interactive studio, when running, serves it at
`http://127.0.0.1:5199/?model=tasks&scene=overview` (see
`~/code/fractal/bin/fractal service status --json`).

When a change alters the design — a new package, surface, command boundary,
store invariant, seam, boundary, or journey, or a proposal that lands — update
the affected elements, scenes, and journeys in the same change. Keep stable
`uid` values, cite the source files you touched as `evidence`, mark planned
work `#proposed`, and run
`~/code/fractal/bin/fractal validate --directory "$PWD/docs/diagrams/fractal" --json`
before committing. Re-export the scenes and journeys you changed into
`artifacts/`. Model responsibilities, not every file. Authoring guidance:
`~/code/fractal/skills/fractal/SKILL.md`.

## Development

- Interface contracts: `docs/cli-spec.md` and `docs/api/openapi.yaml`.
- Storage contract: `docs/conventions.md`.
- Tests: `go test ./...`; focused tests use the normal Go package path.
- Additional gates: `go test -race ./...`, `go vet ./...`, `gofmt -l`, and
  builds of all three commands.
- Use `testdata/fixtures`; never point tests at configured or real task files.
- Every code change requires independent review before completion.
- Marcus runs only released Tasks, from Homebrew (`marcus/tap/tasks`). Never
  replace the machine-wide commands with a development build: do not run
  `make install-local` or `make install-worktree` on Marcus's machines unless
  he has agreed to that exception. Test a development build by its path
  (`go build -o "$tmp/tasks" ./cmd/tasks`, or the worktree's own binaries).
  After a release, `make verify-homebrew` upgrades the formula and keeps it
  active; `make install-status` shows what is active.

When adding a CLI capability, update the command registry/help JSON, human help,
CLI spec, relevant skill, and adapter tests together. When the capability is
also HTTP-facing, update OpenAPI and API parity coverage.

## Task data safety

Never hand-edit `tasks.jsonl` or `archive.jsonl`. They depend on stable IDs,
fixed key order, DFS pre-order, and a schema header. Use `tasks` for real list
changes and `tasks check --all-files` for diagnostics.

Task data must not be committed here. Location resolution is explicit through
environment overrides or `~/.config/tasks/config`; an unconfigured binary
refuses to read or write.

The retired Ruby implementation is historical only and is preserved by the
annotated tag `ruby-final-2026-08-04`.
