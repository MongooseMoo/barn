<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2528 with focused coverage | Evidence: All seven reported branch forms failed to batch before the fix. TestRegisterConditional and TestDerivedMatchesCanonical passed three times after reserving maximum stack depth. The median of three samples of 300000 conditional counts improved from 36172300 to 16973450 ns/op.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/vm: a counted loop with an if in its body never becomes a register loop (2x to 3.6x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
The first implementation let a later literal alias the stack of a deeper expression. The added register pressure case failed at a 1031 tick budget. The translator now reserves the maximum depth across all arms.

## Next step
Follow the PR checks and verify merge and issue closure.
