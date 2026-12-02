# Issue 1295

## Goal

Measure ordinary list range reads, range assignments and literal construction, and reduce confirmed allocation and metadata work without changing values, quotas or checkpoint behavior.

## State

The VM currently builds range-assignment results by appending each retained and replacement element into an empty slice, then scans the result for quota and finalizer metadata. An ordinary 1,000-element fixture at 2,000 assignments used 119.3 MB and 35,073 allocations; the existing 1M small-assignment workload used about 392.3 MB and 9,008,822 allocations. Range reads copy per element and fail to carry a known clean finalizer state. A two-element literal used 500,903 allocations per 100,000 iterations. Keep compiler output and checkpoint layout intact.

## Decisions

Use an exact-size destination for range assignment and bulk-copy the retained and replacement spans. Keep overlapping spans when descending endpoints previously duplicated elements. For a disjoint removal that is shorter than the retained portions, reuse already-cached base bytes and subtract removed bytes. Otherwise sum the retained portions directly. Preserve clean and tainted proofs where possible, and defer a new scan when removal could have eliminated the only reference.

Range reads use the existing bulk copy. Reuse a cached clean proof without scanning a cold source that may be much larger than the selected slice. Construct singleton literals directly and store the two-element append result in one allocation. Keep each bytecode instruction, tick, quota check and checkpoint layout in place. The independent #1392 branch introduces the same bounded suffix helper in the same function. The combined implementation keeps that helper and both test sets.

## Surprises

The request's speed target concerns one specific benchmark. The large and medium range improvements provide separate evidence. Toast timing is unavailable here: the installed Debian oracle failed to start even the file probe with `execvpe(/usr/bin/stat) failed: I/O error`. The pull request will reference #1295 and leave its larger performance targets open.

## Verification

Twelve alternating baseline/final Windows samples, one CPU: list_range_set_1M 732.1 to 520.1 ms, 374.1 to 290.2 MiB and 9.009M to 3.009M allocations. The bounded 1,000-element assignment workload moved from 61.41 to 20.66 ms, 113.78 to 47.42 MiB and 35,073 to 9,071 allocations over 2,000 operations including construction and literals. Medium read and write were 17.05 to 13.67 ms and 85.82 to 26.10 ms. Pair and five-element literals took 33.08 to 27.87 ms and 90.39 to 84.48 ms. Control list append and index assignment timings showed no significant change. The final profile attributes 98.81% of sampled allocations in list_range_set_1M to the singleton, pair and range-result allocations. The small-assignment target of a 2.5× speedup remains open.

Ten race-enabled repetitions passed the value, overlap, alias, byte quota and metadata regressions in both packages. The explicitly reconciled #1637 source tree passed the same focused tests plus both suffix tests. Raw inputs, profiles and benchmark output are in `G:/barn-sol-campaign/evidence/1295`.

## Next step

Hosted build/unit checks found TestMayHoldFinalizableDerivedFromUnscannedSource. The copied slice must carry an immediate clean proof even when the source metadata is cold. Resolve the copied slice in that case, keeping a short slice from scanning the entire source. Re-run the old check plus the new focused test, then publish the repair and follow exact-head CI.

## Small replacement revisit

`ReplaceListRange` already returns the existing replacement for zero retained elements, including results of size zero through two. The original one-million assignment loop always retains one element and inserts a pair, so its size-three result already uses one contiguous allocation. Retained-element results of size one or two still take separate header and backing allocations. Measure a small bounded path that preserves the full result metadata and never resolves a cold source's discarded elements.

Keep the pair-only path. Reuse the immutable pair constructor and resolve byte size and finalizable status only from the result. Twelve alternating one-CPU samples of an ordinary VM range replacement producing pairs moved from 301.2k to 201.2k allocations per 100,000 operations (−33.20%, p < 0.001) at unchanged 16.83 MiB, and 40.10 to 38.97 ms. The singleton trial saved allocations but increased allocated bytes 11.04% without a significant time gain, so it was removed. Whole replacements continue reusing the original replacement.

The original 1M loop measured 523.1 to 511.4 ms (p=0.045), with unchanged 3.009M allocations because it produces size three. The remaining target is still open. Medium assignment and index assignment showed no significant change. The initial pair literal holdout showed +2.43% (p=0.024); a fresh 16-pair comparison with five iterations per sample measured 28.27 to 29.17 ms (p=0.119), with identical allocations and bytes. The raw runs remain under the evidence directory. Neither the VM call nor suffix helper changed, so #1637's different VM range-end work is unaffected.

Ten race-enabled repetitions passed focused types and VM regression selection (`types 2.171s`, `vm 2.633s`). The new cases cover cold clean and reference-bearing results, insert and suffix branches, overlapping prefix/suffix, cached byte count, and immutable result and source aliases.
