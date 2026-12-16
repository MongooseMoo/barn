<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace Dispatch and synchronous Run, including suspend and fork ordering. | Evidence: scheduler.go Dispatch used a goroutine per first slice, Run used a separate work channel, task_runtime.go forkFirstRunLane exempts command-awaited forks, and runTaskOnWorker admits after dispatch.
- [x] Implement persistent dispatch workers and locality with fair overflow. | Evidence: TestAffinityDispatchFairOverflow, TestAffinityRechecksLocationAtResume and TestAffinityCommandAndDispatchReuseWorker passed in the focused race run.
- [x] Compare focused scheduling benchmarks and verify order and reentrancy. | Evidence: BenchmarkAffinityDispatch and TestAffinityRoomCommands below, TestDispatchCompletionRunsSynchronousBatchWithOneWorker and fork-family/order tests in the race run.

# Goal

Reduce the cost of running related tasks without delaying unrelated ready work.

# State

Before changing the scheduler, BenchmarkAffinityDispatch on Windows amd64 with one worker and a thread CPU interval returned 5862/2559/2489/2507 ns at GOMAXPROCS=1 and 5843/5851/5387/5732 ns at 4, all 136 B and 6 allocations per slice.

The first pooled run returned 5320/2487/2724/2679 ns at 1 and 4852/4502/4099/3903 ns at 4, all 16 B and 2 allocations. Median one-core cost increased from 2533 to 2701.5 ns and four-core cost decreased from 5787.5 to 4300.5 ns. The focused race run with three repeats covering Dispatch, command forks, handoffs, yin, clocks and affinity completed in 4.422 seconds.

Four Windows runs of TestAffinityRoomCommands with GOMAXPROCS=4 executed 160 real do_command room counter increments in each arm and verified the resulting counters. In the same room, direct command workers produced 216, 257, 231 and 204 commit conflicts, routed workers produced 0, 0, 0 and 0. Median total elapsed was 6.07 ms direct and 4.53 ms routed. In separate rooms both had zero conflicts, median 3.86 ms direct and 1.91 ms routed. This is a synthetic engine workload, independent of the gameplay replay.

Longer pooled runs at one second per sample returned 4890/2397/2358/2279/2271 ns at 1 and 5163/4958/4846/4989/4116 ns at 4 (medians 2358 and 4958 ns). All returned 16 B and 2 allocations. The shorter sample's one-core slowdown did not repeat. Treat latency as noisy. The race run including all four command arms passed three repetitions in 4.835 seconds.

# Decisions and why

Preserve synchronous workers and task ordering. Location is an optional nonblocking hint, looked up again after a move. One shared ordered queue keeps scheduler eligibility checks authoritative. Prefer idle workers for unrelated lanes before splitting deep or delayed queues. Keep hard fork lanes and exempt deliveries holding up a command. Preserve connection clock reuse for the one-worker case. Release pooled clocks before idle waits.

# Surprises

An admitted command cannot always wait for a pooled worker. All slots could be in enterBackground waiting for that same admission token. Keep the input goroutine as a fallback under saturation.

The final three-repeat focused race run passed for engine (5.277 s) and db/store (2.815 s), including TestAffinityAdmittedInputCanReleaseSaturatedPool and TestQuickLocationDoesNotWaitForWriter. The pool caps a lane at four workers. An already admitted input that reaches its deadline with no room in the pool may execute on its caller to avoid an admission cycle. This cap therefore applies to pooled workers only.

# Next step

The main branch owner handles Mongoose replay and CI. When integrating #2288, keep its continuation quantum and idle-yield checks inside runDispatched and retain the pool release at completion.
