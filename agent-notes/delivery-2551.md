<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2551 with focused coverage | Evidence: Run 51527597777 lost the native runner during fuzzing. The new tests failed before the change and passed with a replay path limited to validated inputs and a separate comparison artifact. actionlint passed.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Nightly fuzz infrastructure failure: ToastCrossEngineCheckpoint

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
