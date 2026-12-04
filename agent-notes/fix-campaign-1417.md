<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair speculative cleanup at task recovery. | Evidence: focused recovery and publication tests pass in three repetitions.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1417

## Goal

Discard unpublished child tasks and effects after a recovered task failure.

## State

The recovery defer in `engine/task_runtime.go` killed the parent before
releasing its execution lease, yet skipped the cleanup used by validation
failure. A fork is registered and queued before its parent publishes its
task row. The lease keeps the child from running until the recovery code
has a chance to remove it. The attempt's pending effect closures are also
left in the killed task context.

Apply the existing attempt cleanup from recovery while the lease is held.
Record fork IDs before queue registration and check the committed task-row
table before discarding a child, so cleanup does not undo a published
fork. An irreversible renewal already clears its fork list and flushes the
committed effect batch before execution continues.

## Verification

With a controlled in-process task sentinel, the old code left one fork and
one pending effect on the killed parent both before the first commit and
after a real irreversible renewal. The new path removes the unpublished
child and clears pending closures while leaving the child and effect
published by renewal. A separate cleanup test covers the interval where
a child row is published but the parent still carries its ID.

## Next step

Hand off the branch and draft. Verify normal CI, pinned Elle, and the
pending-effect retry negative control.
