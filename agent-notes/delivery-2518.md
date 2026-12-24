<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2518 with focused coverage | Evidence: Managed orphan-after-recreate plus admission passed. Focused nested literal and hash tests passed for a discarded snapshot, committed invalidation and detached value.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
A WAIF that has lost its class still passes isa() and prints the old class number, even after another object takes that number

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
