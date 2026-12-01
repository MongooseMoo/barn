<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1479 | Evidence: Baseline and patched benchstat samples measured listappend at 58.23 to 43.39 ns/op with eight workers. TestIncludeRTVarsCacheRefresh passed after mutation of the source snapshot.
- [ ] Verify PR checks and merge if fixed

# Barn #1479

## Goal

Confirm the reported behavior and deliver the repair through the merge queue.

## State

`builtinListappend` verifies its result size through `CheckListLimitForTask` and `GetMaxListValueBytes`, whose global-to-session fast path takes a read lock in `builtins/limits.go:406–411`. String, map, output, crypto, and flag readers do the same. `applyServerOptionsSnapshot` at `builtins/limits.go:172–190` replaces all cached values together under the corresponding write lock.

`pendingServerOptions` uses the executing task's pending snapshot first. Startup and committed refreshes publish the session copy through `applyServerOptionsSnapshot`. The cached values can therefore be published as an immutable group without altering the task-local read path or publication timing.

## Decisions

Publish one session-owned copy with atomic.Pointer, using the existing options record. Keep the protected-builtin map on its own existing publication path. Load the pointer once in readers that need a pair of values, including the two crypto limits. Preserve task-local precedence and initialization defaults.

## Benchmark

Windows amd64, ten samples per revision at `-cpu 1,8 -benchtime 100ms`. Parallel listappend eight-worker time changed from 58.23 to 43.39 ns/op (25.47% lower), with 96 B/op and two allocations before and after. Single-worker listappend changed from 167.0 to 140.6 ns/op. The direct reader microbenchmark also improved, with no allocations in either version. These are microbenchmarks of the limit and builtin paths.

## Next step

Publish and monitor the full PR checks, then submit the verified head to the queue.
