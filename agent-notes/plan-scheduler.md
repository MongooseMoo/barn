<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace Barn scheduling against saved Mongoose evidence and compare Toast. | Evidence: cp-split-16 task 2141245360 max_gap=14.53967s. engine/affinity.go:236-243 permits synchronous fallback while engine/scheduler.go:531-568 refunds scheduled grants. Mongoose Toast src/tasks.cc:1631-1814 rotates one serviced queue.
- [x] Check relevant paper algorithms and limits against this workload. | Evidence: paper-reader collection complete for Yoo and Lee (images 001–003 and 007 checked), Dragojević et al. (007, 008 and 011) and Mönkeberg and Weikum (003 and 004). plans/scheduler.md distinguishes adaptive concurrency, overlap prediction and transaction-boundary feedback.
- [x] Deliver a ranked scheduler plan with behavior, measurement and rollback criteria. | Evidence: plans/scheduler.md lines 37–85.
- [x] Reproduce missed service and instrument the actual decision. | Evidence: TestReadmissionUnderContinuousInput failed after 32 bypasses. TestDispatchCommandKeepsWorkerThroughAdmission failed with input borrowed the command's only worker. schedHand/sessions32.txt reports aged=753 and max_intervening_grants_since_start=227.
- [ ] Repair worker handoff and bounded progress and verify isolation and ordering.
- [ ] Investigate speech conflicts and correct demonstrated storage or scheduling costs.
- [ ] Measure scaling and compare steady-state control and candidate with gameplay and Toast through 1000 identities.
- [ ] Publish separate beneficial changes and verify CI and merges.

# Goal

Execute the scheduler improvement plan for interactive Mongoose under load.

## State

Executing [the plan](../plans/scheduler.md). Fresh schedBase CPU profiles and sessions in /tmp/barn-capacity-1216/dec16 recorded 9 failures at 32 and 946 at 1000. Built the latest Mongoose Toast release in toast-scheduler.

## Decisions and why

Trace individual missed opportunities before changing policy. The log recorded 1,161 distinct say tasks reaching slice boundaries inside a single delayed command’s gap. Service must cover both interrupted VMs and queued continuations.

## Surprises

TestReadmissionUnderContinuousInput reproduced a worker still preempted after 32 cheap grants (internal/admission/controller.go dispatchLocked, service-only selection). Periodic turns for the oldest eligible principal passed three focused repetitions including weight and pause checks.

## Next step

Check the shorter interval between overdue turns, isolated workload, races, managed conformance, Elle and CI. The 32-player first handoff trial had 0 failures and p99.9 2994.47 ms; the longest say dispatch had 2157 ms attributed to admission and 102 ms to capacity.
