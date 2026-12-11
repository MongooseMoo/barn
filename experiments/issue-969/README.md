# Goodput-series regression in #969

The archived series reproduces the 16-player alarm. A controlled comparison on the same Mongoose fixture identified scheduler mutex contention from scanning far-future tasks and measured the improvement from #968. Later points on the same fixture no longer meet the original alarm criterion, although their median p99 remains higher than the original baseline.

## Original alarm

[Report 44785865438](https://github.com/MongooseMoo/barn/actions/runs/44785865438) combines 20 baseline points and three post-split points. The remaining five earlier points are preserved in [the CSV](goodput-points.csv). At each point, the Go harness ran 1 and 16 players five times, with 5 seconds of warm-up and a 30-second measured interval per run. The workflow admitted runs at a one-minute load below 8. The archived accepted runs had zero failed commands. The published rates and the number of runs are available, while the exact submitted command counts are absent from the public summaries.

- Checkpoint `mongoose.db.new.2026-11-12T0055` SHA-256 `626bd284a498ce862b97eaad73edabdc8c057e2ac68b698aacee386f938f25e7`.
- Sound catalog `sound.sqlite.2026-11-09T2239` SHA-256 `0fcdc8d7f909d3e57a801ec1089b69c86fb390b4dc1d85331e25e68e00639318`.

| Window | Points × runs | 16-player median commands/s | Median of point p99 (ms) |
|---|---:|---:|---:|
| Original baseline | 20 × 5 | 581 | 116.475 |
| Original post-split | 3 × 5 | 352 | 288.72 |
| Latest matched low-load points in the recovered series | 3 × 5 | 764 | 130.39 |

Run [44681412406](https://github.com/MongooseMoo/barn/actions/runs/44681412406) reported 193 commands/s at p99 379.21 ms and run [44730492076](https://github.com/MongooseMoo/barn/actions/runs/44730492076) reported 352 at 288.72 ms. They measured the same revision, `123b5ba9`. Run 44785865438 measured `1f9ffbed`, which already contained the scheduler fix, at 419 commands/s and p99 248.13 ms. All three had initial and post-run load samples below 8. Those boundary samples leave within-run machine load unknown. The last baseline point measured `d7b63dae`. The workflow and harness had no net changes across that measured source range, but too many revisions went unmeasured to establish which one first exposed the regression.

## Scheduler evidence

In the old scheduler, `NextWake`, `blockedReadiersLocked` and `readyLocked` traversed queues and the catalog while holding the shared scheduler mutex, acquiring individual task locks even for delayed tasks that could not run. The same-fixture profile found the scheduler mutex held for 2.3–3 seconds per five seconds during delayed fork bursts. In the six matched runs from [the #968 investigation](../../agent-notes/perf-scheduler-scan-under-lock.md), 16-player rates rose from 221, 223 and 203 to 423, 436 and 433 commands/s after bypassing far-future tasks. One-player rates rose from 48, 46 and 49 to 79, 73 and 73. Each run reported zero failed commands.

The #968 regression test timed out on `123b5ba9` while the scheduler waited on a delayed fork's lock. The same test exited 0 on `1f9ffbed`. A single-threaded Windows check called `NextWake` against identical delayed-task catalogs, keeping the earliest-wake assertion in both revisions. With 1,024 forks, the old/fixed/fixed/old order returned 86.11, 9.32, 9.66 and 88.55 microseconds per call. At one fork the four results were 101.3, 95.03, 92.65 and 99.28 nanoseconds. This isolates the scan cost. The TCP results above measure its workload impact.

## Later same-fixture observations

The latest three points in the recovered November 25–December 6 range with initial and every stored post-run load sample below 8 are all from the same December revision, `a5765b89`. Across the original baseline and those 15 later runs, replaying the original detector reports no regression. Its rule requires at least 10% deterioration and a one-sided rank-test p-value below .01. The original p99 comparison gave p=.000565; the later comparison gave p=.09825. Throughput recovered to 31.5% above the original baseline, with p99 11.9% above baseline. The original detection window retains every original accepted point, including ones with post-run load above 8. The CSV records the stricter later selection and the sampled boundary loads for audit.
