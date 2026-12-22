<!-- codex-stop: 01a29b6b-c6c4-7c10-b392-9c42efbd4682 -->
- [x] Reproduce prepend cost and add regressions. | Evidence: The baseline copied 500,499 previous bytes in 1,001 steps, lost the cached count on a Unicode prepend and failed TestRegisterPrepend.
- [x] Implement geometric growth at both ends with immutable aliases and symmetric character counting. | Evidence: The growth, branch, character count and concurrent writer tests passed under the race detector.
- [x] Batch eligible prepends in the VM while preserving interpreter boundaries. | Evidence: TestRegisterPrepend and TestDerivedMatchesCanonical passed under the race detector across tick budgets and quotas.
- [ ] Verify concurrent use under the race detector, scaling through 100,000 operations and both engines on the original workload.
- [ ] Commit the follow-up locally in its own worktree.

# Goal

Make repeated prepends linear in the number of bytes built and eliminate intermediate values inside eligible range batches.

## State

StrAppend now claims unused bytes at either end. The register loop recognizes terminal right self-add from ordinary addition followed by a store and fills its private prefix backwards.

## Decisions and why

Preserve exact size for a first concatenation. Claim unused space outside published byte ranges. Use the existing register loop and its quota, tick and publication boundaries.

## Surprises

The shared two-ended buffer would have added metadata to one-off concatenations. Exact-size values now carry their history in the presence of data and need no atomic boundaries until growth.

## Next step

Compare the committed code with the baseline on private fixture copies using scripts/bench_differ.py.
