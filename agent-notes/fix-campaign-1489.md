<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Clear the canceled grant reference while preserving gate ownership and queue behavior. | Evidence: the tracked cancellation regression failed before the fix and passed ten repetitions after it.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1489 canceled commit-gate grant retention

## Goal

Release references from the vacated gate queue slot when a waiter cancels.

## State

`Gate.acquireSlow` removes a queued canceled grant by copying the remainder through `append`, then shrinking the slice without clearing the old last slot. The normal dispatch path already nils vacated slots. `sliceGate.acquire` in the task engine can use the tracked grant API, so the retained pointer also holds the request label and its queue-wait metadata.

## Decisions and why

Use `slices.Delete` under the existing lock, preserving survivor order and the existing cancellation/handoff behavior.

## Next step

The tracked cancellation fixture reproduced `vacated queue slot retains the cancelled grant`. With the deletion changed, the same focused test passed ten repetitions (`ok github.com/MongooseMoo/barn/internal/commitgate 0.602s`), continuing to check original-owner release and gate reuse. Publish and monitor exact-head CI.
