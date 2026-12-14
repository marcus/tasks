# delegation-agent-open-v1.25

`before.jsonl` holds a task reserved for the named agent `clara` with no mode
("agent decides"), written by Tasks 1.26 (`approve --agent clara --note ...`),
which stores it as `"mode":"open"`.

`after-v1.25.jsonl` is that file after the released Tasks v1.25.0 binary ran,
with `TASKS_PIN_NOW=2026-12-14T18:00:00Z TASKS_DEVICE=fixture`:

    tasks priority ccee0002 A
    tasks retitle ccee0002 "Renew the passport online"
    tasks state ccee0002 NEXT
    tasks tag ccee0002 +errands

v1.25 reads `"mode":"open"` with a vocabulary warning, not an error, so the
library stays readable and writable; that is why "agent decides" is stored as a
mode word rather than as a missing mode, which v1.25 refuses along with every
write. v1.25's own delegation writes on THAT task (claim, a note rewrite,
workref) are refused (`delegation.mode "open" must be one of ...`), because it
checks the marker it writes against its vocabulary; `undelegate` works.
`cmd/tasks` replays the same commands through this build and requires the same
bytes.

`TestV125BinaryLoadsAnOpenModeLibrary` runs the real binary when
`TASKS_COMPAT_V125_BIN` names one (on aerie, `/opt/homebrew/bin/tasks` while it
is v1.25.x): `check` on `before.jsonl` warns and does not error, a write
succeeds, and the same file with the mode removed is refused.
