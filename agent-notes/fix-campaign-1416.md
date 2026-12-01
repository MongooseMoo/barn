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

Publish the checked patch. Capture exact-head pinned Elle, Jepsen and hosted checks before native integration.
