<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2566 with focused coverage | Evidence: The campaign step regression reproduced the empty report and now passes. It checks the original error, a nonzero replay exit, and infrastructure reporting without a repair dispatch.
- [ ] Publish the PR
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Preserve a compiler corpus replay failure for the existing fuzz reporter.

## State
The focused regression passes.

## Decisions and why
Head1 storage was expanded from 70 to 570 GiB outside this session. Keep infrastructure failures visible and retain the original diagnostic.

## Surprises
Job 159357799730 failed with Errno 28 writing to the native cache. The campaign never started and the issue log was empty.

## Next step
Follow the PR checks and verify merge and issue closure.
