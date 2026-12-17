<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Reproduce the receiver collision and preserve same-instance exclusion. | Evidence: TestForkFirstRunLaneUsesWaifReceiver dispatched one of three tasks before the change. With both hard and affinity decisions it dispatched two on two instances in eight race-enabled repetitions.
- [ ] Publish a beneficial change separately and check CI and integration.

# Goal

Let genuinely independent event deliveries run in parallel.

## State

The steadyCensus run finished with 5909 unfinished tasks including 3120 queued :_head. Checkpoint #5959:106 forks a zero-delay delivery for a distinct batch.

## Decisions and why

Check concrete receivers at fork creation and restore. Preserve hard exclusion for the same receiver and verb. Keep unchanged command and MVCC behavior.

## Surprises

engine/task_runtime.go keys the hard lane by ThisObj. vm/op_verb.go:175 sets that number from WaifClass. The TestForkFirstRunLaneUsesWaifReceiver reproduction failed with dispatched 1, want 2. With WAIF identity it passed eight race repetitions until enabling the real taskAffinity function reproduced the same serialization a second time.

## Next step

The lane-only steadyReceiver sample reached 62/s and ended with 2817 queued :_head. Measure both changes together in steadyConcrete. Check CI before integrating.
