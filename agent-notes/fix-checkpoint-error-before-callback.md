<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Verify the diagnostic precedes the failure callback | Evidence: TestCheckpointPublicationFailureRunsFailureHookAfterResume failed before the change and passed five times after it.
- [ ] Publish, check and merge the repair

# Goal
Ensure the database write failure is visible when checkpoint_finished(0) runs.

## State
Run 51534234400 failed on shard 3 after observing the failure callback. The assertion did not find the diagnostic.

## Decisions and why
Keep the checkpoint test and its log assertion intact. The callback can expose the failure to another task.

## Surprises
server/server.go invoked checkpoint_finished before its caller logged the error.

## Next step
Verify PR and queue results.
