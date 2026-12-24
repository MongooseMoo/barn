<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2531 with focused coverage | Evidence: TestSharedEnumerationLists exposed repeated allocation, then passed with authority and scan tests. Warm snapshot medians for 400 children and 200 properties fell from 2607 and 16211 ns to 46.60 and 68.80 ns over three sets of 1000 calls.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/store: children() and properties() build a new list on every call (over 14x slower than Toast on large objects)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
