<!-- codex-stop: 01a29b23-9679-7e50-a713-c84e12899dac -->
- [x] Resolve #2430 in an isolated Barn worktree with regression coverage. | Evidence: barn-2430, focused TestWaifQuota and TestMapWaifSize/TestMapFinalization runs passed in db/store, vm and types.
- [ ] Push and open a PR against master closing #2430.
- [ ] Verify green CI, merge with two parents and verify issue closure.

# Goal

Reduce WAIF quota work for list append, indexed list replacement and map updates. Preserve exact limits, transaction dependencies and finalization order.

# State

The size regression first failed with "size 144, want 144, tree built true". Focused tests now pass. BenchmarkWaifQuotaEdits includes the VM handlers and release of the old local. For 1,000 fresh WAIFs, medians of three one-iteration runs on Windows/amd64 were 135.86 to 29.40 ms for append, 131.79 to 33.66 ms for list replacement and 416.05 to 41.61 ms for map insertion.

# Decisions and why

Use transaction-local measurements, share preceding reference blocks and apply a tighter quota across retained occurrences when needed. Removing a WAIF drops the shared chain. A subsequent tighter bound rebuilds membership so the removed WAIF keeps its original bound. Map sizing uses stored entries for ordinary keys. The VM excludes WAIFs already in both queues before sorting candidates.

# Surprises

The existing finalization tests require order and exclude references hidden by exceptional keys.

# Next step

Publish to master through the PR checks and merge queue, then verify issue closure.
