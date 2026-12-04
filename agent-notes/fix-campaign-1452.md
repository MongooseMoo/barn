<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify reader identity, kill and admission ownership paths. | Evidence: server input and disconnect call the runtime reader path, which updates CancelFunc ahead of admission and uses two lock intervals for reader identity and claiming.
- [ ] Publish the repair and focused verification.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1452

## Goal

Claim a suspended reader only for the player it is currently reading from and keep an admission waiter from overwriting the execution owner's cancellation.

## State

All wave 16 PRs reached 30 successful checks. Only workstation Toast remained queued, with all eight workstation runners offline.

`server/input_processor.go:640,751` delivers input or disconnect to `engine/task_factory.go:392-415`. The runtime first waits for physical handoff. It then calls SetCancelFunc before admission and before owning the slice. At the time it resumes, IsReadingFrom and ResumeAndClaim acquire the task lock separately, so the claim itself does not verify the reader. The actual slice installs its own CancelFunc in runTaskSliceAdmitted. Kill already cancels an independent KillContext as well as the current slice callback. Use that context for the wait and keep the slice callback owned by the execution.

The repository's builtin curl uses context.AfterFunc on KillContext with an immediate check for a kill that already happened. The pinned Elle workflow and raw evidence requirements were reviewed.

## Verification

The focused admission test reproduced "reader admission replaced the slice's cancellation callback" before the fix. After the fix, the admission cancellation and current-player claim tests both passed ten iterations, along with the existing direct-claim and physical-handoff tests.
