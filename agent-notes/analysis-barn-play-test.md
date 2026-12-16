<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Explain the reported first-response gap and the limits of attribution. | Evidence: Reported timings below and the wake, retry and gate paths.
- [x] Trace command ordering and both compatibility gaps and give a repair plan. | Evidence: Barn source, WSL Toast source and read-only Mongoose verb inspection below.

- [x] Restore recycled slot visibility and Mongoose selection semantics. | Evidence: Stock Toast and Barn each passed five managed checks including restart. Mongoose Toast and Barn each passed four including the WAIF class case. Both runs include admission and use outbound-off profiles.
- [x] Measure physics contention and command timing and address reproduced faults. | Evidence: The no-catalog final-off run recorded 30 replies, median 655.43 ms and p90 2266.71 ms, versus six replies in on3. Tail latency remains high.
- [x] Check movement order and task budget failures on disposable data. | Evidence: final-off moved to #66111, #4442, #66111, #4442 at 6.717, 9.942, 21.899, 23.867 s. Task 1137810594 hit its tick budget in #9655:thermal_network_exchange line 150.
- [x] Enable and exercise Windows spellcheck. | Evidence: Restricted-PATH Windows package returned {1, 0, 1, 0} through the two actual callers for house and zqxzzq.
- [x] Commit and publish the play-test work in a PR and identify further lag reductions. | Evidence: PR #2284 on analysis/barn-play-test. The timing and retry breakdown below separates completed input from successful movement.

# Goal

Implement the repairs from Daiverd's 19:36Z play test, with localhost and outbound disabled. Publish the play-test work in a pull request and identify opportunities to reduce remaining lag.

# State

PR #2284 contains the play-test work. CI shard 3 reported two failures in renumber_owner_reads.yaml. The store chose a newly recycled #2 over checkpoint hole #1. A single numeric scan now serves selection and renumbering, removing the runtime-only list and its mutex. Stock Toast and Barn passed the three cases plus admission. Mongoose Toast and Barn passed the expanded WAIF selection check including renumber. All 32 PR checks passed on the allocation repair before the input handoff change.

For future latency work, the final-sound census counted 51130146 ticks after detection of superseded reads on losing attempts, or 46% of wasted ticks. This is a count-only opportunity, not a time saving. The four @go tasks lost 15 attempts and discarded 24619165 ticks.

Local fixes on analysis/barn-play-test. The source checkpoint and Daiverd's logs were unavailable here. All play measurements below are from a disposable copy of mongoose.db.new.2026-12-15T2209 on Windows, player #2, in-process input worker, recording transport, listeners refused and outbound disabled. The default test still has physics and fire_stats_on. Sessions feed 30 lines one second apart, then sample for another five seconds. Timing uses first_output events, with p90 at the lower index of 0.9 times the sample span. Raw diagnostics stay private under .tmp/play/<run>. Separate runs do not have identical scheduled work.

| Run | First replies | Median ms | p90 ms | Conflicts / attempts |
| --- | ---: | ---: | ---: | ---: |
| on3, before scheduling changes, no catalog | 6 | 29659 | 29829 | 1384 / 2962 |
| off2, statistics disabled, no catalog | 6 | incomplete | incomplete | 1054 / 2518 |
| sound-base, one active task per principal | 30 | 592 | 3337 | 846 / 4286 |
| final-off, no catalog | 30 | 655 | 2267 | 694 / 3309 |
| final-sound, private catalog copy | 30 | 520 | 2238 | 535 / 2289 |

Only compare complete runs with the same inputs and catalog. The two sound-backed runs had 30 first replies and 30 completions each. Median first output fell from 591.92 to 520.49 ms, and p90 from 3336.68 to 2237.84 ms. They recorded 550 and 323 set_wakeup slices respectively. The conflict share rose from 19.7% to 23.4% even as the count fell. This single pair does not isolate a causal speedup. The six-reply rows show failed runs and must not be used as latency baselines.

final-sound changed location at 7.910, 8.825, 21.588 and 24.222 s. No command exceptions appeared in that log. @create produced #69350 below #293624. In final-off all four moves changed location before raising handled #2.test_snd errors from missing sound data. @create produced #69351. The plain run with diagnostics off also reached both rooms twice in order and reused #13429. Replies alone do not establish correct moves. The intermediate command run returned all 30 replies and ended in #66111 after the second @go #4442 replied before the first move.

The portable Windows build bin/barn-play/bin/barn.exe returned {#12070, 221529, #293624} for next recycled number, recycled count and max_object. On a restricted PATH, #4936:is_word and #22496:valid each returned 1 for house and 0 for zqxzzq. #63:_create used #12070 without changing max_object. Plain builds still require the aspell build tag, cgo, library and dictionary to enable this provider.

Managed WSL Toast and Barn passed the restart scan and allocation checks. The fork-specific WAIF selection check ran with both Mongoose Toast and Barn on Test.db. An earlier profile declared outbound enabled with --no-outbound, and a repeat used a mongoose database label for Test.db. The matching outbound-off manifest and correct testdb fixture ID resolved these mismatches. The pinned Elle workflow ran all independent cases in five groups in /tmp/barn-play-elle-1215-final-0 through -4. Results recorded 10 true and 26 expected false checker verdicts, one healthy lifecycle pass and one expected lifecycle rejection. All five results.json error lists were empty. Seed 412 recorded 400 exclusive_gate and 6 hot_renewal paths. Histories, manifests and witnesses remain there. The interrupted earlier run in /tmp/barn-play-elle-1215 is incomplete.

# Decisions and why

In on3, ;1+2 took 28.409 s to dequeue and 29.176 s to output. The preceding #0:user_connected hook lost 48 attempts over two slices. Its aggregate exclusive gate wait was 23.378 s, shared wait 3.017 s. Input hooks now use the command retry budget. The attempt timer in engine/task_attempt.go previously stopped at the first fork. It now measures the parent through drainForks, aligning elapsed time with charged ticks. The final-off server_started attempt took 877079100 ns for 4990013 ticks. Earlier retry wall totals exclude work and cannot be compared directly to current totals. Wall durations overlap and include waits.

Task 2136410574 (#51198:set_wakeup) held @go in the two-slot experiment and waited 15.355 s for admission. engine/admission.go and engine/task_runtime.go share the check for an unfinished command waiting for a readied task. Dispatch gives this work a slot ahead of unrelated work. Admission uses this preference within one principal's background queue. The outbound-off Mongoose profile limits concurrent execution per principal to one. Giving every preempted task priority over its siblings caused long waits and was dropped. A GOMAXPROCS=1 probe had only 11 conflicts, but 73 set_wakeup slices compared to 626 in final-off. No process-wide cap was added.

The stock WSL oracle kept a resumed task ahead of its zero-delay fork when yin had sufficient budget. Toast returned [0, 1] and Barn initially returned [1, 1]. The synthetic commit in builtins/tasks.go published children early after 10000 ticks. Suppressing it when a task has readied work restored [0, 1]. A real MOO suspension can still allow later commands to run.

In the 22:09Z dump, #9655.fire_stats_on = 1. #9655:set_wakeup forks $physics:wake(engine, lifetime). At lines 105–121 wake can suspend between fires, calls fire_transition, then conditionally runs _record_fire. That verb reads this.fire_stats, clears it, updates counts, sums and maxima by verb and kind, and writes back the entire map. Independent engines therefore share one write. Barn can discard and replay a losing attempt (engine/task_attempt.go:277–300,340–354). A fork losing at least 200,000 ticks on an attempt can then acquire the exclusive commit gate (engine/task_runtime.go:52–69 and engine/task_attempt.go:88–103). That can delay unrelated commits. The reported 1,994 conflicts and 213 s of aggregate discarded work do not measure any one command's wait. No per-command causal share is established.

The final-off census had 337 losses involving fire_stats but only 24 solely on that slot. Disabling statistics still left 33.975 s of exclusive gate occupancy in off2. Leave Mongoose statistics enabled.

# Surprises

The loader records recycled IDs by raising maxima in AddRecycledSlot. The old scan in db/store/store_txn_objects.go looked only at allocated tombstones and missed nil entries. Both built-ins now see invalid numbers through the published maximum. #4:@create delegates through player:_create to #63:_create, which can use recreate instead of falling back to appending. Stock Toast src/objects.cc:1268–1307 scans the inclusive range. The Mongoose fork further protects WAIF owner and class references (src/objects.cc:1311–1314,1337–1341 and src/db_objects.cc:352–362). Both Mongoose profiles opt into that difference for selection, recreation and allocation after trimming.

The PR rerun after the allocation repair reproduced movement overtaking despite the earlier successful sessions. In .tmp/play/pr2284, #4442 arrived at 6.746 s before #66111 at 11.788 s, then #4442 at 22.677 s. @create reused #13429. The owner and WAIF checks each passed four managed cases on the repaired Barn. Trace the command handoff across retries and suspension and verify movement again.

In the failed replay, command 6 consumed 4,999,869 of 5,000,000 ticks and yielded at #1:filter line 34 (yin()). Command 7 started before its continuation, which lost four consecutive attempts of more than a million ticks. Toast's bf_yield_if_needed really suspends here and its queue can process fresh input. Giving one resumed turn failed at #2700:settle_heat line 27, an explicit suspend(0). An opt-in ten-second ceiling across immediate yields (handoff2) retained movement order but queued later inputs behind 31 @go retries. Median 11336 ms, p90 15140 ms. Do not accept that run as a speedup. Measure the effect of reducing expensive repeated command losses.

The opt-in ADMISSION_COMMAND_YIELD_MS setting bounds the connection wait across immediate yields. All shipped profiles leave it at zero. A timer, read, input dependency, hold for disconnect, termination or shutdown releases the worker. Ready tasks still execute, including the command's children. Later input can still overtake after the bound or a real wait. When enabled, commands and input hooks escalate at one million discarded ticks, below the repeated losses observed on command 6. This changes no MOO tick or seconds limit. The experiments below used 10000 ms.

| Sound-backed run | Completed inputs | Median ms | p90 ms | Peak ms | set_wakeup slices | Movement |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| handoff3 | 30 | 538 | 1644 | 2421 | 235 | four in order |
| handoff4 | 30 | 909 | 3003 | 6035 | 155 | first move ran out of ticks in #5959:answerers line 9 |
| handoff5 | 30 | 1263 | 2608 | 3770 | 116 | first move ran out of ticks in #1:_handlers line 23 |

These are observations from separate boots. A completed command can still fail. The later runs do not establish an overall latency improvement. In handoff3 @go lost 7 attempts and 7429455 ticks. The same run identified 31032320 ticks spent after detecting stale reads on losing attempts out of 85785028 wasted ticks. A follow-up could stop reversible attempts only where failed validation is already certain. Compare foreground delay, background progress and multi-player throughput together.

With diagnostics off in handoff6, the first move again exhausted five million ticks. Only #4442 was observed during sampling. @create did not produce the named object within ten seconds. The run recorded 544 commit attempts and 60 conflicts. This failed run and the input delay above are why the experimental setting stays off in shipped profiles.

# Next step

The original 19:36Z run and its individual @go traces remain unavailable. Long-tail latency and physics tick failures remain. Task 1137810594 in final-off ran out of ticks in #9655:thermal_network_exchange line 150 via relax_thermal_network, network_temperature and settle_network. The plain run reported attempt_ticks=10000001 with a 10000000 limit. Without matching Toast physics executions there is no basis to raise limits or change accounting. No local reproduction of the reported startup seconds limit or #13232:settle line 86 error. No live changes.
