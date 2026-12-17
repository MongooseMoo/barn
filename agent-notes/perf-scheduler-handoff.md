<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace returned grants and reproduce the cause. | Evidence: grantLost complete log shows 2026 of 2170 grant returns at worker capacity. TestDispatchRefundWhenInputBorrowsLastWorker failed with input borrowed the same background handoff twice. Fifteen race repetitions passed with a second pending fork.
- [x] Measure and reject the worker reservation experiment. | Evidence: stableReclaim at 64 players returned 47/s versus 77/s for scaleFull0 and completed 18 vs 41 fresh deliveries. Retain the instrumentation only.

# Goal
Get due simulation work onto workers under player load.

## State
playProfile logged 5587 background admissions and 609 completed slices for set_wakeup. scaleMixed0 at 64 players ended with 4894 overdue :_head deliveries.

## Decisions and why
The experiment protected a second handoff after capacity loss. It reduced grant returns without improving player or delivery throughput. Publish the opt-in diagnostic to separate capacity, occupied rooms and cancellation in future captures.

## Surprises
Task 2141244021 logged multiple background admissions with no intervening dispatch.

## Next step
Check the diagnostic PR and merge-group results alongside the other scheduler changes in scheduler-results.
