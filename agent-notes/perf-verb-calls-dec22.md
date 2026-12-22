<!-- codex-stop: 01a29ca2-a552-76d3-b2aa-ba89fff73238 -->
- [x] Measure verb-to-verb call cost and identify the main work | Evidence: startVerbCallResolved 43.45% cumulative CPU, NewSingletonList 96.42% of sampled allocation bytes in unused, nested_command, one and pass_one.
- [x] Implement and test a worthwhile improvement in the isolated worktree | Evidence: TestVerbLeafParity and TestVerbLeafBoundaries passed with the snapshot benchmarks.
- [x] Compare baseline and candidate with the same inputs | Evidence: benchstat before-vm1.txt after-vm1.txt, ten pairs alternating order, three operations per sample.
- [ ] Push and open a PR if worthwhile
- [ ] Check CI and merge when green

# Goal

Make calls from one Barn verb to another substantially faster.

## State

Profiles and benchmark binaries live under C:/Users/Q/code/barn-verb-evidence-dec22.
The running interpreter can finish pure returns using borrowed arguments after normal
resolution, compilation, depth, player and tracing checks. Recording and Step use real
frames. Limits, finalization roots, errors and unsupported operations use normal dispatch.

## Decisions and why

Use the snapshot VM benchmark because it checks results and includes real calls.
On Windows amd64 with Go 1.27.4, BenchmarkVerbCallShapes/nested_score went from
399.8 to 239.3 ms/op and 35.493 to 7.859 MiB/op. One, two and three arguments
went from 69.74, 86.28 and 101.37 to 30.95, 36.69 and 41.37 ms/op. Each of
those four comparisons had p < 0.001. No significant time change for zero,
nested_command, pass_one or waif. These are VM workloads, not player latency.

## Surprises

PowerShell needs quoted dotted test binary flags here. The original ten-call inner loop
exhausted the benchmark task's one-second budget. Both builds now use three calls,
with 101,000 outer iterations and 303,000 calls to score.

## Next step

Publish the measured improvement and follow PR checks through merge.
