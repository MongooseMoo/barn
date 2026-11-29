# perf/1260: per-transaction finalizer on BeginSnapshot/Release

## Goal
Fix MongooseMoo/barn#1260: `Store.BeginSnapshot` installs `runtime.SetFinalizer` on every
`*StoreTxn` and `Release` removes it; under parallel load the runtime finalizer lock
dominates CPU. Open a PR against master (no merge).

## State
- Fix committed, PR #1299 open, benchmarks recorded below; CI running.

## Decisions and why
- Issue claims verified on origin/master: `db/store/store_txn.go:234` sets the finalizer on
  every `BeginSnapshot`; `db/store/store_history_gc.go:358` clears it in `release`.
- Fix: delete the finalizer (set and clear). `runtime.AddCleanup` (Go 1.24+, repo is
  go 1.27.1) is not an alternative: it attaches a runtime special record the same way
  (`addspecial`), so it pays the same runtime lock.
- Audit of every production `BeginSnapshot` caller (non-test .go files), each releases
  deterministically:
  - `db/store/store_hot_read.go:297` (renewAtCurrentClock): every refusal releases `next`
    (307, 378, 383, 388); success releases the old `tx` (405).
  - `db/store/store_txn_commit.go:214-215` (CommitAndRenew): old released before the new
    begin; CommitAndRenewCarryingReads goes through it.
  - `engine/call_verb.go:345-346`: `defer func() { ctx.StoreTxn.Release() }()` reads the
    field at exit, so it releases whatever renewal left there.
  - `engine/task_runtime.go:346-347`, `624/634`, `912-913`: each Release precedes the
    re-begin; the txn begun at 634/913 is released by the function-exit defer at
    `task_runtime.go:254-261` (runs on every return and on panic, since the recover
    defer at 239 is registered earlier). Retry replaces the context, and 312-314
    releases the failed attempt's txn first.
  - Renewal callers that store the returned txn (`engine/runtime.go:170`,
    `builtins/store_reads.go:90`, `engine/task_runtime.go:1447`, `vm/op_property.go:242`)
    use CommitAndRenew / renewAtCurrentClock, which release the old txn themselves.
  - Fork clones and direct paths use `DirectTxn()`, which registers no readTS.
  So the comment at `store_history_gc.go:330-335` ("the runtime re-begins/drops txns
  without a Close call in several paths") does not match current code.

- Baseline (master, db/store, `-count=6 -cpu=1,32`, machine load 63% before / 59% after,
  32 logical CPUs, shared with CI runners); raw in scratchpad base1260.txt:
  - BeginRelease -1: 664.8-795.3 ns/op, 944 B/op, 2 allocs/op
  - BeginRelease -32: 1006-1959 ns/op, 944 B/op, 2 allocs/op
  - TxnReadOnlyCommit -1: 2194-4268 ns/op, 2680 B/op, 9 allocs/op; -32: 5023-5360 ns/op
- Change made: removed `runtime.SetFinalizer` set (store_txn.go) and clear (release),
  deleted `finalizeStoreTxnRelease`, rewrote the comments that promised a backstop
  (store_txn.go, store_history_gc.go, engine/task_runtime.go:345). `released atomic.Bool`
  stays: Release must stay idempotent.
- No test relied on the finalizer (grepped every `runtime.GC()` in db/store tests: they
  measure heap or WAIF weak refs, not txn release).
- Leak guard: since nothing now releases a dropped txn, add an engine test asserting
  `ActiveReadTransactions() == 0` after runTask on return, exception, suspend (with and
  without staged writes) and fork, so a missed Release fails tests.

- Leak test added: `engine/snapshot_release_test.go`
  (TestRunTaskLeavesNoReadTransactionRegistered, cases return / write+return /
  exception / suspend / write+suspend / fork). Passes. Verified it detects a leak:
  replacing the Release at `engine/task_runtime.go:259` with a no-op fails all six cases.
- gofmt clean, go vet db/store engine clean, go build ./... ok,
  `go test -race ./db/store` ok.
- Real-workload gate plan: detached worktrees at origin/master and at the branch commit,
  `go test -c` each, run from each worktree's engine/ (the harness does Chdir("..") and
  uses `files/` at the root, so `files/` is copied in), BARN_MONGOOSE_DB pointing at
  `C:/Users/Q/code/barn/mongoose.db.new`, BARN_MONGOOSE_PLAYERS=1,16, 3 runs each,
  alternating, under the bench lock.

- PR #1299 opened (Refs #1260 until the benchmark tables are in).
- `go test -race ./engine` hit the default 10 minute timeout on the loaded workstation
  (CI does not run engine under -race: ci.yml runs -race only for types, db/store, task).
  Rerun with `-timeout 45m`: `ok github.com/MongooseMoo/barn/engine 768.107s`. The suite
  just takes longer than 10 minutes under -race on this machine; nothing hung.
- Measurements (detached worktrees at origin/master and at the branch commit, under the
  bench lock; machine load 80-100% throughout from CI runners and other agents):
  - micro, benchstat `-count=6`: BeginRelease -1 851.9ns -> 524.1ns (-38%), -32 996.4ns ->
    530.2ns (-47%), both p=0.002; B/op 944 and allocs 2 unchanged; TxnReadOnlyCommit no
    significant change (3.180us vs 3.052us, 4.934us vs 4.450us, p>0.2).
  - Real workload, 3 runs each, goodput medians: 1 player base 41/s (31,41,41) vs new
    46/s (52,46,37); 16 players base 146/s (101,150,146) vs new 150/s (303,150,123).
    Absolute numbers are far below the ~200/~420 recorded on an idle machine, so they show
    no regression but cannot size a gain.
  - CPU profile of BeginRelease-32 on the branch: zero finalizer samples. What remains is
    allocation/GC (mallocgc, freeSpan heap lock, gcstopm) for the 944-byte StoreTxn and its
    objects map, plus scheduler idle.
- Acceptance gate in the issue (<180 ns/op) is not met. Getting there needs the txn not
  to be heap-allocated per begin (pooling). That is a lifecycle design change: released
  txns stay referenced from task.Context.StoreTxn and are Released again (e.g.
  `engine/task_runtime.go:624` then the exit defer at 259), so a pooled txn could be
  reused while a stale pointer still releases it. Not done here; PR says Refs #1260.

## Surprises
- With one worker (`-cpu=1`) BeginRelease already costs ~700 ns, so the finalizer cost
  is not only contention.

## Next step
Watch PR #1299 CI to green. Remaining issue work (pooling/allocation) needs Q's approval of
a txn ownership design.
