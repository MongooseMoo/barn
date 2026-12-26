<!-- codex-stop: 01a2afc3-ded2-7183-a288-95c79bf05411 -->
- [x] Restore direct calls and learn reuse independently by call site | Evidence: TestBuiltinMemoDirectBatch, TestBuiltinMemoMixedSites and TestBuiltinMemoPolicyEviction passed
- [ ] Check correctness, cost of misses, recurring and mixed inputs against earlier builds
- [ ] Commit, push and open a PR
- [ ] Merge after green CI

# Goal
Keep useful builtin memoization while avoiding the cost on changing inputs.

# State
The adaptive revision switches to direct calls after repeated misses.
All 60 probes matched across 12 result-consuming workloads. The mixed-site
test passed after separating filling from read-only probing. The 15-sample
Go benchmarks compared identical dispatch with caching on and off. On
Windows amd64, benchstat found no significant slowdown on changing sin,
listappend or match (p = 0.054, 0.174 and 0.894). The four-value cycles
took 35.78%, 97.10% and 90.08% less time respectively. These figures
measure builtin dispatch. Rotating three server binaries is underway.

# Decisions and why
Keep exact results shared within one execution. Separate the decision to
probe from the result key. Compare the same workloads on the direct path,
the previous memo and the adaptive path. Keep up to sixteen recent policies
per execution. Each hit offsets one native scalar miss or four general
misses as a cost heuristic. After four misses stop replacing entries and
after eight bypass for 255 decisions (one per admitted batch or ordinary
call). The underlying four shared results still require an exact key.

# Surprises
The earlier uncached control varied too. The magnitude attributable to
memoization alone is unresolved. TestBuiltinMemoMixedSites exposed mutual
eviction at vm/derived_test.go:318. Both sites evaluated all 96 inputs
because the shared FIFO lost the recurring keys before their first hit.
TestBuiltinMemoPolicyEviction at builtins/memo_test.go:213 caught a live
batch updating a new occupant's counters. Replace the pointer at eviction
so admitted calls keep the original policy until the batch ends.

# Next step
Publish the change and follow the final comparison and CI to merge.
