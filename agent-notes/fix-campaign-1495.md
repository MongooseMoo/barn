<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1495 | Evidence: The focused regression reported zero flushes and an open Done channel before the fix and passed afterward. Source inspection confirmed the repeated diagnostic environment lookup.
- [ ] Verify PR checks, merge and closure if fixed in this campaign

# Barn #1495

## Goal

Confirm and disposition Barn #1495.

## State

`server/input_processor.go:839` calls `CreateLoginHookTask` for a real login hook. The path at `engine/task_factory.go:236–239` returns immediately after `runTaskAdmitted`. The other runtime entry points call `settleTaskResult` at slice return. Its effects at `engine/runtime.go:672–689` are flushing task output and closing Done for a terminal task. Login hooks should use the same settlement after the first slice.

The retry diagnostic at `engine/task_runtime.go:592` re-reads BARN_DEBUG_RETRY on each conflict. The associated builtins and store diagnostics read the environment once at package initialization. The runtime diagnostic should use the same process-start setting. This issue concerns Barn runtime lifecycle rather than Toast semantics.

## Decisions

Run the existing settlement routine after the first login-hook slice with its actual error. Preserve the task ID and returned error. Cache the existing nonempty environment test at package initialization, alongside the other BARN_DEBUG_RETRY gates.

## Next step

Publish, verify conformance and the pinned Elle workflows, and then submit the verified PR head to the merge queue.
