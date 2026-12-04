# fix/history-floor-gate-wait

## Goal
Stop TestHistoryFloorDoesNotMissCompletedReaderDuringScan failing intermittently (it failed PR #1600's Build & unit tests, run 47264313647, job 144811158644: `cow_history_gc_test.go:154: reader did not enter the registration gate`).

## State
Done: the test yields in a loop (5 s deadline) until the reader goroutine holds a floorMu shard, instead of making one runtime.Gosched call.

## Decisions and why
- Under GOMAXPROCS(1) a single Gosched puts the test goroutine on the global run queue; the scheduler sometimes takes it from there before running the new reader goroutine, so the TryLock scan found no held shard. Reproduced with `go test -race ./db/store -run '^TestHistoryFloorDoesNotMissCompletedReaderDuringScan$' -count=3000` (failures on master dd4e2d77); 3000 runs pass after the change. Full `go test -race ./db/store` passes.
- Test-only change; the store code is unchanged.

## Surprises
None.

## Next step
None; merge via queue.
