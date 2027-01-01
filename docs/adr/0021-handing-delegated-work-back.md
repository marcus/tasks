# 0021: Handing delegated work back

Status: accepted (2026-12-31)

## Context

An agent could claim a task and then only complete it, release it or leave a
note. The owner saw nothing while it worked, and a finished task simply
disappeared, or sat open with the answer buried in its notes. The owner wants to
see what is happening, and to accept a result or return it with a comment.

## Decision

The delegation marker gains three optional objects: `progress {text, at,
worker, claimed_at}`, `result {summary, at, worker, claimed_at}` and
`sent_back {note, at}`. The rules are in
`docs/conventions.md`; these are the choices behind them.

- **No new status.** Every released engine treats an unknown `status` as
  corrupt and then refuses all writes to the library. A result on a `claimed`
  marker of an open task is the awaiting review state instead. Engines from
  1.22 on keep members they do not know and only warn, so the read floor stays
  1.22.
- **Sending back returns the task to `ready`**, reserved for the same agent. That
  is the state agents already look for, so an agent of any version picks it up.
- **Accepting is completing.** There is no separate verb, and the engine does not
  stop an agent from completing a task, because a completion does not say who
  made it. The agent contract asks it not to.
- **Progress is display data.** It is left out of the revision digest, or each
  line would make an open editor stale. It does not move `updated`, which
  settles field conflicts between devices. It makes no undo step: the write
  replaces the journal's current state in place, because a change the journal
  does not know about would make the next write discard all history. A sync that
  brings only progress lines does the same. The state remembers the library
  revisions it had before, so an Undo notice or a move read earlier still works.
- **At most one line every 15 seconds per claim**, enforced in the store. Each
  line rewrites the file and goes to every device. A line sent sooner is dropped
  with success, so agents never sleep or retry.
- **A result is never dropped silently.** Whatever takes one off the marker
  files it in the task's notes first. An agent or client that knows nothing of
  the new members therefore still sees the exchange.
- **Members count only when they belong to the current claim.** Engines before
  1.29 leave them on a released or rolled-over marker and carry them into the
  next claim. Progress and results therefore name their claim, as the worker and
  the claim's `at`, and every surface publishes only what matches. The worker
  passes that `at` back when it writes, because its id alone does not tell two
  rounds apart.
- **A result is written once per claim.** The owner decides on what they read,
  and two devices can never hold two versions of one answer.

- **The merge keeps its order, led by a `round`.** A claim outranks unclaimed work
  across devices, so a send back would lose to the claim it ended. Letting the
  side that changed win fixes that and breaks something worse: merge bases
  change as devices merge, and three devices could then settle on different
  holders. `round` counts the owner's decisions inside the value itself, so the
  order still needs no base. Two copies of one claim merge member by member,
  because nothing in them can change the holder.
- **Completing is final in a merge.** A closed task keeps the worker and the result
  it was closed with, or no result, against anything but an `undelegate`.

## Consequences

- Engines from 1.22 to 1.28 spell the objects as JSON strings after a claim, a
  work reference or a briefing write. Both spellings are read.
- Such an engine rolls a recurring task forward without filing the result.
- Every engine that writes or merges a library must run 1.29 before an agent hands
  in work there. An older merge overturns a send back.
- Three devices can still disagree on whether a task is delegated after merges
  that reported a conflict. The conflict is what stops them.
- An `undelegate` followed by a new `delegate` starts again at round 0, so an older
  copy with a higher round wins over it, with a conflict.
- A percentage, a history of progress lines and attachments were left out. An
  agent does not know a percentage, and the work itself belongs behind
  `work_ref`.
