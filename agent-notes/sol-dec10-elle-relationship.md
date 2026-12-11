<!-- codex-stop: 01a26278-3261-7631-a6f3-f488d50d3670 -->
- [x] Correct the relationship-read negative control and verify its witness. | Evidence: seeds 412, 395 and 396 each reported `false (expected false)` with the required `contents` witness.
- [x] Commit and draft the independent checker fix. | Evidence: local commit titled `Isolate the Elle relationship-read control from object creation`; draft below.

## Goal

Make the relationship-read control exercise the relationship validation it disables.

## State

The raw missed history showed serial prefixes: `[3 4]`, `[3 4 133]`, `[3 4 133 131]` and `[3 4 133 131 132]` at EDN indexes 67, 70, 73 and 75. A rejecting run retained `[3 4]` for both tokens 133 and 130 at indexes 64 and 65. Both histories are retained under the #1869 worktree.

## Decisions and why

The wave calls `create()` after the barrier and has already memoized `read_row` dispatch. Publishing numbered creation changes the dispatch shape, so the still-enabled verb-shape validation can retry the other movers. An isolated conflict census on the original source recorded `Kind:verb-shape ... Lost:3 Sole:3`, `Lost:2 Sole:2`, and `Lost:3 Sole:3` in three runs. Pre-create the distinct movers in setup and keep the real MOO moves and original barrier. Require the negative-control witness to name `contents` through the existing witness check.

## Surprises

The checker correctly accepted the serial history. The corrected candidate's first focused run produced `fault-relationship-reads/list-append: false (expected false)`. Its `G-single-item.txt` shows three transactions reading `[3 4]` and a cycle on `contents`.

## Next step

Coordinator publication. The checker changes are independent of the `switch_player` implementation. The #1869 note records the full combined run.

## Pull request draft

Isolate the Elle relationship-read control from object creation

Prepare the relationship wave's movers before the barrier. Concurrent object creation advanced the verb dispatch shape and retried other participants even under the relationship-read fault. Move the prepared objects through ordinary MOO and require the rejected history's witness to name `contents`.

The pinned serializability checker rejected the fault at seeds 412, 395 and 396 with a `contents` witness.
