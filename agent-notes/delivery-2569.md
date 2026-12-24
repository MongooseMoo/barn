<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2569 with focused coverage | Evidence: The exact reported input failed all six staggered replays on one CPU before the change and passed all six after it. TestPcreRE2 and FuzzPcreRE2MatchesRegexp2 passed.
- [ ] Publish the PR
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Preserve the case-sensitive global PCRE fuzz input and verify deterministic comparison.

## State
The focused regression passes.

## Decisions and why
Keep the exact reported record. Separate the comparison of match results from the wall-clock budget tests. Preserve production timeouts.

## Surprises
Under load, two searches of the same non-ASCII bytes reported E_INVARG and E_NONE. The differential test assigned them independent wall-clock deadlines.

## Next step
Follow the PR checks and verify merge and issue closure.
