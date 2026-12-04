<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Trace recovered sweep callback settlement and active lease ordering. | Evidence: sweep callback recovery, scheduler handoff and TaskManager.noteFinished.
- [x] Verify focused failure and success paths and draft the fix. | Evidence: TestDeferredSweepSettlesRecoveredRecycleCallback fails on the original running state and passes 20 repetitions with the fix.
- [ ] Monitor published hosted CI.

# Barn issue 1395

Settle registered sweep tasks when the callback fails and recovery applies.

`flushDeferredGC` runs a pending WAIF's `:recycle` through
`callVerbWithArgstr` with sweep ownership. Once registered, this call has
a running task row and a physical execution lease. The inner release
defer clears the lease on panic but the outer recover leaves the task
running. That keeps both the unfinished-index entry and task row.
`collectAllGCRefs` then rejects the stale running entry on the next sweep.
`TaskManager.noteFinished` already removes an entry and fallback row when
the task is terminal and its lease has ended.

Recovery marks this registered sweep task killed while it still owns the
execution lease. The deferred handoff removes the finished task from the
unfinished index and its row, then signals Done. An ordinary successful
sweep still completes, and a suspended callback retains its execution
state for the scheduler.

The test uses an ordinary pending WAIF and an in-process callback. The
original code reports `recycle task state = running, want killed`.
The repair passes 20 repetitions and verifies the callback starts with
a registered active task, then observes lease release, row/index removal
and Done, followed by a successful second sweep.

#1610 modifies synchronous non-sweep lease bookkeeping in the same file.
#1602 adds kill-path completion to scheduler-backed tasks and shares
the existing state settlement contract. #1605 changes scheduler slice
panic recovery and speculative effects. #1416 is an open transaction
renewal/effect-ordering issue. This change uses the existing VM ownership
and task-row APIs without changing renewal or speculative effects.
