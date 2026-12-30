<!-- codex-stop: 01a2c820-a325-7210-8f8a-8fdcd7b26218 -->
- [ ] Identify the cause with matched workload comparisons.
- [ ] Fix the verified problems and cover them with regressions.
- [x] Make before/after measurement easy and verify the results. | Evidence: The local and cluster commands ran against the pinned files. The runner emitted medians on valid pairs, retained failures and returned 1 for invalid comparisons.
- [x] Establish the goodput comparison on recent master. | Evidence: Replayed scripts/goodput_series.py on 39 matching points through run 52724176106. The last 20 vs 4 medians were 930 vs 937 commands/s and 93.65 vs 119.74 ms p99 at 16 players.
- [x] Trace changes and failed cohorts, separating evidence from hypotheses. | Evidence: Compared five-sample logs for runs 52717661165 and 52724176106, the quota traceback in 52802525563 and nine earlier failure archives. Traced the queue check and admission rules below.
- [x] Record conclusions and limits. | Evidence: Matched all 195 individual 16-player goodput values in 39 master job logs to their artifacts. The largest separation is in p99.9. The available samples cannot isolate one runtime change.

# Goal

Explore the goodput drop, isolate and repair its causes, and simplify repeat measurements.

## State

The first mixed pair on node2 measured base 336 and 529/s, head 360 and 560/s, p99.9 845.64 vs 517.27 ms and 2,009 vs 1,543 deliveries overdue at 16. The WSL pair in /tmp/gp1230/paired is invalid. The baseline had one late who at the 10-second deadline (task 2136496050) and the head passed at 442 and 640/s. A separate checker was active in WSL. No medians were printed and the runner exited 1. Both comparisons use the first two repairs. Keep the later service accounting measurement distinct.

The late flush path in engine/mongoose_real_bench_test.go line 385 omitted the task timeline. The completion test reproduced the missing detail and passed after the change. Use --diagnose to enable the existing timeline and turn probes. The harness now reports total stopped time and time reaching the sweep barrier from PauseReport, in addition to the service timer which starts after the retained history scan in engine/waif_lifecycle.go. All 31 parser and 5 runner tests passed.

The two alternating pairs in .tmp/gp-repair had no measured failures. The first two repairs alone on node2 took the 16-player median from 663 to 568.5/s (down 14.3%), p99.9 from 770.485 to 592.925 ms and overdue deliveries from 3041.5 to 1705.5. Baseline rates were 529 and 797/s.

After also correcting retry charges, before the class-share repair, both WSL head samples in /tmp/gp1230/final were invalid. They had 567 and 1,157 command failures, 4,947 and 4,925 overdue, p99.9 312.98 and 365.77 ms and stopped time 401.05 and 475.64 ms. All 567 and 1,139 retained traces showed E_QUOTA, with 18 more suppressed in the second run. Count each reason before truncation, including other failures.

At #2695, median 16-player goodput fell 18% from the preceding measured runtime and 26.3% from the median of the prior ten successful points (999.5/s). Median p99.9 grew 3.57 times from the preceding runtime and 5.14 times from those ten (205.865 ms). Across all 38 earlier matching points the highest median p99.9 was 700.64 ms. The one-player rate increased 5.66 times from #2693. This is the in-process Mongoose workload. It does not measure production traffic.

The #2696 latency warning reproduced. The four points were #2691, #2692, #2693 and #2695. Their 16-player rates were 975, 997, 899 and 737/s. One player went from 76 to 430/s across the last pair. #2694 only changed a test. #2697 only changed scripts/bench_httpd.py.

The dedicated cluster-goodput-1 runner used the Dec 24 dump and Nov 9 catalog, GOGC 400, 5 seconds warmup and 30 seconds measured per level. The commands are look, say, inventory, who and home. Goodput counts successful commands divided by elapsed time including drain. The same runtime runs one player first and then 16 (engine/mongoose_real_bench_test.go lines 1033, 1425, 1572, 1627–1629 and 1726). The starting state for the second level can differ when one player makes much faster progress.

| Merge | Workflow run | 1 player /s | 16 players /s | 16 p50 ms | 16 p99 ms | 16 p99.9 ms |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| #2690 | 52702959268 | 70 | 1008 | 11.57 | 89.25 | 180.12 |
| #2691 | 52705556361 | 69 | 975 | 11.60 | 119.53 | 203.35 |
| #2692 | 52714622075 | 75 | 997 | 10.92 | 95.88 | 196.06 |
| #2693 | 52717661165 | 76 | 899 | 11.61 | 136.90 | 296.23 |
| #2695 | 52724176106 | 430 | 737 | 13.56 | 119.95 | 1058.80 |

Each cell is a median over five samples. The workflow artifact leaves out p99.9, which comes from the harness log (pick(0.999) at engine/mongoose_real_bench_test.go line 1750). In the ten successful jobs immediately preceding #2695, starting at 52426788850, all 50 individual 16-player p99.9 values were 154.05–477.46 ms. The five at #2695 were 1083.52, 1271.60, 563.92, 1058.80 and 824.63 ms. The rate ranges overlap (730–1057 at #2693 and 689–932 at #2695).

## Decisions and why

Use the remote master history because local master has diverged. Keep failures separate.

The alarm uses p99 at 16, p50 at one and 16-player goodput (scripts/goodput_series.py lines 49–53 and 104–144). The p99 rank probability at its chosen split was 0.00885. #2691 added property batching and #2692 removed it. The split cannot identify which change caused a slowdown. The later #2695 changed admission, WAIF appends and cleanup, and which waiting VMs count as parked for a sweep. The HTTP page benchmark in the PR measures a different workload.

## Surprises

The WSL baseline in /tmp/gp1230/final also had one failed command, this time #2 say, task 2136495838, timeout after synchronous return. Both runs had 1 then 16 players. Do not credit a late result or use either pair for a goodput delta. Current master did not retain a timeline in either report.

Pinned checker evidence in /tmp/gp1230/elle includes 42 manifests, histories, logs and negative witnesses. results.json has 62 records and no errors. 14 histories accepted, 46 deliberate violations rejected, healthy lifecycle passed and damaged lifecycle rejected. Seed 412, 395 and 396 coverage respectively included 12, 6 and 10 hot renewals and 2 retry reservations each. The checker started with the parked history and ordinary permit fixes, before the later accounting and class comparison edits.

In run 52802525563 sample 3 all 56 failures (53 say, 3 look) raised E_QUOTA at #5959::_head line 4, reached from _enqueue line 28. The pinned dump puts the delivery fork there. At the end 4,878 such forks were overdue. The 899/s failed cohort is invalid. Private evidence stays on the cluster.

All 56 stacks name the same programmer. The pinned dump has no individual override and the server limit is 5,000. engine/task_runtime.go lines 896–900 rejects a fork when the programmer has no queue slot. engine/task_manager.go lines 321–361 and engine/queued_index.go lines 78–86 count waiting forks plus other eligible queued work. The overdue count at window end is a different measure. The previous eight saved failures with 16-player data had 224–1,746 overdue delivery forks. The ninth failed before such a result. These are selected failures, unsuitable as a throughput baseline.

The scheduler charges a player's forks to that player (engine/admission.go lines 35–51). At least 4,407 overdue delivery forks in the twelve printed groups had Command false. #2695 lets inputs and awaited work borrow a slot while an active task waits for retry keys. At the normal limit ordinary delivery forks cannot use those slots, including through the periodic turn selection (db/store/store_retry_keys.go lines 150–157 and 285–287, internal/admission/scope.go lines 125–140, internal/admission/controller.go lines 53, 538–540 and 603–616). The earlier failing run 52361299054 logged 20.38 s aggregate one-player input admission wait and the new one logged 32.725 ms. The corresponding 16-player background data and the credit rule make admission worth isolating. These counters describe overlapping waits. The failed sample also logged 985.91 ms deferred sweep service and 258 conflicts in 63,371 attempts. No time-aligned profiles or per-task timelines tie a specific wait to successful runs' tails.

The three Dec 28 failed 16-player samples and the Dec 30 failure give some context for the backlog. Background admission totals overlap across tasks. The mean is total divided by measured entries, not the time any one command waited.

| Failed run | Background entries | Total seconds | Mean ms | Delivery first dispatches | Overdue deliveries |
| --- | ---: | ---: | ---: | ---: | ---: |
| 52347689248 | 16026 | 1047.22 | 65.3 | 5215 | 388 |
| 52357920604 | 20596 | 1049.14 | 50.9 | 6589 | 755 |
| 52361299054 | 21140 | 1059.01 | 50.1 | 6948 | 860 |
| 52802525563 | 10626 | 968.23 | 91.1 | 2988 | 4878 |

## Repairs and comparisons

First node2 observation with all runtime changes was 437/s and 684/s with 16-player p99.9 472.14 ms, 4,555 completed deliveries, 2,037 overdue and no failed commands. Preserve both samples before comparing medians.

Both node2 runs passed with a 16-player median of 709.5/s and p99.9 478.475 ms. A WSL run in /tmp/gp1230/weighted on the same runtime failed 4,024 commands, all quota, with 4,987 deliveries overdue and only 726 dispatched. All 15 sweep attempts gave up. Background admission totaled 19m12.867279s for 2,989 entries. The admission counter for intervening grants reached 76,756. #249 had 616 waiting :_head deliveries with zero slices. The synthetic test with equally busy players does not cover this combination.

At internal/admission/controller.go line 572, shareWithBackgroundLocked compared the chosen player's total service with another player's input-only or awaited service. In TestWeightedClassesWithCompetingPlayers, 16 players always have both commands and deliveries pending at equal costs. Player 0 saw 376 input turns to 26 background instead of the configured 3 to 1 (README and plans/barn-transaction-scheduling-design.md lines 220–223). Comparing total service on both sides fixed the equal-cost case but failed with mixed costs. With tasks twice as costly for half the players, one got 230 input and 51 background turns. The corrected implementation applies the class weights after principal selection, without comparing principals a second time. That player now gets 210 input and 71 background turns. The busy-player command test still got 374–375 commands per player. The bypass and idle tests passed 25 repetitions.

The WSL command uses Windows Git for drive-letter worktrees because Linux Git reported a nonexistent path containing /C:/ for both Windows checkouts. The runner reads both default levels and rounds from the same Goodput workflow as the pinned files and timing settings.

The two retry-key waits (db/store/store_retry_keys.go lines 153 and 286) call Scope.Idle via engine/task_runtime.go line 250. The execution clock kept running during both waits. TestIdleRetryWaitDoesNotConsumeServiceOrQuantum showed 2.002 seconds billed for 1.002 seconds of service and 1.003 seconds of quantum used for 3 ms of activity. internal/admission/scope.go now moves the segment start ahead by the wait duration. The five idle and pause tests passed 25 times. This change preserves the separate gate wait report.

The new scripts/bench_goodput.py cluster command completed the 16-only node2 comparison on pinned inputs. Before the sweep changes and at #2697 respectively, rates were 559 and 622/s, p99.9 323.82 and 896.66 ms, sweep service 0 and 2624.79 ms, overdue 2453 and 1402. No measured command failed. This separates the large latency spikes from the throughput drop. The WSL history-only profile had 917/s, 263.95 ms p99.9, 472.44 ms sweep service and 4692 overdue. The sweep barrier accounted for 1.17 CPU seconds across the entire profiled process.

Before/after the isolated permit change in WSL, one player moved 60 to 580/s and 16 players moved 1050 to 921/s, p99.9 173.06 to 207.40 ms, overdue 2,564 to 3,073. Neither 16-player run completed a sweep. One pair cannot establish a steady rate. The admission regression independently reproduced at width two. internal/admission/controller.go counted a borrower against an unrelated ordinary slot when it came free. Track running borrowers, limited by standing owners, in grant and release accounting. TestIdleLoanLeavesOtherPermitsAvailable failed before the repair. TestBorrowerCannotLendItsOwnWaitToBackground caught a borrower also counted as waiting. Both and the earlier idle and pause tests passed 25 times.

The parent sample passed at 65 and 925/s, p99.9 184.38 ms and 3,300 overdue, with zero sweep service at 16 players. A merged sweep stopped tasks for 998.71 ms including 361.83 ms history and 538.22 ms anonymous cleanup. engine/gc_handshake.go previously visited every superseded object separately for every parked reader and repeated that walk after hooks. The new store walk visits only the union of served revisions in timestamp order. TestSweepVisitsEachServedRevisionOnce saw four visits for two revisions before the change and passed afterwards. TestDeferredGCSweepKeepsAnonymousThroughHistoricalWaif passed as well.

The two completed samples before the #2697 failure were 836 and 918/s with 16-player p99.9 of 1115.55 and 484.08 ms. Keep them outside the successful series. Scheduled run 52804965552 had no artifact at the 18:19 UTC cutoff. The direct check from the cluster head to node7 failed SSH host verification. No trust settings changed.

The repeat subsequently failed in sample 5 with 2,049 failures, 1,948 say and 101 look. All 1,445 retained details show E_QUOTA (1,296 at #5959::_head, 149 at #410:do_say). Delivery first dispatches 2,149, completed 1,644, killed 496, overdue 4,920. Background admission 6,572 entries in 1,059.25 aggregate seconds. The first four 16-player samples were 853, 764, 775 and 722/s.

The WSL comparison uses /tmp/gp1230, matched fixture hashes, 16 workers, 5s warmup and 30s measurement. First merged sample passed with 651 and 945/s, 891.09 ms p99.9, 2,167 overdue and 2085.95 ms sweep service at 16. A background sound lookup failed but the catalog opened and no measured command failed.

## Next step

Compare the correction for mixed service costs on node2 and WSL against the recorded failures.
