<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2525 with focused coverage | Evidence: TestQueueSliceAppend detected a second copy before the fix. The queue and memo tests passed afterwards. A 500-entry queue update fell from 32872 to 12392 B/op across three samples of 10000 operations.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/types: the queue idiom l = {@l[2..$], x} copies the list twice per step (5x to 6x slower than Toast)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
