<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2524 with focused coverage | Evidence: Focused tests passed. Across three runs of 5000 unique patterns, the median literal case fell from 7309 to 204 ns/op and the alternation from 15942 to 6799 ns/op.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/builtins: match() with a pattern not seen before parses and compiles it twice (10x to 12x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
