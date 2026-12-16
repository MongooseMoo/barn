<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace 32-player readmission and movement waits. | Evidence: res32Limit1225 recorded 453285 ms readmission across the measurement and drain. Across the full log, set_wakeup spent 458226 ms in readmission versus 43515 ms for say. In playLimit1225, B and C, @go spent 11, 477 and 1 ms in readmission compared with 4839, 4340 and 3370 ms of retry waste. Durations overlap.
- [x] Verify behavior and performance of admission changes. | Evidence: TestDispatchStopsClassifyingAtCapacity passed 50 repetitions. BenchmarkDispatchFullPool took 1.571 ms before and 0.837 ms after. Pinned Elle reported six true verdicts and rejected both injected faults.

# Goal

Reduce time waiting for admission during busy Mongoose workloads while preserving limits, fairness and command ordering.

# State

The 32-resident window ended with 5420 unfinished tasks, up from 190 before workload. The run's 82.04 s CPU profile included startup and warmup. DispatchReady occupied 49.03 CPU seconds, including 16.21 s for laneOf and 26.85 s for readyLocked. The pool and player commands share the scheduler mutex. The aggregate gate wait during measurement was only 4998 ms. The MOO wall profile's largest inclusive owner was #9655:wake at 24.13 s.

# Decisions and why

The scheduler holds its mutex until dispatch returns. A worker cannot release a slot under that lock. Once the last slot is taken, both dispatch passes can retain the rest in order without inspecting the remaining VMs. Compact the pending list in place and clear vacated references. Continue checking readiness, charging queues and ordering new arrivals before that cut.

# Surprises

With two slots and ten ready tasks, the original scheduler classified ten independent tasks or nineteen with a crowded room, then eight on another full-pool scan. TestDispatchStopsClassifyingAtCapacity passed fifty repetitions after the change. It checks two or eleven classifications respectively, zero when full, and all eight remaining tasks in order. Six benchmark samples dropped from 5017 allocations per saturated scan to 17. The first timing series was noisy, with the last four changed runs slower than the first two.

## Measurements

In WSL Debian, alternate before and after binaries for ten pairs, reversing order each pair. The baseline used Go's overlay for the original scheduler.go with the same benchmark. BenchmarkDispatchFullPool repeatedly scans 5000 synthetic forks with 32 slots occupied, using the real retry and fork lane classifiers. This measures scheduling alone. The median times were 1570623.5 and 837139.5 ns per scan, a 47% reduction. All ten pairs improved. Allocation dropped from about 576550 to 147810 bytes per scan.

The pinned Elle 0.1.11 checksum passed. Each of seeds 412, 395 and 396 returned true for both list-append and rw-register, with reserved-retry 2, suspend 481 and fork 14 per seed. The split-slice-prefix-unvalidated and mocc-skip-locked-validation controls each returned false as expected. Raw histories, manifests and witnesses are in WSL Debian under /tmp/elle-mongoose-admission-1216.

# Next step

Compare real player replies on the same checkpoint separately from the scheduler benchmark.
