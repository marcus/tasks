# ADR-0009: Stable-ID anchor-relative task placement

Status: Accepted and implemented

Date: 2026-07-16; updated 2026-12-12

Placement commands name a stable task or section ID or the file root.
The store checks parentage, cycles, depth and anchor compatibility, then
rewrites strict DFS pre-order atomically.

The CLI resolves fuzzy references before submitting the same placement as
HTTP and stdio. The explicit destination `root` means no stored parent.
Its anchors are unfiled tasks. Appending there inserts after all root records,
including section subtrees. Legacy unnest still targets the enclosing section.

A task revision cannot detect a change to another parent's child order.
Callers that rely on the displayed order can include the full store revision
with the placement. The writer checks it against the live and archive snapshot
under the same lock as the task precondition, before resolving the destination
or applying any fields. Even an unrelated change can invalidate this pin.
Unpinned callers retain the existing task and anchor checks.
