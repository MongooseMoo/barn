<!-- codex-stop: 01a2c5c2-c2ad-7673-9175-ed59a25ecf66 -->
- [x] Remove the iteration shortcut in #2691 and reproduce the cost with real operations | Evidence: no-shortcut, 56/56 matches, index 99.42 vs 21.83 ms, nested 134.29 vs 29.93 ms.
- [x] Profile the shared property reads, writes, name and indexed assignment paths | Evidence: /tmp/barn2688/before-ops CPU and memory profiles. Push 9.31% flat, WriteLocalProperty 19.20% cumulative, newSliceList2 90.05% of allocated bytes.
- [x] Improve ordinary operations with observable intermediate values and changing inputs | Evidence: TestDerivedMatchesCanonical checks readbacks, dynamic names, changing receivers, while-loop aliases, nested and deep edits. Focused VM and store runs passed.
- [x] Verify access counts, fallback behavior, permissions and transaction semantics | Evidence: counts-2 Go instrumented eval, focused canonical VM, private slot, owner change, restoration conflict, retained versions and quota tests.
- [x] Match or beat Toast for all eight issue rows, with matching values | Evidence: /tmp/barn2688/run-6/report.md, seven interleaved repeats, 56/56 matches, 0.61 to 0.84 times Toast medians.
- [ ] Commit, push and open the corrective PR
- [ ] Green CI including isolation, merge and verify

# Goal
Fix the cost of doing the work in #2688. Q asked to fix it properly and keep pursuing promising optimizations.

# State
Removed the property range plan. Reuse the private staged slot until a structural edit or clone, and decode one assignment independently of control flow. Each edit produces a new immutable list. The first page allocator reduced nested allocations from 200047 to 13280 per 100k assignments, but increased bytes, so the current version packs more headers and accounts for quota while copying. Run-5 matched 40/40 with eight faster medians, nested only 29.01 vs 29.33 ms.

# Decisions and why
1. Remove the property range plan and establish unbatched profiles and counts.
2. Trace ordinary instruction dispatch, transaction lookup, permission checks, staging, list copies and quota checks. Keep each access and the ability to observe every write.
3. Measure each path, continue on misses and cover varying inputs and immediate readback.
4. Use the same WSL fixture, reference binary and seven-repeat differential corpus. Check per-operation execution separately from wall time.
5. Open the PR only after meeting the target, then follow checks and queue through merge.

# Surprises
The first assignment implementation still missed six medians. Avoiding stack transfers and decoding the ordinary induction step once brought run-2 to four wins. All 40 returned values matched. Remaining ratios were 1.61 nested, 1.30 index, 1.28 saved_change and 1.03 added_write. The second CPU profile points to slot replacement, identity comparisons and the list edit itself. A draft single-slot optimization gave the wrong insertion position for larger keys. Restricted it to replacement before testing.

# Next step
Open the corrective PR and follow checks and merge queue through verified merge. Preserve the Elle evidence.

## Seven-repeat medians
The same scripts/bench_properties.txt corpus, private copies of Test.db, Debian release oracle and bench_differ.py. In-MOO eval, excluding scheduler and MVCC commit. The unbatched baseline is the original interpreter after removing the range shortcut.

| Workload | Barn baseline ms | Barn ms | Toast ms |
| --- | ---: | ---: | ---: |
| saved_read | 16.21 | 9.90 | 16.26 |
| saved_same | 58.47 | 12.94 | 17.99 |
| saved_change | 49.66 | 14.76 | 17.80 |
| name | 46.44 | 11.02 | 15.93 |
| added_write | 56.90 | 11.91 | 16.17 |
| added_read | 54.29 | 9.78 | 15.41 |
| index | 99.42 | 17.54 | 24.12 |
| nested | 134.29 | 26.35 | 31.29 |

## Execution counts
Built an atomic Go coverage executable separately. Subtracted an empty range with the same setup and cleanup (initialized x in both inputs for read-only rows). Each read workload executed 586 ordinary + 199414 read-site loads. Same-value and newly defined writes each executed one resolved + 199999 staged writes. Saved changes added 200000 writes. Names executed 391 ordinary + 199609 cached writes. Index and nested each added one resolved + 99999 staged writes. List edit totals were 99609 + 391 and 199216 + 784 respectively. Control transcripts and raw counters are in /tmp/barn2688/counts-2. The size-three regression caught an unnecessary fallback for unscanned lists. Resolve the finalization proof before declining.
