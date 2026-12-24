<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2527 with focused coverage | Evidence: TestRegisterBitwise and TestRegisterComplement failed to batch before the change. They now pass with scalar membership and TestDerivedMatchesCanonical. The direct 300000-iteration shift-right median went from 28336950 to 5766450 ns/op.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/vm: shifts, ^ and ~ are not in the fast dispatch table, and "obj in list" has no fast path (2x to 3x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
