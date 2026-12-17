<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Measure player service alongside event delivery and wakeup service in the real workload. | Evidence: serviceProof/sessions32.txt shows 1440/1440 completions at 32/s, 45 per player, 47 completed set_wakeup, 519 completed :_head, 195 completed _after and 63 overdue wakeups at the final sample.
- [ ] Exercise the measurement on the checkpoint and deliver the benchmark PR through CI.

# Goal

Check whether the world still moves when commands return quickly.

## State

The queue census observed 3120 queued event delivery forks. schedTurn diagnostic logs identified 464 set_wakeup dispatches, some with over ten seconds attributed to capacity.

## Decisions and why

Observe the benchmark's actual worker handoff. Keep it local to the fixture. Count starts, completed forks and overdue work independently.

## Surprises

Resident player goodput can coexist with a growing backlog.

## Next step

Submit the independent benchmark changes. Compare matching offered loads and report terminal counts separately from successful simulation effects.
