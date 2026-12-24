<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2486 with focused coverage | Evidence: The full nine-scenario table at three stages and the tied and distinct one-worker order test passed three runs after #2499.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Checkpoint suspended tasks before delivery, after delivery and after the next VM slice.

## State
The stage table reproduced both stdin defects. With #2500 merged, the delivered and completed cases pass, including the immediate deadline check. The order test passed with one worker for tied and distinct times after #2401.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
Connection delivery claims the task synchronously. Capture that transition in the delivered case and drive the ordinary input path in the controls.

## Next step
Verify PR checks, merge parents and issue closure.
