<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Trace the kill API, Done ownership and physical slice lifecycle. | Evidence: baseline tests found inactive Done open, metric delta zero, completed overwritten by late kill, and stale settle reaching an active slice.
- [x] Verify a bounded repair and draft it for publication. | Evidence: focused task, builtins and engine tests passed ten runs, including a new HTTP reader seeing only its fresh request bytes.
- [ ] Pass CI, merge through the queue and verify closure.

# Barn issue 1418

## Goal

Make the kill APIs honor terminal task state and Done ownership, including physical slice handoff.

## State

Wave 29 released. Worktree starts from fetched origin/master.

## Decisions and why

`task/task.go` has two explicit kill entry points that share `killLocked`. It transitions the state and wakes cancellation, but never signals Done and bypasses the killed counter at `SetState`. A task suspended between slices or queued without a worker may consequently have no future engine settlement. A late direct or published-row kill can also overwrite TaskCompleted. The shared terminal-settlement predicate needs to keep Done open while a physical slice or terminal callback owns completion, because a previous slice can still call `settleTaskResult`.

The regular engine kill API only applied the in-memory kill. The published row observer additionally calls the session's HTTP cleanup, which discards the canceled reader's pending bytes. A direct kill now uses the same cleanup after the task lock is released. Ordinary HTTP registration, input and pruning already take the held-input lock before reading or updating task state. Production slice cancel hooks are context cancellations, and the row observer runs after the store locks are released. Input-side pruning can observe a killed waiter before either explicit cleanup call, so that prune now also discards the canceled reader's pending bytes while it still owns the waiter. Admission and result callback ownership are preserved.

## Surprises

The previous general `CloseDoneIfSettled` ignored the physical slice lease, even though a stale settle can see a killed task with an active slice. It now shares the same locked predicate as explicit kill. The existing synchronous unconditional `CloseDone` caller is separately owned and retains its contract. The initial direct engine kill reproduced a following ordinary request failing with E_RANGE when it received the previous reader's partial buffer. These are in-process owned fixtures, with no network service involved.

## Next step

Publish the branch and verify full MOO conformance, pinned Elle histories and normal integration. The authored Windows tests passed ten runs in packages task (0.991s), builtins (0.200s) and engine (0.186s). The same selector with the Go race detector passed three runs (2.146s, 2.290s and 2.250s respectively). Both exact-head compatibility merges with #1567 and #1564 exited 0.

Review found that the HTTP parser assigns the byte buffer to the first waiter. The new FIFO fixture failed in both explicit cleanup and read-side pruning before the follow-up (`missing key "uri"`). Each cleanup now clears buffered data only when it removes the front waiter. The same fixture then passes, and the original front-kill cases still pass. The complete focused selector passed ten runs in task (1.182s), builtins (0.258s) and engine (0.191s). PR #1602 is open.
