<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2565 with focused coverage | Evidence: The parser build fixture returned the generic FAIL line before the fix. All 22 FuzzReportTests passed after the change.
- [ ] Publish the PR
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Report the first storage failure from the parser fuzz build.

## State
The focused regression passes.

## Decisions and why
Head1 storage was expanded from 70 to 570 GiB outside this session. Keep infrastructure failures visible and retain the original diagnostic.

## Surprises
In run 51561524018, mkdir failed before Go printed its generic build failure.

## Next step
Follow the PR checks and verify merge and issue closure.
