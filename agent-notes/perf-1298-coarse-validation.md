# perf-1298: validate before beforeCoarse in coarse builtins

## Goal
Fix #1298: coarse builtins call beforeCoarse() before argument/permission
validation, so failing calls take the exclusive commitGate and flush staged
topology. Error codes and their order must match Toast exactly. Validation
that reads mutable state must stay inside the coarse section (team lead's
constraint).

## State
Issue claims verified against the worktree base (origin/master):
- beforeCoarse is the first statement of builtinRenumber
  (builtins/objects_misc.go:11), builtinChparent
  (builtins/objects_hierarchy.go:122), builtinChparents (:243),
  builtinRecreate (:639), builtinAddVerb (builtins/verbs.go:281),
  builtinSetVerbInfo (:433), builtinSetVerbArgs (:498). Confirmed.
- beforeCoarse (builtins/store_reads.go:58) calls beginIrreversible, which
  calls ctx.BeforeIrreversibleEffect (engine/task_runtime.go:396): acquires
  the exclusive commit gate and runs renewUnderGate
  (engine/task_runtime.go:1441, CommitAndRenewCarryingReads: validates the
  read set so far, publishes staged writes, renews the view under the gate).
  Then flushStagedBeforeCoarse flushes staged topology and marks the task
  live-mutated. Confirmed: a failing call pays both.
- create/recycle (builtins/objects.go:244, :524) do run their permission
  and validity checks on the snapshot before beforeCoarse. Confirmed.

Some checks in these builtins read the LIVE store, not the transaction:
store.HasDescendant (chparent/chparents E_RECMOVE), store.LowestFreeID
(renumber), store.Recreate. Those are untracked and must stay after
beforeCoarse.

Tests: builtins/coarse_validation_test.go. TestFailingCoarseBuiltinsDoNotCrossBoundary
(20 failing calls across the seven builtins: E_ARGS, E_TYPE, E_INVARG,
E_PERM, E_RECMOVE, E_VERBNF) fails on base: every case returns the right
error but crosses the boundary once, marks the task live-mutated, and
flushes the staged create. The success and abort tests pass on base.
verbMetadataTxnTestContext/addTxnObject now take testing.TB so the
benchmarks can use them.

Toast order checked: bf_renumber (server.cc:2425) is valid → E_INVARG,
then wizard → E_PERM; Barn matches. bf_recreate (objects.cc:463) differs
from Barn: min 2 args, no wizard-only rule, E_INVARG/E_PERM/E_QUOTA order.
That divergence predates this issue and is out of scope; Barn's order is
kept unchanged.

Baseline (base code, CPU load 100% before, 93% after; shared machine),
`go test ./builtins -run '^$' -bench CoarseBuiltin -benchmem -count=6`:
- BenchmarkFailingCoarseBuiltin (non-wizard chparent E_PERM, one staged
  create): 105-156 µs/op, 178100 B/op, 46 allocs/op.
- BenchmarkSucceedingCoarseBuiltin (wizard set_verb_args no-op rewrite):
  8.8-14.4 µs/op, 3760 B/op, 23 allocs/op.
Raw: scratchpad bench1298-base.txt.

## Decisions and why
- Asked the lead (one message) to choose between: (1) validate once on the
  snapshot before beforeCoarse, as create/recycle do; (2) snapshot pre-check
  returning only errors, then re-check after beforeCoarse, which keeps the
  "inside the coarse section" constraint exactly but runs the checks twice
  on success. Awaiting answer. Option (1) is implemented in the worktree
  (uncommitted) so it can be measured; option (2) would add a second call
  of the same checks after beforeCoarse.
- Option (1) as built: beforeCoarse moved, unchanged otherwise, to just
  before the first live-store read or mutation. renumber: after the wizard
  check, before store.LowestFreeID. recreate: after the argument type
  checks, before store.Recreate (all its checks are pure). chparent and
  chparents: after authorizeParentChange, before the E_RECMOVE check,
  because store.HasDescendant reads the live store and the duplicate and
  property-conflict checks come after E_RECMOVE in Toast's order. So a
  failing E_RECMOVE or property-conflict call still crosses. Replacing
  HasDescendant with tx.HasAncestor is not a drop-in: HasDescendant walks
  `children` only (not anonymous children), HasAncestor walks parents, so an
  anonymous child given as the new parent would change from crossing and
  continuing to E_RECMOVE. Left as is. add_verb, set_verb_info,
  set_verb_args: every check reads the task's view, so beforeCoarse goes
  right before the store mutation.
- Every later use of the transaction calls readTxn(ctx) again after
  beforeCoarse (chparents' `tx :=` and renumber's `tx :=` are both below the
  new call), so a renewed transaction is picked up.

After option (1) (load 97% before, 100% after), benchstat vs baseline:
- Failing: 119.9 µs ±30% → 10.93 µs ±29% (-90.9%, p=0.002);
  173.9 KiB → 4.1 KiB; 46 → 28 allocs.
- Succeeding: 9.96 µs ±45% → 10.23 µs ±16% (~, p=0.937); B/op and allocs
  identical.
`go test ./builtins -count=1` passes.

Revocation test (issue acceptance item 2):
TestCoarseBuiltinPermissionRevokedBeforeBoundaryRetries. For add_verb and
chparent (the object's write flag) and set_verb_args (the verb's write bit),
the revocation is committed inside the boundary hook, and the hook then runs
CommitAndRenewCarryingReads the way engine/task_runtime.go:396 does. The
renewal fails validation, so the call returns FlowAbortAttempt and the live
store is unchanged. That shows the checks made before the gate are in the
read set the boundary validates.

Committed option (1) on perf/1298-coarse-validation. Real-workload harness
(all runs PASS, failed=0 uncaught=0, load before runs 68-100%):
- 1 player, 6 runs each: base 35,47,50,44,49,40 /s (median 45.5); head
  40,59,41,51,40,44 /s (median 42.5); means 44.2 vs 45.8. Noise.
- 16 players, 3 runs each: base 201,178,289 /s (median 201); head
  161,294,310 /s (median 294). Abort 17-22% both.
Harness setup: detached worktrees barn-perf-1298-base (origin/master) and
barn-perf-1298-head, script scratchpad harness1298.sh, output in scratchpad
harness1298/.

- Lead's decision (citing Kung & Robinson 1979, p.215 and p.220): option
  (1). Lead also asked that, when the boundary's renewal finds stale reads
  and the attempt cannot re-run, the builtin re-run its checks after the
  gate and act on that result, and that create and recycle get the same
  treatment. Not built, because that re-check would read the same stale
  snapshot. On a validation failure, CommitAndRenewCarryingReads returns the
  same txn unrenewed (db/store/store_txn_commit.go:53-55), and
  renewUnderGate keeps ctx.StoreTxn when it errors
  (engine/task_runtime.go:1443-1446). A re-run of the checks through
  readTxn would see the stale view and give the same answer. The base code
  ran its checks after beforeCoarse on that same stale view, so option (1)
  behaves exactly as base does in this case. A fresh re-check would need a
  new store mechanism: a view renewed under the gate without publishing,
  that keeps the staged writes. That is a design change, so it was reported
  to the lead instead of being built.

## Surprises
- In the boundary hook, a renewal that fails validation when the attempt
  cannot re-run (retry budget spent, or the standalone hook path in
  engine/call_verb.go:361) returns false, so the builtin proceeds on the
  stale view. Snapshot reads made before beforeCoarse are therefore only
  guaranteed fresh when the renewal succeeded; this is why the lead's
  constraint (mutable-state validation inside the coarse section) matters.

## Next step
PR opened against master (see the PR for #1298). Open question for the lead:
the non-rerunnable stale-renewal case (Decisions) needs a store design if it
is to be fixed; it is unchanged from master.
