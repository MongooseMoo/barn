# fix/campaign-1494 (PR #1554)

## Goal
PR #1554 ("Handle cancellation at irreversible commit gates", closes #1494) passes once merged with current master. Merge-queue run 47255569519 failed `TestStandaloneHookCanceledAtIrreversibleBoundary` (engine/irreversible_effect_boundary_test.go:150: "canceled hook did not discard its staged fork: [2]").

## State
- Merged origin/master into the PR branch (clean). The test failed deterministically on the merge (30/30).
- Fix in engine/call_verb.go; the test passes 20/20 with and without -race. gofmt, go vet ./..., go build ./..., go test ./engine ./task ./server and go test -race ./engine pass.

## Decisions and why
- Cause: `callVerbWithArgstr` set `t.Context` only for sweep-owned hooks. For a standalone hook `CreateForkedTask` (engine/task_factory.go:327-337) then found no parent transaction and published the child's task row at once (`queueTask(t, true)`). Master's d3fb24d8 ("Discard speculative fork work during task panic recovery") made `discardCreatedForks` (engine/task_runtime.go:1646) skip any child whose row is published, so the canceled hook's discard left the fork alive.
- Fix: set `t.Context = ctx` for every hook ownership, right after the hook context is built. The fork row is then staged in the hook's transaction, published by its commit and discarded with it, as runTask and sweep hooks already do. Not done by removing the published-row skip: that skip is d3fb24d8's guarantee for forks a commit already published.

## Surprises
- The local branch `fix/campaign-1494` was stale (pointed at 5638afa3); reset to origin/fix/campaign-1494 before merging.

## Next step
Push, queue merge, watch checks.
