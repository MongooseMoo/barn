<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2479 with focused coverage | Evidence: TestCheckpointDeliveredStdin passed for E_NACC, EOF, overflow and ordinary resume. Literal errors use the Barn frame encoding.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Restart turns an already delivered read_stdin() error value into a raised exception.

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None recorded.

## Next step
Follow the PR checks and verify merge and issue closure.
