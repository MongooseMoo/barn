<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2485 with focused coverage | Evidence: Ten runs of the restored identity, lifecycle and buffered exchange tests passed with the fix from #2494.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Exercise the full connection lifecycle before and after server handover.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
