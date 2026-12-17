<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Reduce fork admission cost while preserving quota and observation behavior. | Evidence: BenchmarkForkQueueSlot with 4096 tasks and limit 5000 took 265606–348052 ns/op before and 701–728 ns/op after. TestForkQueueLimitSnapshotBoundary passed on both implementations. ObserveTaskQueue still encloses admission.
- [ ] Measure the warmed real workload and verify CI and integration for beneficial changes.

# Goal

Stop contending on every other task when the entire registry fits below the programmer quota.

## State

The warm steadyMutex run recorded 418.12 seconds of cumulative mutex delay under withBackgroundQueueSlot. The checkpoint sets queued_task_limit to 5000.

## Decisions and why

Keep the same admission lock, enqueue order and transaction observation. Count precisely whenever the global upper bound cannot prove room.

## Surprises

The extra holder summary in steadyCensus showed 4704 unfinished tasks ten seconds into measurement and 5909 at the end. The 5000 upper bound stops helping once this workload crosses it. A majority of the backlog was queued :_head.

## Next step

The 32-player steadyQuota run recorded 68/s with no failures. Verify checks and integration. Follow the WAIF receiver issue in perf/fork-receiver.
