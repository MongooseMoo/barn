<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2532 with focused coverage | Evidence: Four managed Toast cases matched the reported lines. TestFileGrep failed on ALPHA and a split match before the fix and now passes including the allocation bound.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
file_grep() is case-sensitive; Toast ignores letter case

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
