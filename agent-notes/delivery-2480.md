<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2480 with focused coverage | Evidence: TestRestoredSuspendedTasksKeepFileOrderForEqualTimes passed with one worker and tied and distinct deadlines.
- [ ] Publish the issue fix to PR #2401
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Restored suspended tasks with the same saved deadline lose file order on dispatch and resave.

## State
The focused regression passes.

## Decisions and why
Update the existing PR identified by the issue, preserving handover changes.

## Surprises
The original runner lost contact. The branch also conflicts with handover support.

## Next step
Follow the PR checks and verify merge and issue closure.
