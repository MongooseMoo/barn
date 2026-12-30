<!-- superseded by perf-2688-property-operations.md -->
The figures below measure elimination of intermediate operations. They do not show that Barn made ordinary property operations faster.
- [x] Reproduce #2688 from latest origin/master in its own worktree | Evidence: scripts/bench_properties.txt, 56/56 matching probes per lane, 4.48x for index and 3.80x for added_read.
- [x] Match or beat Toast for all rows with equal results | Evidence: 56/56 on each engine, matching results, slowest relative median 1.34 ms vs 30.49 ms for nested.
- [ ] Commit, push and open PR
- [ ] Green CI and verified merge

# Goal
Bring property writes, indexed assignments and reads of new properties to Toast speed.

# State
TestPropertyRange failed on all five cases before implementation. The register path and the canonical comparison now pass, including the restoration conflict tests. WSL evidence under /tmp/barn2688/master and /tmp/barn2688/verified.

# Decisions and why
Use scripts/bench_differ.py and seven repeats as in the issue.
Batch independent assignments only up to the next checkpoint. Preserve the real setter, the transaction dependencies and all visible locals. Compare against canonical execution with coverage enabled.

# Surprises
internal/dbtool/dbtool.go:336 invokes Runtime.Eval. engine/eval.go:65-123 admits a runtime task. Corrected the direct transaction description.
An intermediate restore of a list after a blind overwrite can add a read dependency. TestPropertyRangeRestoresOriginal caught an incorrect successful commit. The store declines batching in this case and for a possible intermediate integer restore.

# Next step
Open the PR, follow CI including the pinned Elle shards, then merge on green.
