<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Recover the exact alert, inputs and source range | Evidence: report 44785865438 and the 28 original workflow points
- [x] Identify and measure the cause of the reported regression | Evidence: #968 same-fixture matched comparison and historical scheduler tests
- [x] Record evidence and draft the resolution | Evidence: experiments/issue-969/README.md and goodput-points.csv

## Goal

Explain or fix the historical goodput-series regression in #969.

## State

Recovered the original Goodput-series alarm and measured the relevant scheduler fix. The old scheduler test exited 1 because it waited on a far-future fork, and the fixed revision exited 0. With 1,024 delayed tasks, identical Windows microbenchmarks measured about 86–89 microseconds per wake lookup before #968 and 9.3–9.7 microseconds afterward. The matched Mongoose runs from #968 explain the measured throughput impact.

## Decisions and why

Use the source report and its own cohort inputs. Keep #396 and #427 evidence independent.

## Surprises

The alarm run's artifact is available and is the third post-split point, not the point that introduced the drop. The first two post-split points measured the same commit. The 28 artifacts reproduce the detector's 20-point before window and three-point after window: 581 to 352 commands/s and 116.475 to 288.72 ms p99. The post-split points all used the same November checkpoint and sound catalog, and their recorded load boundaries were below 8.

## Next step

Coordinator publication. Latest three same-fixture points with all observed loads below 8 had medians of 764 commands/s and 130.39 ms p99. Replaying the original detector against the original baseline and those points yields zero alarms. Tail latency remains 11.9% above the original baseline. The original series does not pinpoint a triggering revision.

## PR draft

**Title** Document the #969 Mongoose goodput regression and recovery

Reproduce the original alarm from all 28 archived points and preserve the measured inputs, per-run rates and load boundaries. Link the same-fixture scheduler comparison for #968 and verify the delayed-fork lock regression on both sides of the fix. On three later points from the same fixture, the 16-player median recovered to 764 commands/s with 130.39 ms p99. The original detector reports zero alarms on that comparison.

Closes #969.
