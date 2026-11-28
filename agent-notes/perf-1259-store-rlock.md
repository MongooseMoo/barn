# perf-1259: redundant store.mu.RLock on lock-free / txn-local paths

## Goal
Fix #1259: remove `store.mu.RLock()` from three db/store paths where the data
read is immutable or transaction-local: `renewAtStaleHotRead`, the WAIF
property read/write paths, and `writesTouchAnon`. PR against master, not merged.

## State
- Fix committed on perf/1259-store-rlock, PR #1318 (Fixes #1259), not merged.

## Claims checked against origin/master
1. `renewAtStaleHotRead` (`db/store/store_hot_read.go`): confirmed. It takes
   `s.mu.RLock()` before testing `hot[key]`. `hot` comes from
   `hotPropertySet()`, an `atomic.Pointer` load of a map built fresh in
   `publishLocked` and never written after `Store`. `tx.newReads` and
   `tx.propertyReads` are txn fields. Only `liveObjectLocked` needs `s.mu`.
2. `WaifProperty` / `WaifProperties` / `setWaifProperty`
   (`db/store/store_txn_waif.go`): confirmed. Non-direct txns take
   `store.mu.RLock()` before the `tx.waifs[id]` hit in `waifImageLocked`.
   Proof a hit needs no store lock:
   - `tx.waifs` and each `waifTxnImage` are txn fields; StoreTxn is
     single-goroutine (`store_resolve_cache.go:41`, `store_txn.go:130`).
   - `image.base` is a `*types.WaifImage`, documented immutable
     (`types/waif_image.go:13`); its map is only built in `WaifImageAt` /
     `PublishWaifImage` (both clone) and `Value.SetProperty` panics once a
     store owns the WAIF (`types/waif.go:115`).
   - Other goroutines that read `tx.waifs`: `VisitWaifValues` via
     `vm.visitValues` from the GC root capture (`engine/gc_handshake.go`,
     `engine/runtime.go:710-730`), which only walks VMs parked at the GC
     handshake or not running (`TaskRunning` aborts the capture). That
     exclusion is the engine handshake, not `store.mu`, so dropping the RLock
     on a hit changes nothing there.
   - Commit publishes `tx.waifs` images under `store.mu`, but Commit runs on
     the txn's own goroutine.
   - Miss path (`WaifImageAt` + `lazySet`) keeps the RLock as before.
   - Direct txns keep the existing lock (they never use `tx.waifs`).
3. `writesTouchAnon` (`db/store/store_txn_commit.go:18`): confirmed. Every
   anonymous object in `s.anonObjects` has id >= `AnonymousIdentityBase`
   (`AddAnonymous` panics otherwise, `store_core.go:792`; `store_lifecycle.go:55`
   allocates from the anon counter). The issue proposes replacing the
   membership test with the id-range test; that would also send writes to an
   anon-range id that is NOT in `anonObjects` to the exclusive route, a
   behavior change. Instead: return false without the lock when no write id
   is in the anon range; keep the locked membership test otherwise. Exact
   same answer, zero locks on numbered-object commits.

## Change
- `renewAtStaleHotRead`: scan `tx.newReads` against `hot` first; return nil
  with no lock when none is hot. The locked loop is unchanged.
- WAIF: new `cachedWaifImage` / `waifImage`; `WaifProperty`,
  `WaifProperties`, and non-direct `setWaifProperty` use the cached image
  with no lock and take `store.mu.RLock` only for a first read. Direct txns
  keep `store.mu.Lock`.
- `writesTouchAnon`: lock-free return false when no write id is in the
  anonymous range; otherwise the same locked membership scan.

## Measurements (db/store microbenchmarks, Ryzen 5950X, Windows, -32)
CPU load 96-97% (CI runners and other agents; another agent held the bench
lock) for every run. Base and new binaries built from the same tree with the
three source files stashed / unstashed, run interleaved.

| benchmark | base | new |
|---|---|---|
| WaifPropertyParallel (64 cached reads/op) | 2171.5 ns ±2% | 156.4 ns ±7% (-92.8%) |
| RenewAtStaleHotReadNotHot/idle | 28.4 ns ±3% | 1.61 ns ±14% (-94.3%) |
| RenewAtStaleHotReadNotHot/coarse_writer | 182.0 ns ±24% | 1.82 ns ±9% (-99.0%) |
| FindPropertyRenewingNotHot (fresh txn, 8 reads) | 3.36 us ±63% | 3.56 us ±23% (~, p=0.74) |
| TxnPropertyWriteCommit | 10.65 us ±26% | 10.69 us ±22% (~, p=0.90) |
| CommitNumberedWriteParallel | 15.66 us ±38% | 14.86 us ±7% (~, p=0.58) |

B/op and allocs/op unchanged everywhere (CommitNumberedWriteParallel B/op
-1%). The commit-level and fresh-txn benchmarks are within noise at this load.

## Tests
`db/store/store_rlock_test.go` holds `store.mu.Lock()` and requires each
path to finish anyway: the three lock-free tests fail on master ("waited for
store.mu") and pass on the branch. Also covers: stale hot read after a cold
read still renews; WAIF cached write/replace/absent-name/properties results
and isolation until commit; non-WAIF value still E_INVARG; anon-range id not
in anonObjects still answers false; live anon still true.

## Local test runs
- `go test -race ./db/store`: ok. `go test ./builtins`: ok.
- First `go test -race ./engine` hit the default 10 min timeout (602 s, load
  ~96%); rerun with `-timeout 60m`: ok (829 s).
- `go test ./vm`: `TestProfileSeparatesTasksWithTheSameStack` and
  `TestSplicedCallsAndOneCodeTryDoNotAllocate` fail on Windows with identical
  output on unchanged origin/master (detached worktree) and on the branch:
  pre-existing on this machine, not from this change. CI (Linux) is the gate.

## Decisions and why
- Keep semantics exact on every path; only skip the lock where the result is
  provably independent of shared state.
- writesTouchAnon keeps the locked membership scan for anonymous-range ids
  rather than the issue's pure id-range test, which would route an
  anonymous-range id absent from anonObjects to the exclusive path.

## Real workload (TestMongooseRealWorkload, 1p/16p)
Detached worktrees at master and the branch, engine.test.exe built in each,
`files/` copied in, DB `C:/Users/Q/code/barn/mongoose.db.new`, bench lock
held. Six paired runs (1-3 base first, 4-6 branch first), load 73-100%.
Medians: 1p master 39/s, branch 41/s; 16p master 165.5/s, branch 151/s.
Same-binary 16p spread 92-206/s; paired 16p deltas -46, -60, -18, +17, +179,
-12, so the sign is not consistent and this load cannot resolve an effect.
failed=0, uncaught=0 everywhere. Full table in the PR body.

## Surprises
- Anonymous identity exhaustion formerly wrapped the high-water mark into
  numbered space, breaking the invariant used by the lock-free precheck.
  Creation now returns `E_QUOTA` without advancing the publication clock.
  The GC floor remains a conservative lower bound when the range is full.

- Runs 1-3 alone looked like a 16p drop on the branch; runs 4-6 in reverse
  order went the other way. Don't trust a 3-run harness result at this load.

- CI on PR #1318 never started: every check sits "pending" because all eight
  org runners Q-barn-wsl-x64..-08 (and macmini-barn-ci) report offline
  (`gh api orgs/MongooseMoo/actions/runners`), and `wsl -d Debian -- bash -lc
  ...` hangs past 120 s on the workstation (Debian shows Running in
  `wsl -l -v`). Restarting WSL would kill other agents' runs, so it is left to
  the team lead.

## Next step
Verify pinned Elle and protected CI on the repaired PR head once the runner
pool is available.
