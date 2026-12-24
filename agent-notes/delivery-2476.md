<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2476 with focused coverage | Evidence: TestRestoreConnectionIdentity passed for both pre-login and switched connections through disconnect.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Connection handover lists a logged-in player twice and leaves the old pre-login lookup after disconnect.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
