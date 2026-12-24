<!-- codex-stop: 01a29b33-a7b4-7693-a0f5-ff9ebbb697fb -->
- [x] Resolve #2433 in a worktree and verify repeated writes. | Evidence: TestWaifWriteReusesClassWithoutReadingOverride failed on the baseline and passed after the fix. TestSwapWaifProperty and TestWaifRepeatedReadKeepsCurrentOverrideAndClassMetadata passed.
- [ ] Push and open a PR against master.
- [ ] Check CI including Elle, merge when green and verify closure.

# Goal

Resolve MongooseMoo/barn #2433 in isolation, then publish and merge the green PR with commit history intact.

# State

The VM uses SwapWaifProperty to release only a previous instance override. Both reads and writes reuse the snapshot class resolution. The 300,000-write VM benchmark checked the final value of 300000. Median time over five single-iteration Windows/amd64 runs went from 176.99 to 111.10 ms. The 100,000-read medians went from 5.52 to 5.60 ms for overrides and 5.49 to 5.58 ms for defaults.

# Decisions and why

Share the transaction's existing class memo across reads and writes. Return the prior override from the store write so the VM can release it without a second read. Compare the same snapshot VM workload before and after.

# Surprises

PR #2440 landed during measurement. Its quota tests use the existing error-only setter, which shares the same implementation.

# Next step

Publish and follow PR CI and the master merge queue.
