# perf-1263: uncontended commitgate.Gate.Acquire

## Goal

Fix MongooseMoo/barn#1263: `commitgate.Gate.acquire` allocates a Grant, a
`chan struct{}` and a queue slot, and runs two `time.Now` calls and a `select`,
even when the gate grants the request at once. Open a PR against master; do not
merge it.

## State

- Worktree `C:/Users/Q/code/barn-perf-1263`, branch `perf/1263-commitgate-acquire` from origin/master.
- Issue claims checked against origin/master `internal/commitgate/gate.go`:
  - `acquire` (gate.go:106-144) does allocate `&Grant{... ready: make(chan struct{})}`,
    append to `g.queue`, call `dispatchLocked` which pops it and closes `ready`,
    then `select`. Confirmed.
  - `r.wait = time.Since(start)` only feeds `Grant.Wait()`. `grep` over the repo:
    no caller of `Grant.Wait()` anywhere, test or production. Every caller
    (`StoreTxn.acquireSharedCommitGate` store_txn_commit.go:228, engine
    `sliceGate.acquire` task_runtime.go:1400) times the acquisition itself.

- Change (internal/commitgate/gate.go): `acquire` grants at once under `g.mu`
  when `!g.writer && len(g.queue) == 0 && (mode == Shared || g.readers == 0)`,
  exactly the case where `dispatchLocked` would grant the just-queued request,
  so no channel, no queue slot, no select. Granting moved into
  `grantLocked`, shared by both paths. The post-grant `ctx.Err()` check (release
  and return the error) is kept on both paths (`Grant.granted`).
  `Grant.wait`, `Grant.Wait()` and both `time.Now` calls in the gate are deleted:
  no caller anywhere.
- Tests added: `TestIdleGateGrantsAtOnce`, `TestImmediateGrantObservesLateCancellation`
  (both also pass on origin/master's gate.go, so behavior is unchanged). Existing
  FIFO tests already cover a shared request arriving while an exclusive one is
  queued behind shared owners (`TestSharedCohortAndCancelledWriter` waits for
  queue length 2, which fails if the fast path ignored the queue).
- `go test -race ./internal/commitgate` passes.

### Microbenchmarks (`-count=6`, CPU load 63-71% from CI runners)

| benchmark | before | after |
|---|---|---|
| ExclusiveIdle | 335.8 ns, 168 B, 3 allocs | 101.2 ns, 48 B, 1 alloc |
| SharedIdle (new) | 329.7 ns, 168 B, 3 allocs | 99.9 ns, 48 B, 1 alloc |
| SharedParallel (new) | 617.4 ns, 168 B, 3 allocs | 203.8 ns, 48 B, 1 alloc |
| ExclusiveBehindWaiters | 348.5 ns, 184 B, 3 allocs | ~same (p=0.13) |
| db/store TxnPropertyWriteCommit | 8.72 us, 4.594 KiB, 25 allocs | 9.93 us (~, p=0.24, ±15%), 4.477 KiB, 23 allocs |

## Decisions and why

- One allocation remains per grant: the `*Grant` itself. Release, Owns and
  single-release idempotency are methods on a heap `*Grant` that callers keep
  past release (`StoreTxn.exclusiveGrant.Owns` after release must report false);
  pooling it would let a stale handle see a reused grant. Removing it is an
  API change the issue does not need for its gate (`<= 1 alloc/op`).
- The store side's `time.Now`/`time.Since` in `acquireSharedCommitGate` stay:
  they feed the `sharedGateWaitNS` metric and the gate-wait observer.
- Issue's target "< 80 ns/op" for ExclusiveIdle: measured 101 ns at 63-71% machine
  load; what remains is the mutex pair (acquire + release) plus one 48 B alloc.

## Surprises

- The first after-run showed ExclusiveBehindWaitersTracked +24%. That path's only
  changes remove work (no `time.Now`, smaller Grant). Re-measured interleaving
  master and branch test binaries 8 times each at 77% load: 715.8 ns vs 722.5 ns,
  p=0.57, no difference. The +24% was load drift between the two sequential runs.

## Next step

Race tests for db/store and engine, then the real-workload harness (1p and 16p,
3 runs each, master vs branch from detached worktrees), then PR.
