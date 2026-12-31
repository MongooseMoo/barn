<!-- codex-stop: 01a2c820-a325-7210-8f8a-8fdcd7b26218 -->
- [x] Push performance further and repeat the comparison. | Evidence: The 120 s pair after #2698 went from 6,694 failed commands and 7,178 deliveries to zero failed commands and 19,775 deliveries. The candidate completed 39 of 54 sweeps. See below for latency costs and failed cohorts.
- [x] Push the changes and open the goodput PR. | Evidence: https://github.com/MongooseMoo/barn/pull/2699 opened on explore/goodput-dec30 targeting master.
- [ ] Check CI and merge the PR.
- [x] Identify the cause with matched workload comparisons. | Evidence: A failed master run in WSL reproduced all 553 quota failures at the delivery fork. Isolated permit and sweep comparisons, four failing regression cases and the node2 pair below distinguish backlog, sweep cost and command throughput. The fraction of the original slowdown attributable to each is uncertain.
- [x] Fix the verified problems and cover them with regressions. | Evidence: Store, live sweep, command completion and scheduler regressions passed, including 25 repetitions of the admission cases. See the measurements for remaining backlogs and the invalid direct workload.
- [x] Make before/after measurement easy and verify the results. | Evidence: The local and cluster commands ran against the pinned files. The runner emitted medians on valid pairs, retained failures and returned 1 for invalid comparisons.
- [x] Establish the goodput comparison on recent master. | Evidence: Replayed scripts/goodput_series.py on 39 matching points through run 52724176106. The last 20 vs 4 medians were 930 vs 937 commands/s and 93.65 vs 119.74 ms p99 at 16 players.
- [x] Trace changes and failed cohorts, separating evidence from hypotheses. | Evidence: Compared five-sample logs for runs 52717661165 and 52724176106, the quota traceback in 52802525563 and nine earlier failure archives. Traced the queue check and admission rules below.
- [x] Record conclusions and limits. | Evidence: Matched all 195 individual 16-player goodput values in 39 master job logs to their artifacts. The largest separation is in p99.9. The available samples cannot isolate one runtime change.

# Goal

Explore the goodput drop, isolate and repair its causes, simplify repeat measurements, push performance further and merge the PR.

## State

PR #2699 includes the dirty checkout indicator. The committed WSL run at /tmp/gp1230/committed-report/out matches the binary hash in final-report. It recorded 836/s, p99 159.83 ms, p99.9 313.77 ms, 0 failed commands, 17 uncaught, 6,305 completed deliveries, none killed and 297 overdue, of which 294 waited for order. The refreshed PR series 52928601394 started after master run 52921778542 (16 players: 599, 784, 766, 751, 847/s, median 766/s, p50 12.76 ms, p99 109.00 ms, p99.9 1,084.11 ms; one player 427/s). Job 1335 started on node2.

The profiled test merge at /tmp/gp1230/ordered.log and ordered-players16.pprof recorded 621/s with 0 failed commands. Keep profiling separate from rate comparisons. The longest started :_head turn (2136464658) waited 13.662 s. The MOO profile for that task attributed 78.07 ms wall to :_head including 75.22 ms in event_handlers_changed. The lag log task ID refers to handle_lagging_task itself. Across all started :_head turns, engine/turn_ledger.go recorded 100.125 s held and 51.275 s waiting on grants. Totals overlap. The per-turn task profile does not identify one player's full queue or the cause of every wait.

Job 1333, .tmp/gp-park, alternating base/head/head/base on node2, produced 494/619/519/783 successful commands per second at 16 with zero failures. Medians of the two runs per build went from 638.5 to 569/s (-10.9%), p50 16.38 to 20.72 ms, p99 160.44 to 133.17 ms, p99.9 1100.78 to 690.80 ms and overdue deliveries 1768.5 to 315.5. One player went from 387.5 to 343.5/s. None of the 30 attempts at 16 reached the sweep barrier. The two builds did different maintenance work. The client exited while the job was pending. Recovered all four logs and results.json with matching SHA256.

At 16 players directly in WSL for 120 seconds on those binaries, master failed 16,589 commands (1,500 retained quota details), completed 7,336 deliveries and left 4,924 overdue. The branch passed at 640/s with 19,887 deliveries, 956 overdue and 59 attempts to pause, all unsuccessful. The failed master cohort is invalid for speed comparisons. See /tmp/gp1230/sustained-{head,base}.txt.

The default Java 17 could not run the pinned checker (class version 65). The first Java 21 process stopped during seed 412. Both are retained. The rerun in /tmp/gp1230/elle-park21-rerun passed six histories on Temurin 21 with 40 rounds each, 2 reserved retries per seed, 7/12/9 hot renewals and no checker errors.

Matched comparison before the parked-service change in .tmp/gp-rotated on node2, one pair of runs with 1 then 16 players. The two builds used identical fixture pins, profile and settings. No measured command failed on either build.

| Players | Metric | Unchanged master | Fixed |
| --- | --- | ---: | ---: |
| 1 | commands/s | 380 | 430 |
| 16 | commands/s | 676 | 802 |
| 16 | p50 ms | 12.94 | 14.19 |
| 16 | p99 ms | 153.05 | 89.52 |
| 16 | p99.9 ms | 1010.20 | 245.52 |
| 16 | completed delivery forks | 2981 | 6708 |
| 16 | overdue delivery forks | 3020 | 454 |
| 16 | uncaught events | 4 | 36 |
| 16 | deferred sweep service ms | 3711.75 | 0 |

16-player goodput rose 18.6% (1.19 times), overdue deliveries fell 85.0% and p50 rose 9.7%. All 15 sweep requests gave up on the corrected build at 16. This pair does not establish a durable gain or isolate the effect of completed sweeps. The result on this machine is separate from the dedicated series runner.

The final runtime fixes ordinary permits blocked by borrowers, retry wait time charged as execution, a second comparison across players overriding the class weights, and periodic turns monopolized by old backlogs. Deferred GC collects the union of revisions needed by parked readers. During the direct WSL run that failed before the last change, all 1,075 failed commands had quota errors. The next two direct runs had zero command failures and 907 and 959 successful commands/s (median 933/s) with p99.9 245.49 and 193.77 ms. Delivery completions were 6,720 and 7,758 with 576 and 1,183 overdue. None of the 29 attempts reached the sweep barrier. The invalid run supplies no throughput baseline.

Final isolation evidence under /tmp/gp1230/elle-rotated has six true verdicts, no errors, 40 rounds each on seeds 412, 395 and 396, two retry reservations on each seed and 4, 1 and 10 hot renewals respectively. The full suite with deliberately broken controls is separate, described below.

### Earlier comparisons

The local fixes preserve quota enforcement, sweep eligibility, separate input and continuation ranking and command deadlines. Before changing periodic turns, the node2 comparison in .tmp/gp-mixed ran the pinned 1 then 16 workload once per build. All measured commands passed. One player ran at 386 vs 383/s. At 16 players the results were 785 vs 780/s (down 0.6%), p50 12.12 vs 14.44 ms, p99 94.01 vs 103.51 ms, p99.9 958 vs 254.96 ms, completed delivery forks 4,434 vs 5,865 and overdue 2,432 vs 1,046 (down 57%). Uncaught events were 26 vs 44, separate from failed commands. The baseline did 2297.29 ms of sweep service and the corrected build gave up on all 15 attempts in this window. No inference about completed sweep cost from this pair.

In /tmp/gp1230/mixed, both WSL samples on the scheduler before the periodic turn change passed (605 and 596/s with one player, 1044 and 977/s with 16). The 16-player median was 1010.5/s, p99 75.635 ms, p99.9 222.7 ms and 4,485 overdue. Both windows had 15 sweep attempts and none completed. In the first run #249 had 53 delivery completions and 856 overdue. These results do not establish sustained recovery or elimination of quota failures.

The root microbenchmark compares calling patterns on the same build, with 16 parked readers in four groups, 1,024 objects and 4,096 distinct historical roots. Five 300 ms Windows samples had median 3.077379 ms per-reader vs 1.084115 ms union (2.84 times faster), 255 vs 80 allocations. Run with `go test ./db/store -run '^$' -bench '^BenchmarkParkedHistoryRoots$' -benchmem -benchtime=300ms -count=5`.

For a direct comparison from this Windows worktree run `python scripts/bench_goodput.py cluster --node node2 --base ../gp-master-1230 --runs 1`. In WSL use `python3 scripts/bench_goodput.py local --base ../gp-master-1230 --runs 1`. Leave off `--runs 1` for the workflow round count. Use `--diagnose` separately. Both builds use the calling checkout's pinned fixtures and profile.

### Intermediate builds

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

The two baseline samples in /tmp/gp1230/final both failed. The first had a late #2 say, task 2136495838. The second had 553 E_QUOTA failures (533 say and 20 look, all at #5959::_head), with 4,952 overdue. As with the earlier WSL pair, keep these out of the goodput comparison.

Pinned checker evidence in /tmp/gp1230/elle includes 42 manifests, histories, logs and negative witnesses. results.json has 62 records and no errors. 14 histories accepted, 46 deliberate violations rejected, healthy lifecycle passed and damaged lifecycle rejected. Seed 412, 395 and 396 coverage respectively included 12, 6 and 10 hot renewals and 2 retry reservations each. The checker started with the parked history and ordinary permit fixes, before the later accounting and class comparison edits. The scheduler rerun before the periodic turn change under /tmp/gp1230/elle-mixed passed all six healthy verdicts, 40 rounds per seed with 6, 6 and 9 hot renewals and two reserved retries each.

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

The intermediate scheduler comparing total service on both sides ran on node2 in .tmp/gp-final. The 16-player rates were 684 and 735/s, with 2,037 and 1,225 overdue.

Both node2 runs passed with a 16-player median of 709.5/s and p99.9 478.475 ms. A WSL run in /tmp/gp1230/weighted on the same runtime failed 4,024 commands, all quota, with 4,987 deliveries overdue and only 726 dispatched. All 15 sweep attempts gave up. Background admission totaled 19m12.867279s for 2,989 entries. The admission counter for intervening grants reached 76,756. #249 had 616 waiting :_head deliveries with zero slices. The synthetic test with equally busy players does not cover this combination. The second WSL run passed with 906/s and 4,017 overdue. The pair is invalid.

At internal/admission/controller.go line 572, shareWithBackgroundLocked compared the chosen player's total service with another player's input-only or awaited service. In TestWeightedClassesWithCompetingPlayers, 16 players always have both commands and deliveries pending at equal costs. Player 0 saw 376 input turns to 26 background instead of the configured 3 to 1 (README and plans/barn-transaction-scheduling-design.md lines 220–223). Comparing total service on both sides fixed the equal-cost case but failed with mixed costs. With tasks twice as costly for half the players, one got 230 input and 51 background turns. The corrected implementation applies the class weights after principal selection, without comparing principals a second time. That player now gets 210 input and 71 background turns. The busy-player command test still got 374–375 commands per player. The bypass and idle tests passed 25 repetitions.

The WSL command uses Windows Git for drive-letter worktrees because Linux Git reported a nonexistent path containing /C:/ for both Windows checkouts. The runner reads both default levels and rounds from the same Goodput workflow as the pinned files and timing settings.

The two retry-key waits (db/store/store_retry_keys.go lines 153 and 286) call Scope.Idle via engine/task_runtime.go line 250. The execution clock kept running during both waits. TestIdleRetryWaitDoesNotConsumeServiceOrQuantum showed 2.002 seconds billed for 1.002 seconds of service and 1.003 seconds of quantum used for 3 ms of activity. internal/admission/scope.go now moves the segment start ahead by the wait duration. The five idle and pause tests passed 25 times. This change preserves the separate gate wait report.

The new scripts/bench_goodput.py cluster command completed the 16-only node2 comparison on pinned inputs. Before the sweep changes and at #2697 respectively, rates were 559 and 622/s, p99.9 323.82 and 896.66 ms, sweep service 0 and 2624.79 ms, overdue 2453 and 1402. No measured command failed. This separates the large latency spikes from the throughput drop. The WSL history-only profile had 917/s, 263.95 ms p99.9, 472.44 ms sweep service and 4692 overdue. The sweep barrier accounted for 1.17 CPU seconds across the entire profiled process.

Before/after the isolated permit change in WSL, one player moved 60 to 580/s and 16 players moved 1050 to 921/s, p99.9 173.06 to 207.40 ms, overdue 2,564 to 3,073. Neither 16-player run completed a sweep. One pair cannot establish a steady rate. The admission regression independently reproduced at width two. internal/admission/controller.go counted a borrower against an unrelated ordinary slot when it came free. Track running borrowers, limited by standing owners, in grant and release accounting. TestIdleLoanLeavesOtherPermitsAvailable failed before the repair. TestBorrowerCannotLendItsOwnWaitToBackground caught a borrower also counted as waiting. Both and the earlier idle and pause tests passed 25 times.

The parent sample passed at 65 and 925/s, p99.9 184.38 ms and 3,300 overdue, with zero sweep service at 16 players. A merged sweep stopped tasks for 998.71 ms including 361.83 ms history and 538.22 ms anonymous cleanup. engine/gc_handshake.go previously visited every superseded object separately for every parked reader and repeated that walk after hooks. The new store walk visits only the union of served revisions in timestamp order. TestSweepVisitsEachServedRevisionOnce saw four visits for two revisions before the change and passed afterwards. TestDeferredGCSweepKeepsAnonymousThroughHistoricalWaif passed as well.

The two completed samples before the #2697 failure were 836 and 918/s with 16-player p99.9 of 1115.55 and 484.08 ms. Keep them outside the successful series. Scheduled run 52804965552 had no artifact at the 18:19 UTC cutoff. The direct check from the cluster head to node7 failed SSH host verification. No trust settings changed.

The repeat subsequently failed in sample 5 with 2,049 failures, 1,948 say and 101 look. All 1,445 retained details show E_QUOTA (1,296 at #5959::_head, 149 at #410:do_say). Delivery first dispatches 2,149, completed 1,644, killed 496, overdue 4,920. Background admission 6,572 entries in 1,059.25 aggregate seconds. The first four 16-player samples were 853, 764, 775 and 722/s.

The WSL comparison uses /tmp/gp1230, matched fixture hashes, 16 workers, 5s warmup and 30s measurement. First unchanged master sample passed with 651 and 945/s, 891.09 ms p99.9, 2,167 overdue and 2085.95 ms sweep service at 16. A background sound lookup failed but the catalog opened and no measured command failed.

### Periodic turns

Starting directly at 16 players in /tmp/gp1230/direct16 showed 1,075 quota failures (1,033 at #5959::_head, 42 at #410:do_say) with 3,178 delivery tasks overdue. Other queued forks such as do_say count too. The largest measured bypass grew to 46,516 grants. In TestBypassOldBacklogsCannotMonopolizePeriodicTurns two old backlogs took all four periodic turns despite a third principal waiting. Use the later of due and last relevant service for inter-principal age in both AgedOrder and dispatchLocked. The original principal-wide tie break remains. All bypass and lending tests passed 25 times.

### Direct comparison

The two direct 16-player runs are in /tmp/gp1230/rotated.

The first direct 16-player run with periodic rotation finished at 907/s and 245.49 ms p99.9 with zero failures, 6,720 completed deliveries and 576 overdue (565 for #249). The earlier direct run failed 1,075 commands and had 4,257 completions, 3,178 overdue. Max intervening grants since startup went from 46,516 to 15,954. These two windows had 15 sweep attempts each and none completed. In the repeat with rotation, the maximum gap was 21,172 grants.

### Parked service

At engine/task_slice_hooks.go line 74 a sweep stopped the CPU clock but left admission running. TestGCParkDoesNotChargeService measured 1.002 s of service for 2 ms of work and a one-second handshake. Subtract the parked interval from the scope clock just like the idle interval, without lending another permit. This also preserves the quantum on return.

### Retry priority during collection

In /tmp/gp1230/park-diagnose, 14 of 14 sweeps gave up and 542,451 WAIF entries waited with the oldest queued for 220 s. Nine reports included tasks waiting for another retry. At engine/task_slice_hooks.go line 70 the VM ignored the park request for the entire retry, while other writers waited for it. The reserved-retry case of TestGCParkDoesNotChargeService failed to park. Release the advisory key reservation only for a GC handshake, keeping exclusive-gate owners running and preserving validation. Both cases passed 20 repetitions. The private --diagnose log now includes the queue size and recent blocking tasks.

The first 16-player direct run in /tmp/gp1230/release-park reported 847/s, zero command failures, 6,645 completed deliveries and 256 overdue. Five of 14 sweep attempts gave up, 1,920.41 ms of sweep service and 1,990.85 ms stopped. The earlier diagnostic run had extra instrumentation so the two rates do not isolate the fix.

## Next step

In the combined sample, 1,667 overdue :_head forks were charged to player 249. At engine/mongoose_real_bench_test.go line 762 the benchmark labeled the admission principal as programmer. It is the player for these forks (engine/admission.go), while BackgroundQueueOwner uses the programmer. Report the principal, actual queue owner and whether the order blocks a waiting fork separately. Keep the connection ordering of task/order.go intact. The pinned #5959::_head forks _deliver_queued with a zero delay. The earlier diagnostic log showed 21m58s of 23m18s aggregate time waiting for :_head in the held category.

The direct WSL pair against master after #2698 finished. At 16 players over 120 s the combined tree had zero failed commands (667/s), 19,775 completed delivery forks, none killed, 1,668 overdue, 54 sweep attempts, 15 abandoned, 11,063.65 ms stopped. Master failed 6,694 commands (1,500 quota and two timeout details retained), 7,178 completed, 298 killed, 4,868 overdue. This is failure and backlog evidence only. Both tried 18 rooms, setup took 158 vs 59 s. The oldest delivery still waited 98 seconds. Inspect order and task reports for player 249. The updated branch passed all 34 reported checks while the Goodput workflow remained pending.

The same WSL pair recorded master vs candidate p50 11.11 vs 15.44 ms, p99 108.83 vs 220.42 ms and p99.9 1,757.74 vs 503.34 ms. engine/mongoose_real_bench_test.go grouped work by the admission principal but printed programmer. Separate that principal from the queue owner and show order and readier holds. The player and the owner of the delivery verb can differ. Preserve the connection order enforced by engine/task_order.go.

Dedicated series 52920558773 before releasing retry priority passed all five measured samples at 414/s with one player and 828/s with 16 (814, 812, 828, 830, 933 sorted by rate), p50 14.43 ms, p99 86.2 ms, p99.9 238.69 ms. Median overdue 428, all five sweep service totals zero. Master after #2698 is 52921778542. The direct pair is in /tmp/gp1230/longmerge-{head,base}.txt.

Keep the two persistent root traversals distinct. In db/store/store_reachability.go, directory anonymous holders can contribute WAIF roots but do not seed persistent anonymous reachability.

PR #2699 passed 36 checks on the reporting changes. Run 52928601394 on the test merge recorded 811/s at 16 (851,811,803,798,820), p99 177.41 ms, p99.9 376.62 ms, median 6,179 delivered, 252 overdue. Master 766/s, 109 and 1,084.11 ms. One player fell 427 to 275/s (319,254,225,275,275), p99 8.59 to 19.88 ms, 5,033.51 ms stopped. Isolate interruption of guarded retries against gp-before-retry2699, which includes #2698, before merging.

Slurm 1335, .tmp/gp-merge2699/out, base / head at 16 players: 424,502,603 / 489,526,746 per second. Median 502 to 526 (+4.8%), completed 2815 to 3971, overdue 1797 to 197, p99.9 1549.96 to 475.60 ms, p99 226.68 to 302.10 ms. At one player, 325,309,366 / 223,209,275, median 325 to 223 (-31.4%). Median sweep service 0 to 4124.06 ms, p99.9 26.12 to 338.15 ms. All six samples had zero failed commands. First pair one-player retries 117 vs 325 across the runtime. Windows include unrelated work. No per-command attribution. The worker refused an optional direct SSH status query due to a changed host key. No trust changes made. Slurm returned the logs and medians.

The final-report sample built before the report change was committed. scripts/bench_goodput.py:revision recorded the parent revision without distinguishing local edits. Keep the binary hash, mark staged, unstaged or untracked changes with -dirty and check for revision or clean/dirty transitions during compilation. The regression failed with a bare revision and passed after the fix. All six runner tests passed and Windows and WSL marked the changed tree dirty. Repeat from a clean checkout.

The corrected report in /tmp/gp1230/final-report/out/head-1.txt recorded 840/s, 0 failed, 37 uncaught, 6,140 deliveries completed and 540 overdue at 16 players. 537 were order-held for principal 249, queue owner 36. The other three awaited a readier. 89 deliveries for 249 finished, with combined wall 27.419 s including waits. Ten of 14 sweeps succeeded.

The one-player comparison showed 31-36% lower goodput on two hosts. TestExpensiveGCSweepAllowsReservedRetryToFinish failed at interval 1. Amortize only the interruption of retry priority at cheapGCSweep per gcSweepInterval since the last sweep. Ordinary GC requests and quiescent sweep eligibility stay unchanged. A previous 300 ms sweep gives guarded retries a chance to finish for 12 seconds. Repeated unsuccessful handshakes do not extend this period. Both park tests passed 20 repetitions. With #2698 and no retry interruption, /tmp/gp1230/isolated-priority/out/base-1.txt recorded 504/s, zero failures, 15/15 sweeps abandoned. Compare the latest run for both progress and goodput.

The 16-player CPU profile /tmp/gp1230/retry.cpu recorded 672/s, zero failures, 2,485.61 ms stopped and 6 of 15 attempts abandoned. Across setup and measurement, 16.47 CPU seconds sampled under flushDeferredGCBarrier included 7.10 seconds in persistentAnonymousReachability and 6.94 seconds in PersistentWaifRootSet. Both visit WAIF values. Preserve the different root semantics if reducing these scans.
