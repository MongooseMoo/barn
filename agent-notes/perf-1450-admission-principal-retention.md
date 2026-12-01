<!-- codex-stop: 01a22d51-a0ab-7c20-a9e5-397c07e781da -->
- [x] Select one outstanding Barn performance issue | Evidence: GitHub issue #1450 is OPEN, and master scans the historical principal map in `settleLocked`
- [x] Fix admission principal retention and completion scaling | Evidence: four focused `TestPrincipalRetirement` cases passed, including cancel, a return with debt, and reclamation across watermark advances
- [x] Verify admission behavior and the performance change | Evidence: ten alternating samples per build measured 150075.5 ns/op to 420.5 ns/op at 10000 historical principals and 429.6 ns/op to 389.7 ns/op at zero, at 5 allocs/op on both builds
- [ ] Publish one dedicated PR and verify its checks

# Admission principal retention and completion scaling

## Goal

Fully solve Barn issue #1450 in its own PR against `master` and verify PR checks. The PR stays open for review.

## State

- The latest master goodput run measured median 651 commands/s and 140.54 ms p99 with 16 players. Issue #969 recorded 352 commands/s and 288.7 ms. These runs document current and historical results, without attributing the difference to a particular change. The old alert is not the basis for this PR.
- Issue #1450 is open and the open PR list has no matching change. `engine/admission.go` supplies player and effective programmer object IDs to the same controller for input and background work. On master, `internal/admission/controller.go` inserts a principal on enqueue, never removes it, and traverses every retained identity under `c.mu` on each completion and preemption.
- The original checkout has unrelated edits. The isolated checkout is `C:/Users/Q/code/barn-1450-admission-ledgers`, on `perf/1450-admission-principal-retention` from the fetched remote branch.
- The focused tests on the original controller failed with 100 retained historical identities, two retained ledgers after the watermark advanced, and an unused ledger retained after cancel. All four tests passed with the fix.
- `BenchmarkPrincipalSettlement` seeds and settles distinct identities before timing enqueue and finish for a returning principal. On Windows amd64, Go 1.27.1 and one Go scheduler core, benchstat compared 10 alternating samples per build. The medians at 0, 1000 and 10000 historical principals were 429.6 to 389.7 ns/op, 14165.0 to 388.6 ns/op, and 150075.5 to 420.5 ns/op. All cases stayed at 344 B/op and 5 allocs/op. The source benchmark is in `internal/admission/principal_retirement_test.go`.

## Decisions and why

- Choose #1450 because both ordinary input and background execution use the affected controller, and historical identities increase both retained state and serialized work. The measured results from #401 and #1235 predate changes to the dispatch and property memo paths. The current Mongoose throughput impact of #1450 is unmeasured.
- Compute the settlement minimum over active and queued principals. When a principal becomes idle, reclaim its state once its principal-level debt is covered by the watermark. Recheck retained debt when the watermark advances. Exact scheduling while debt remains outstanding, queued cancellation, atomic preemption and readmission, pause semantics, and weighted classes require coverage. Document the tie and estimate initialization behavior on a fully retired identity's return.
- Keep only one covered ledger, the most recent eligible completion, for reuse. Immediate eviction added a map insertion and deletion to each serial request and raised the zero-history benchmark. Reusing the covered ledger retains its estimates and class state. An older reclaimed identity returns at the current watermark with the initial estimate and tie state of a new principal. A heap preserves outstanding idle debt, with amortized reclamation as the watermark advances.

## Surprises

- Dropping every idle principal immediately would forgive service debt while a different active principal holds the watermark down. A separate scan of all idle identities on every settlement would preserve the main scaling problem. Reclaiming only the principal that just settled would strand the others once the watermark advances.
- Scope readmissions are deliberately non-cancellable and are queued before settling the preempted grant. An ordinary canceled waiter can still make its principal idle. Both paths must agree with the active-principal set.

## Next step

Publish the isolated branch as one PR for #1450. Follow required CI and retain the pinned Elle evidence, including healthy observations and negative controls.
