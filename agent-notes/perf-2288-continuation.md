Plan: "do 1-2. and comment on 3. yeah. do all. worktree"
- [x] Item 3 evidence: read `builtins/store_reads.go`, `engine/task_slice_hooks.go`, `engine/gate_holds.go`. Done when the gate and the reason are cited by file:line (below).
- [x] Item 2 measurement: `BenchmarkWideRoomMove` at thresholds 64 to 8192. Done when a threshold is chosen from medians (below: keep 1024).
- [x] Item 1 change and test: `go test ./task -run TestScheduleSignalWaitsForLeaseRelease` and `go test ./task ./engine`. Done when the test fails on master and passes here, and both packages pass.
- [x] Real workload A/B: `TestMongooseRealWorkload` master vs branch, 1 and 16 players, twice each. Done when goodput, failed, uncaught and abort are recorded below with no regression.
- [x] Commit, push, PR (#2346, auto-merge queued): `gh pr create` with `Fixes #2288` and `Fixes #2299`, then `gh pr merge --auto`. Done when the PR exists with auto-merge queued.
- [ ] CI: `gh pr checks <n> --watch`. Done when every check is green.

# Goal

Close #2288 and #2299 (Q, 2026-12-18: "do 1-2. and comment on 3. yeah. do all. worktree"): fix the per-slice cost of `suspend(0)`/`yin()` continuations (item 1), act on the edge-list threshold (item 2), and explain in the PR why anonymous `recycle()` keeps the irreversible path (item 3). One PR with `Fixes #2288` and `Fixes #2299`.

# State

- Item 1: `task.State.notifyScheduleLocked` no longer sends on the scheduling channel while the execution lease is held. `TestScheduleSignalWaitsForLeaseRelease` fails without the change and passes with it.
- Item 2: no threshold change; `BenchmarkWideRoomMove` gained 512, 1023 and 2047.
- Item 3: no code change; evidence below.
- `go test ./task ./engine` passed locally. Real-workload A/B done (below).

# Decisions and why

Item 1. `BenchmarkDispatchedYieldLoop` drives `DispatchReady` the way `server/input_processor.go:453` does (the `Eval` path in `BenchmarkTaskSliceOverhead` uses `ProcessReadyTasks`, which the server does not). On master one `suspend(0)` slice cost about 45 us and 50 allocations. Counting rollover decisions showed 1653 of 2000 slices already rolled over on the same worker, and two throwaway experiments (no quantum; no `item.done` on rollover) changed nothing measurable, so the requeue round trip named in #2299 item 3 is not where the time goes. The profile put about 20% in `semawakeup`: `suspend(0)` calls `Suspend` and `Resume`, each of which sent on the scheduling channel while the task still held its lease, waking the dispatcher for a `Dispatch` scan that cannot select a leased task. Releasing the lease (`SetExecutionActive(false)`, the only path that clears it) always sends after clearing, so nothing that changed inside the lease goes unannounced. With the send suppressed inside the lease: about 33.5 us and 37 allocations per slice (both background and command tasks), three alternating 1 s samples each.

Item 2. Thresholds 64 to 512 made every move from 64 to 1023 residents slower than the flat copy (512 residents: 5821 ns flat, about 8200 ns indexed; 1023: 7422 flat, about 9500 indexed), while allocating fewer bytes. Raising the threshold to 2048 made 1500 and 2047 residents 10 to 27% faster but each move allocates more (flat copies the whole list), and an allocation rise is a defect, so 1024 stays. Three alternating 300 ms samples per threshold, one CPU.

Item 3. Anonymous `recycle()` calls `beginIrreversible` (`builtins/objects.go:400-407`, `418-427`), which reaches `sliceGate.acquire` -> `store.AcquireExclusive` (`engine/task_slice_hooks.go:32`, `engine/gate_holds.go:373-375`). It must: `startRecycle` reserves the object in a process-wide map outside the store (`builtins/objects.go:268-277`) that an MVCC retry cannot undo, so the reservation has to come after the last point the attempt can be re-run.

# Real workload

`TestMongooseRealWorkload`, fixture `mongoose.db.new.2026-12-06T0050` (SHA-256 61b6e03d..., unchanged after the runs), sound `sound.sqlite.2026-11-09T2239`, warmup 5 s, measure 30 s, GOGC 400, Windows, runs alternating master, branch, master, branch:

| Run | 1p goodput | 1p uncaught | 1p abort | 16p goodput | 16p uncaught | 16p abort | failed |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| master 1 | 70/s | 5642 | 2.93% | 1339/s | 79 | 7.69% | 0 |
| branch 1 | 79/s | 2 | 3.10% | 1336/s | 2 | 6.39% | 0 |
| master 2 | 75/s | 5551 | 7.27% | 1329/s | 112 | 7.72% | 0 |
| branch 2 | 82/s | 3 | 2.36% | 1371/s | 1 | 6.52% | 0 |

The uncaught counts are a database cascade, not this change: `#0:handle_uncaught_error` forks `$logger:exception`, whose `#2478:count_flood` line 8 computes `exp((t - now) / 300)` for places whose stored `t` is weeks old, which underflows and raises E_FLOAT (Toast does the same: `MATH_FUNC(exp)` raises E_FLOAT on any `errno`, `src/numbers.cc:553-562`). That failure is itself an uncaught error, so the hook forks again, about 180 a second. Whether it starts varies by run: a later 10 s branch run had it (uncaught=1999 at 1p, 5964 hook failures). So the 1p goodput difference is confounded by the cascade; 16p shows no regression.

The live world already has the fix: `#2478:count_flood` clamps the exponent with `max(-700.0, ...)` on both lines, edited Sun Dec 6 04:00:41 2026 UTC by glorp. The goodput fixture `mongoose.db.new.2026-12-06T0050` was dumped before that edit, so every run on it can still start the cascade.

# Surprises

- `#2344` is a WAIF quota PR, not the scheduler series; most #2288 work landed in #2293, #2307 and #2336.
- The rollover the issues asked for already happens (83% of slices in the benchmark).

# Next step

Watch CI on #2346 and fix anything red.
