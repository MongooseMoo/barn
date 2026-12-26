<!-- codex-stop: 01a2afc3-ded2-7183-a288-95c79bf05411 -->
- [x] Restore direct calls and learn reuse independently by call site | Evidence: TestBuiltinMemoDirectBatch, TestBuiltinMemoMixedSites and TestBuiltinMemoPolicyEviction passed
- [x] Check correctness, cost of misses, recurring and mixed inputs against earlier builds | Evidence: 18 runs matched 60 probes each, .tmp/final-paired and .tmp/run-final
- [x] Commit, push and open a PR | Evidence: https://github.com/MongooseMoo/barn/pull/2627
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
measure builtin dispatch.

Ran all six orderings of three Linux builds on the same CPU, using five
interleaved repeats per run. Each of the 18 runs matched all 60 Toast
results. A separate fresh bench_differ run also matched all 60. Times
below are medians of six run medians in milliseconds. The first column
uses the code before PR 2622 on these dynamic inputs.

Workload         Before 2622    Previous cache    Adaptive
sin_cycle             86.21             72.57       65.77
sin_unique            86.56             95.65       74.01
abs_unique            57.45             57.76       48.10
list_cycle           519.68             40.73       42.92
list_unique          506.65            528.97      548.59
match_cycle          235.20             72.17       72.63
match_unique         260.02            267.32      255.23
reverse_cycle        434.86             33.62       36.56
dynamic_cycle         56.06             58.33       59.96
sin_mixed             88.75             97.91       70.98
list_mixed           545.99            527.74      298.90
reverse_phase         47.88             51.75       53.42

Mixed sin and listappend improved versus the previous cache (p = 0.002
each). Unique listappend was numerically slower (p = 0.699). The uncached
abs control also improved, so these are whole-loop measurements and do
not isolate how much came from memoization. CI Elle evidence in .tmp/elle-pr
has 14 true and one passed for healthy cases, 46 false and one rejected
for injected faults. Seed 412 exercised all five dispatch paths.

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

The first adaptive build lost equal(l, l) to Toast. Six rotating samples
of seven repeats each gave 74.21 ms before PR 2617, 78.42 ms with PR 2622,
79.18 ms with the first adaptive build and 76.66 ms on Toast. The list
already retains a successful strict self-comparison at builtins/types.go:372.
TestBuiltinMemoSelfComparison failed at builtins/memo_test.go:93 because
the execution cache duplicated that work. Route list self-comparisons to
the builtin and let the site learn to bypass. Keep the native NaN check
and reuse for comparisons of different storage.

With the list fix the same alternating measurements gave 72.91, 76.02,
73.77 and 76.28 ms respectively. No significant difference versus the
first build (p = 0.310). All 345 probes on 69 original rows matched, with
30 gains over Toast and no losses versus the full pre-2617 baseline. The
12 varied workloads also matched. Cycling reverse took 32.42 ms against
26.90 ms with PR 2622 (p = 0.041). A separate comparison of eight samples
each produced 31.63 vs 27.92 ms (p = 0.234). The first focused check used
a stale count of seven for thirteen probes. Derive keys from actual inputs.
Ordinary dispatch looked up the same site twice at builtins/memo.go:176
and 190. Bind the selected implementation once per site and use the same
admission helper for batch, unary and ordinary calls. Focused VM and
builtin tests passed with that change.

The single lookup still copied a full Result twice through the generated
method value wrapper. Cycling reverse measured 34.73 vs 31.68 ms with the
previous cache. Removing the wrapper gave 33.75 vs 31.83 ms, slower in all
eight paired runs. Returning values via a second API took 31.84 vs
28.32 ms and was discarded. In a VM profile of the same reverse workload
lookup accounted for 0.90 s of 11.82 s, including 0.34 s of Value.Identical.
Probe all four slots for shared storage before walking collections, and
bind the cache body once without the wrapper. Alternating eight samples
of 17 calls to the workload per binary produced 31.32 ms vs 30.63 ms
(p = 0.721). Four pairs were faster and four slower. All 12 VM benchmark
workloads ran successfully, along with the targeted VM and builtin tests.

In the broader comparison, 30 original rows crossed ahead and value_bytes
fell behind. Phase-changing reverse remained slow even after suppressing
unchanged storage (42.66 vs 37.28 ms). The original implementation returns
one-byte strings as-is at builtins/lists.go:468. Avoid retaining unchanged
storage, use native unary dispatch for reverse and let value_bytes compute
the size directly only when StoreTxn.ValueBytes would use types.ValueBytes
at db/store/store_txn_waif.go:448. Preserve transaction reads for WAIFs.

TestBuiltinMemoNativeCollections and focused VM tests passed. All 18
alternating runs matched all 28 probes each. Against the pre-2617 build,
value_bytes took 50.06 vs 86.71 ms, reverse_cycle 24.03 vs 323.19 ms,
reverse_phase 40.79 vs 42.79 ms and dynamic_cycle 51.41 vs 57.62 ms.
The last two differences were inconclusive (p = 0.937 and 1.000).

Using the general argument lookup for native floats moved round, sqrt,
trunc and atan behind Toast in the 69-row run. Restore direct comparison
of register values before deep comparison. Only scalar floats can skip
both the recursive comparison and retention checks. TestBuiltinMemoDispatch
checks signed zero and cross-dispatch reuse. The focused tests passed.

# Next step
Run broad comparisons and check all workflows on the new revision.
Follow PR 2627 through CI and the merge queue.
