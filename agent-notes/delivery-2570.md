<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2570 with focused coverage | Evidence: TestPcreRE2SlowByteSearch passed both global searches in six staggered runs sharing one CPU. The focused comparison and fuzz seed tests passed.
- [ ] Publish the PR
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Preserve the case-insensitive global PCRE fuzz input and verify deterministic comparison.

## State
The verified 133-byte input passed in isolation, then failed in four of six staggered runs sharing one CPU. After #2572 merged, the explicit test passed all six with both case flags.

## Decisions and why
Use the exact pattern, subject and flags in the comparison regression. A single base replay does not reproduce scheduler contention reliably. Preserve production timeouts.

## Surprises
Under load, two searches of the same non-ASCII bytes reported E_INVARG and E_NONE. The differential test assigned them independent wall-clock deadlines.

## Next step
Follow the PR through its checks and the merge queue.
