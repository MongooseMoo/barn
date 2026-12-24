<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2481 with focused coverage | Evidence: TestOfflineCheckpointRejectsFailedSetup and TestOfflineCheckpointRunsProgramUntilNoTaskIsDue passed.
- [x] Publish the issue fix to a separate PR against master | Evidence: PR #2498 on delivery/2481.
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
offline-checkpoint --run exits successfully and publishes a partial world after an uncaught program error.

## State
The merge queue removed #2498 after the Barn-to-Toast suite saw 29999 ticks before the client set the new limit. Adopted the merged moo-conformance-tests PR #361, which sets the limit in server_started and checks the pre-dispatch value.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
An eleven-second restart gap reproduced the failure on Toast alone. The updated test passed in managed Toast-only and both cross-engine sessions with the same delay. Saved the failed runner lifecycle under /tmp/barn-2498-failed-159151703366.jsonl in Debian.

## Next step
Check CI with the new pin, requeue and verify merge parents and issue closure.
