# perf/1247-anon-scan

## Goal
Fix #1247: `Store.HasAnonymousAtOrAbove` walks the whole numbered directory under
`s.mu.RLock()` with no early exit. Open a PR against master; do not merge.

## State
- Code changed and unit-tested; microbenchmarks done (below).
- PR #1345 open against master (not merged). Package tests and one harness round done.
- Open: a second harness round on a quieter machine (round 1 ran at 100% CPU).

## Issue claims checked against origin/master
- `db/store/store_reachability.go:32-45` `rangeAnonymousLocked` walks `s.anonObjects`
  then every directory slot, with no early exit. Confirmed.
- `:213-223` `HasAnonymousAtOrAbove` calls it and only sets `found`. Confirmed.
- Anonymous objects reach the directory only through `Store.Add` of an object with
  the anonymous flag: `createAnonymous` (`store_lifecycle.go:55`) and `AddAnonymous`
  (`store_core.go:804`) are the only writers of `s.anonObjects`, and
  `publishLocked` (`store_core.go:417`) is the only writer of a directory slot
  (`grep ptr.Store` in db/store finds no other). Confirmed.
- `:159-169` `refreshDirectRefsPublishing` allocates the dedup sets unconditionally.
  Confirmed, but the issue's "4 allocations" is wrong: the benchmark shows 2 allocs,
  96 B per call (the escape analysis keeps the others off the heap).
- Callers `vm/anonymous_gc.go:412` and `:492`. Confirmed.

## Change
- `Store.dirAnonymous` (atomic count of directory slots whose current image has the
  anonymous flag), maintained in `publishLocked` with `Swap` instead of `Store`.
  Counts the flag, not liveness, so an in-place recycle can never make it stale; a
  recycled anonymous image only keeps the walk (correct, as before).
- `HasAnonymousAtOrAbove`: skip `s.anonObjects` when `minID > anonHighWater` (every
  identity there is at most anonHighWater: both writers allocate from or CAS-max it
  under `s.mu.Lock`); return on the first match; skip the directory walk when the
  count is zero; early exit in the directory walk.
- `rangeAnonymousLocked` skips the directory walk when the count is zero (also
  speeds `AnonymousRecycleCandidates`, which the GC sweep runs after the guard).
- `refreshDirectRefsPublishing`: make the dedup sets only for a value with
  `MayHoldFinalizable()`; `appendDirectRefs` already returned early for the others,
  so the refs are identical.

## Measurements (`go test ./db/store -bench ... -count=6`, Ryzen 9 5950X)
Load: before run 100% CPU at start and end; after run 99% at start, 77% at end.

| benchmark | before | after |
|---|---|---|
| HasAnonymousAtOrAbove objs=1000 | 6855 ns, 0 allocs | 9.2 ns, 0 allocs |
| HasAnonymousAtOrAbove objs=10000 | 75200 ns | 8.8 ns |
| HasAnonymousAtOrAbove objs=50000 | 5505000 ns (±21%) | 8.8 ns |
| RefreshDirectRefs slots=0 | 328 ns, 96 B, 2 allocs | 56 ns, 0 B, 0 allocs |
| RefreshDirectRefs slots=16 | 1498 ns (±72%), 96 B, 2 allocs | 398 ns, 0 B, 0 allocs |

The before numbers are inflated by the 100% load (the issue measured 351 us at 50k).

## Decisions and why
- Counter rather than a set of directory-resident anonymous ids: the guard only
  needs "is the walk necessary"; production never has one, so a count is enough.
- New tests in `db/store/has_anonymous_test.go` (numbered only, loaded and created
  anonymous, recycled, directory-resident anonymous below and above the floor,
  count across republication). The first three pass unchanged on origin/master.

## Surprises
- The first `git worktree add -b` created the branch but not the worktree (the
  command printed only an upstream hint); re-ran `worktree add` on the existing branch.

## Package tests
- `go build ./...`, `go vet ./db/store ./vm ./engine`: clean. `go test ./db/store ./engine`
  and `go test -race ./db/store`: pass.
- `go test ./vm` fails `TestProfileSeparatesTasksWithTheSameStack` and
  `TestSplicedCallsAndOneCodeTryDoNotAllocate` on this Windows workstation; both fail
  identically on an unmodified origin/master worktree, so they are not this change.

## Real-workload harness, first round (12:05-12:12, CPU 100% before and after every run)
Detached worktrees at origin/master and at the branch commit, fixture
`mongoose.db.new` sha256 abf324f0...d72, players 1,16.

| run | base 1p | head 1p | base 16p | head 16p |
|---|---|---|---|---|
| 1 | 33/s | 12/s | 159/s | 25/s (failed=1) |
| 2 | 18/s | 40/s | 63/s | 90/s (failed=1) |
| 3 | 42/s | 46/s | 150/s | 186/s |

Under full load the spread (12-46/s at 1p) swamps any difference. Head runs 1 and 2
each had one 16p command exceed the 10 s completion deadline: both were player #330's
`look`, still running in `#1:forbids` called from `can_be_seen_by` (VM code this change
does not touch). The base runs' 16p max latencies were 8.2 s, 8.7 s and 9.0 s, so
master is just under the same deadline at this load. To be rerun on a quieter machine.

## Next step
Take the bench lock when CPU is low, rerun 3x base/head at 1,16 players from the
detached worktrees `C:/Users/Q/code/barn-perf-1247-base` and `-head` (test binaries
already in their `bin/`), add the table to PR #1345.
