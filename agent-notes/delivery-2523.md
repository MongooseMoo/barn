<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2523 with focused coverage | Evidence: TestSharedEquality failed before the fix. It and the map equality tests now pass. Windows Go medians across three sets of 2000 comparisons fell from 13915 to 3858 ns for the shared rows and from 410307 to 200.1 ns for the map changed at key 1.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/types: == on lists and maps that share storage walks every shared element (9x to 11x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
