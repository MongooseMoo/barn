<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and remediate #1478 at the permission and counting boundaries. | Evidence: Synthetic receiver visibility cases passed. The queue count regression returned 2 before the fix and passed with count 1 afterward.
- [ ] Follow the fix through checks, merge, and issue closure.

# Apply task introspection visibility consistently

`builtinTaskStack` checks authority to inspect a task once, then formats each frame with `ActivationFrame.ToList`. That formatter exposes the typed `ThisValue`. `builtinCallers` already checks ownership before exposing an anonymous receiver. Apply that same predicate to both consumers on a frame copy, preserving owned and wizard-visible receivers and failing closed for unknown ownership. Verify the predicate with synthetic frames.

`kill_task` stages `TaskRowKilled` but the scheduler keeps the task in its queue until commit. `queued_tasks` already filters a staged non-live row; `queue_info` counts every scheduled task with a matching owner and misses that filter. Count only tasks still visible in the current transaction without recording reads of unrelated task rows. Open PR #1542 changes the `queued_tasks` path, so keep this patch out of its hunks.

`TestAnonymousFrameReceiverVisibility` verifies the shared filter for owners, wizards, unrelated programmers, missing owners, and numbered receivers. `TestQueueInfoExcludesStagedKill` calls `kill_task` and checks the caller's `queue_info` in the same transaction while the scheduler fixture still contains the staged task.
