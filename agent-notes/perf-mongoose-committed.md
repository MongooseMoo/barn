<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Measure committed commands without scheduling an acknowledgement task. | Evidence: Debian dec16/base-native-a, 32 players, 806 completions, 789 committed, 17 aborted, zero unknown, two home timeouts. Cohort invalid. The test file passed all 29 cases.
- [x] Trace ready task delays and test scheduler changes for #2297. | Evidence: 2297-scheduled-a identified all 221 probes. Deferral intervals summed to 248.349 s for admission, 105.066 s for capacity, 36.634 s held, 0.197 s due, zero for lane. 220 commits, one abort, no unknowns, 12.8/s with 15004.06 ms p99. PR #2310.
- [x] Measure the suspension and call-site changes for #2299. | Evidence: PR #2307 paired writer median 17828.5 to 10695.5 ns, two hot receivers retained. 2299-resident.log measured 294/s with zero failed vs base-resident.log 299/s with two failed. CI isolation results include 12 true and 42 negative verdicts, seed 396 suspend 481 and verb_memo 543.
- [x] Verify parallel publication and resolution cache behavior for #2298. | Evidence: PR #2309 held a shared barrier while 32 mixed updates completed. Both memo paths hit 100/100 after unrelated changes. 2298-native-a reported 733 commits, 17 aborts and one home timeout, invalid.
- [x] Verify property projection and conflict behavior for #2301. | Evidence: PR #2311 repeated runs covered four sets of 300 concurrent pairs. Correcting the whole-list control to consume the numeric index restored the negative verdict. Run 49931661868 reports 12 healthy true and 43 fault false, seed 396 parallel 855, verb memo 540, suspend 481.
- [x] Verify the read-only and snapshot lifetime work for #2300. | Evidence: PR #2312 median read-only 245.8 to 148.3 ns and renewal 380.1 to 227.7 ns, five zero allocation cases, five race runs and 13 expected pinned verdicts.
- [ ] Publish separate PRs, verify checks and merge beneficial changes.
- [x] Compare matched gameplay, command outcomes and delays against baseline and Toast. | Evidence: Base and individual changes measured on verified1835. The single-level pair32-post run on verified2322 passed both validity checks. Barn 259 commits, 3 aborts, 7.5/s, p99 18.659 s vs Toast 168 commits, 2 aborts, 5.1/s, p99 17.172 s. Both zero unknown and zero missing. Multi-level and native misses retained separately.

# Goal
Measure and improve normal Mongoose command throughput under background load. Preserve command ordering, isolation and conformance. Keep production on its current executable.

## State
PRs #2308, #2307, #2310, #2312 and #2311 merged with their checked heads as second parents. The combined test tree and #2309 with the last merge conflict resolved match in every implementation file, including the two independent WAIF controls and both verb cache fields. Local evidence is in Debian under /tmp/barn-capacity-1216/dec16 and CI archives under C:/Users/Q/barn-work/barn-dec16-evidence.

Two 64-player censuses printed all 228 and 399 keys with zero overflow. Before the change to task-local command records, #56.feature_task was the sole conflict for 68 of 523 lost commits. The later run had no losses on that property among 283 lost commits. See conflicts2352 and conflicts2359. These are separate checkpoints with different background work.

### Matched TCP commands

These are 32 distinct players, pre-existing in each checkpoint. Both servers ran in Debian, isolated from outbound traffic, on fresh copies of the same Mongoose checkpoint with the sound catalog. The Toast binary used the mongoose branch. The scheduled protocol measures through a completion marker. It classifies actual task outcomes separately. Each command mix uses 35% look, 30% say, 10% inventory, 10% who and 15% home. The 15-second submission window is followed by drain. Unknown outcomes and transport failures were zero in each row.

| UTC checkpoint | Build | Commits | Aborts | Commits/s | Median ms | p99 ms |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 23:22 | Toast | 168 | 2 | 5.1 | 2494.68 | 17171.76 |
| 23:22 | Barn combined | 259 | 3 | 7.5 | 2359.32 | 18658.51 |
| 23:52 | Toast | 175 | 1 | 6.0 | 2461.73 | 10895.40 |
| 23:52 | Barn before | 279 | 3 | 15.7 | 2118.41 | 7321.22 |
| 23:52 | Barn combined | 264 | 3 | 13.9 | 1573.61 | 13605.04 |

The 23:52 comparison does not establish an overall Barn speedup. The combined build beat Toast on throughput with worse tail latency. #2032 and #2 exhausted their tick budgets during movement, and #1948 hit the permission check in #23706:tell. On the original build #249 and #2032 ran out of ticks. The 23:22 combined run had one movement budget failure and two permissions failures. The multilevel comparison on 23:22 stopped during Toast control login. Keep it separate from the successful single-level comparisons.

In the independent native protocol the next command waits for all root task outcomes and a socket bracket. No scheduled marker is required. Both 23:52 builds missed one home completion, invalidating their rates. Earlier 18:35 control and individual builds also had misses. In the 23:22 combined capture, 61,759,799 of 91,296,689 sampled MOO ticks ran through say, with 26,864,610 under water_crossing. Task 2141310031 in population2322 spent 7.876 s waiting for capacity and 5.939 s waiting for admission on its second dispatch.

### Capacity

The 00:03 checkpoint includes the roster, speech, clothing and task-local command record changes. The resident harness creates distinct synthetic players and rooms with initialized sessions and a 15-second deadline. One outstanding command per player, zero think time, a fresh process per level and no TCP transport. All five runs failed. Latency covers successful completions only. Peak memory includes startup. Logs and MOO profiles are under population0003.

| Players | Successes / submitted | Say / who failures | Unsettled | Successes/s | p50 / p99 ms | Drain s | Peak KiB |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 64 | 3642 / 3662 | 20 / 0 | 1 | 236 | 43.64 / 840.55 | 0.46 | 7552532 |
| 128 | 3442 / 3543 | 101 / 0 | 13 | 216 | 33.89 / 1836.25 | 0.96 | 7283148 |
| 256 | 1735 / 1887 | 152 / 0 | 6 | 100 | 80.19 / 14482.13 | 2.33 | 7313312 |
| 512 | 1783 / 2195 | 253 / 159 | 69 | 86 | 106.94 / 14731.93 | 5.68 | 8309708 |
| 1000 | 2139 / 3062 | 657 / 266 | 176 | 93 | 851.34 / 14537.35 | 8.08 | 9938700 |

For 64 through 1000 the earlier population2322 runs missed 35/65/161/375/940 and population2348 missed 43/98/173/441/917. The workloads share host resources with CI. Different simulated worlds and run-to-run variation preclude causal claims from these series alone. In the 23:59 run at 64, 31 of 4396 commands failed.


## Decisions and why
Keep the paired terminal protocol unchanged. For Barn alone, drive the next request from completion of the physical command including its root tasks. Use the same mix, distinct players and both outbound restrictions on disposable copies. Compare in individual worktrees against the same engine control. Use the independent integrated gameplay run for verification. Reject speedups from missing outcomes.

## Surprises
The local 18:59 copy was deleted as an archived duplicate. The 18:35 checkpoint and catalog are retained in Debian. The December 6 CI fixture removed during the archive cleanup was restored to its pinned digest. The subsequent Toast checkpoint checks passed.

## Next step
Verify final CI and the queue merge of #2309. Continue measuring actual commanded movement and speech deadlines.
