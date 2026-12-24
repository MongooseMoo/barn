<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2514 with focused coverage | Evidence: The managed Toast and corrected Barn runs include offline programmers and pre-login connections. All three checks including admission passed on Barn. Focused tests cover duplicate owners and staged kills.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
queue_info() leaves out players who only have background tasks, and always adds the caller

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
