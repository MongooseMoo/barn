<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Reproduce both transaction renewal failures | Evidence: bounded test output before change
- [x] Verify effect order and fork handoff | Evidence: ten race-enabled repeats passed
- [x] Prepare publication draft | Evidence: `G:/barn-sol-campaign/evidence/issue-1416/pr-body.md`
- [ ] Verify exact published CI, pinned isolation, and integration

# Issue 1416

## Goal

Preserve pending effect and created-fork ownership across transaction renewal.

## State

Ordinary renewal validates reads even without staged writes but only flushes effects when it publishes writes (`engine/task_runtime.go:1410–1418`). The real task path recorded `[irreversible deferred]`, while the writes control retained the intended order. `RunGC` can enter after the ordinary boundary is already behind the task. It uses `CommitAndRenew` again around the sweep and marks successful write publications as live mutations, but neither transfers the created forks nor flushes effects (`engine/runtime.go:161–175`). The staged test row published, yet the expected callback did not run and remained pending. A read-only GC renewal and a GC validation conflict did not release speculative work.

## Decisions and why

Flush pending effects after successful ordinary renewal, including read-only validation. Transfer fork ownership only on a write publication. Each GC renewal transfers forks and flushes effects on a write publication, after updating the execution's transaction and marking the live mutation. The GC read-only and failed-validation paths keep their staged effects and fork ownership.

## Surprises

The actual task builtin and GC host callback used harmless in-process effects to record order and observe task-row publication. All focused cases passed ten race-enabled repeats (`ok github.com/MongooseMoo/barn/engine 2.322s`). Open #1605 makes panic cleanup preserve published task rows, and #1554 preserves cancellation at gate entry. They change different ownership paths. The other same-file PRs touch scheduling, logging, or coverage rather than these renewals.

## Next step

[PR #1622](https://github.com/MongooseMoo/barn/pull/1622) is published at the checked head. Follow hosted CI run 46681063810, pinned Elle run 46681063686, and Jepsen run 46681064172 before native integration.

Elle faults-2 job 142763207223 recorded `fault-verb-memo/list-append: true (expected false)`. The failed run's original manifest, logs and histories are retained in `G:/barn-sol-campaign/evidence/issue-1416/elle-1622` (artifact 15503944822). Its shadow and reparent observer commits kept stale reads with the fault injected. The writer ledger read and dispatch append were split across separate history transactions at the coarse mutation boundary, as shown by the shadow records at indices 262 and 264 and the stale observer at 265. The memo controls now observe the ledger again after the coarse mutation to place the dependency with its dispatch append. The healthy verdict and every fault expectation are unchanged. Verify both groups in the next pinned run.
