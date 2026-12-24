<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2475 with focused coverage | Evidence: TestSurplusSlotOrder passed through two saves and barn dump returned zero on a disposable Test.db copy.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Saving a database repeatedly moves surplus property values and metadata between slots.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
