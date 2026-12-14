# delegation-agent-v1.25

`before.jsonl` holds a task reserved for the named agent `clara`, written by
Tasks 1.26 (`approve --delegate research --agent clara --note ...`).

`after-v1.25.jsonl` is that file after the released Tasks v1.25.0 binary ran,
with `TASKS_PIN_NOW=2026-12-14T18:00:00Z TASKS_DEVICE=fixture`:

    tasks priority ccee0002 A
    tasks delegate ccee0002 --note "Find the renewal form"
    tasks claim ccee0002 --worker clara
    tasks workref ccee0002 https://example.com/x
    tasks release ccee0002 --worker clara

v1.25 keeps `agent` as an unknown delegation member and emits it after the
known keys, which is where 1.26 declares it. `cmd/tasks` replays the same
commands through this build and requires the same bytes.
