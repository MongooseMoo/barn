<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Reproduce interrupted population and retain validation versus native error distinctions. | Evidence: TestSyntheticResidentsDuringAllocation first failed with synthetic resident 1 commit E_INVARG. The repaired run logged one validation conflict and installed a distinct player. Eight focused runs passed with the race detector.
- [ ] Rerun 1000 players on an isolated copy. Publish and verify integration if beneficial.

# Goal
Complete the synthetic roster before measuring gameplay, including during real background writes.

## State
scaleFull8 failed before timing at engine/mongoose_real_bench_test.go:534 with synthetic resident 861, commit E_INVARG. The task dispatcher was running. This output alone does not distinguish a validation conflict from a terminal error.

## Decisions and why
Repeat only a failed validation on a fresh snapshot. Keep the room and player atomic, log lost attempts and preserve a hard failure for any other error.

## Surprises
The 1000-player 32/s run installed the same population successfully. A setup failure would obscure overload behavior.

## Next step
Exercise concurrent publication, actual gameplay, CI and integration.
