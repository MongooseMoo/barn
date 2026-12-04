<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Optimize the eval source join and the line lookup and verify behavior. | Evidence: Both compatibility tests passed before and after. Focused benchmarks measured large reductions in eval allocations and earlier-offset lookup time.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1492 eval source join and bytecode line lookup

## Goal

Avoid repeated allocation joining eval source and avoid scanning the entire suffix of a program's line table when resolving a low instruction offset.

## State

The VM registry's variadic string `eval` calls `joinLines`, which adds the separator and line with separate string appends. Profiling, traceback, task line-number sync, and fork metadata call `Program.LineForIP`, which scans `LineInfo` backward. The compiler records nondecreasing `StartIP` based on code length and fork extraction preserves that order while rebasing. Legacy checkpoint restore replaces the stored bytecode and line table with the current compiled program, so it uses the same ordering invariant.

## Decisions and why

Use `strings.Join` for the eval path. Search for the first line entry with a strictly greater offset, preserving the current last-entry choice for duplicate instruction positions and zero before the first entry.

## Next step

Both focused compatibility tests passed before and after. With 4,096 source entries, first and middle lookup changed from about 2,180 and 1,099 ns to about 15 ns, with zero allocations. The preserved direct tail check increased from about 2.2 to 3.6 ns. The real registry eval case used 1,024 source arguments and a warm compiler cache. It improved from 12.6–14.9 ms and 2,058–2,059 allocs to 0.197–0.268 ms and 13 allocs, with roughly 13.4 MB reduced to 90.5 KB per call. Publish the branch and monitor checks. The separate coverage PR #1359 touches adjacent bytecode metadata but does not implement this lookup change.
