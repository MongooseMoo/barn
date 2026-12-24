<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [ ] Resolve #2486 with focused coverage
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Checkpoint suspended tasks before delivery, after delivery and after the next VM slice.

## State
The stage table reproduces both stdin defects. Connection read and disconnect cases pass using the input claim before the VM slice. PR #2401 merged and #2480 is closed.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
Connection delivery claims the task synchronously. Capture that transition in the delivered case and drive the ordinary input path in the controls.

## Next step
Check the one-worker effect order for finite deadlines. Recheck stdin after #2499 and #2500 land.
