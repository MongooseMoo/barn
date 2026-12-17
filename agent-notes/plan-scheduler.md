<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace Barn scheduling against saved Mongoose evidence and compare Toast. | Evidence: cp-split-16 task 2141245360 max_gap=14.53967s. engine/affinity.go:236-243 permits synchronous fallback while engine/scheduler.go:531-568 refunds scheduled grants. Mongoose Toast src/tasks.cc:1631-1814 rotates one serviced queue.
- [x] Check relevant paper algorithms and limits against this workload. | Evidence: paper-reader collection complete for Yoo and Lee (images 001–003 and 007 checked), Dragojević et al. (007, 008 and 011) and Mönkeberg and Weikum (003 and 004). plans/scheduler.md distinguishes adaptive concurrency, overlap prediction and transaction-boundary feedback.
- [x] Deliver a ranked scheduler plan with behavior, measurement and rollback criteria. | Evidence: plans/scheduler.md lines 37–85 cover five stages, paired trials, actual gameplay, isolation, capacity and rejection criteria. Readback matched the draft and all relative file targets resolved.

# Goal

Plan a substantial scheduler improvement for interactive Mongoose under load.

## State

[Plan complete](../plans/scheduler.md). Scope ends at the proposal. No scheduler, live world or deployment changes.

## Decisions and why

Trace individual missed opportunities before changing policy. The log recorded 1,161 distinct say tasks reaching slice boundaries inside a single delayed command’s gap. Service must cover both interrupted VMs and queued continuations.

## Surprises

The long say had no retries at timeout. Two set_wakeup readmissions took over 14 seconds each. These overlapping waits do not establish the exact cause of the missing slot.

## Next step

Implementation awaits a separate order. Start with the missed-turn reproduction in step 1.
