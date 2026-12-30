<!-- codex-stop: 01a2c5c2-c2ad-7673-9175-ed59a25ecf66 -->
- [x] Remove the iteration shortcut in #2691 and reproduce the cost with real operations | Evidence: no-shortcut, 56/56 matches, index 99.42 vs 21.83 ms, nested 134.29 vs 29.93 ms.
- [x] Profile the shared property reads, writes, name and indexed assignment paths | Evidence: /tmp/barn2688/before-ops CPU and memory profiles. Push 9.31% flat, WriteLocalProperty 19.20% cumulative, newSliceList2 90.05% of allocated bytes.
- [ ] Improve ordinary operations with observable intermediate values and changing inputs
- [ ] Verify access counts, fallback behavior, permissions and transaction semantics
- [ ] Match or beat Toast for all eight issue rows, with matching values
- [ ] Commit, push and open the corrective PR
- [ ] Green CI including isolation, merge and verify

# Goal
Fix the cost of doing the work in #2688. Q asked to fix it properly and keep pursuing promising optimizations.

# State
Removed the property range plan and restored the original dispatch and store files. Retained the restoration and canonical interpreter tests. Extended BenchmarkPropertyWrite to profile all affected operations and immediate readback.

# Decisions and why
1. Remove the property range plan and establish unbatched profiles and counts.
2. Trace ordinary instruction dispatch, transaction lookup, permission checks, staging, list copies and quota checks. Keep each access and the ability to observe every write.
3. Measure each path, continue on misses and cover varying inputs and immediate readback.
4. Use the same WSL fixture, reference binary and seven-repeat differential corpus. Check per-operation execution separately from wall time.
5. Open the PR only after meeting the target, then follow checks and queue through merge.

# Surprises
None on this branch yet.

# Next step
Make private property updates reuse staged records, reduce store and VM redispatch, fuse single assignments and measure. Preserve fallback for shared storage, permissions, errors and checkpoints.
