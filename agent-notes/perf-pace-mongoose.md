<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Measure from intended arrival time with distinct players and visible missed sends. | Evidence: TestPlayerArrival passed. In paceControl/sessions64.txt, rate=32/s offered=640 missed=0, 64 players, 32/s completed and 0 failed.
- [ ] Exercise the real workload, publish and verify CI and merge.

# Goal

Measure offered load and missed command opportunities alongside saturation.

## State

Added BARN_MONGOOSE_RATE for aggregate arrival pacing while keeping saturation by default.

## Decisions and why

Preserve saturation by default. Pace the existing per-player streams against one fixed origin.

## Surprises

The baseline average at 32 players fell from 260/s in a cold trial with failures to 64/s after warmup.

## Next step

Check overload accounting and CI, then integrate the workload changes.
