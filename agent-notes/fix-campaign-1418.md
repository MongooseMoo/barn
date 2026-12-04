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

The complete FIFO selector with the Go race detector passed three runs (package times 2.350s, 2.658s and 2.523s). The lead published the FIFO follow-up. New exact-head runs are CI 46652239088, Elle 46652238501, Jepsen 46652238241 and Toast 46652238409.

Fresh pinned Elle 46652238501 completed successfully. The checked tree's second parent is the amended PR head. The three archives at `G:/barn-sol-campaign/evidence/issue-1418/elle-1602` contain 9 valid histories, 24 detected negative histories and 0 checker errors. Healthy seed 396 covers 481 suspends, 14 forks, 866 exclusive gate entries and 492 verb memos.

Hosted Build & unit tests job 142659609910 failed, with no new functional failure in MOO conformance reported. Two HTTP backing-slot tests assumed that pruning a killed front preserves its request or that canceling a later waiter resets the front's request. Those expectations conflict with FIFO ownership; retain the slot and state-retention assertions and verify the corresponding buffer behavior. Two command completion tests depend on a previously open Done for wholly inactive tasks after the harness explicitly kills them. The helper now reports a correctly settled timeout there, but drops the frame diagnostics already captured. Exercise real pending delivery for the unflushed fixture, and keep the timeout identity on both settled and unsettled paths.

The four exact hosted test failures also reproduced locally. The fixture repair keeps both the retained state and tail-clearing assertions, now checks that the front owns the buffer, and models a completed task with delivery still pending before the command harness is canceled. The diagnostic fixture tests inactive timeout and active unsettled distinctly, verifies the active lease, releases it in cleanup, and checks frame identity, readiness and payload redaction in both messages. The command benchmark keeps its existing first-line timeout classification and includes the already captured bounded detail in its full message. Repaired focused cases passed ten runs across builtins (0.314s), engine (0.206s) and task (0.349s).
