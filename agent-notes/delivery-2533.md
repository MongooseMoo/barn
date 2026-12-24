<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2533 with focused coverage | Evidence: Managed Toast returned E_QUOTA for -1. TestListenPortOutOfRange failed on negative ports before the change. TestListen cases now pass and cover the deliberate rejection of ports above 65535.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
listen() with a port out of range: Toast raises E_QUOTA for -1 and accepts 70000, Barn raises E_INVARG for both

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
