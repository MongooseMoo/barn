<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix standalone CallVerb lease ownership | Evidence: the paired test reported execution active after the first call settled before the fix, then passed 30 times under the Go race detector.
- [ ] Publish and verify CI and required isolation evidence.

# Issue 1414

## Goal

Keep concurrent standalone CallVerb executions distinct in lifecycle bookkeeping while preserving public task identity.

## State

The login and out-of-band input paths call standalone Runtime.CallVerb. The lightweight task has ID zero and MOO task_id() returns 1 for it. Runtime.acquireTaskExecution uses that zero for both the execution count and the leased task pointer. Two overlapping calls increment one count and replace the first pointer. Releasing the pair only clears the second task's execution-active flag.

Each standalone execution uses a private negative key in both lifecycle indexes and propagates that key through nested execution claims. Positive scheduled IDs and the ambiguous-owner sentinel retain their uses. The lightweight task still carries ID zero, and each paired MOO call returns 1 from task_id(). The scheduler's existing readier exemption for unregistered hooks remains.

The paired test enters the same read-only verb through both public Go entry points and releases the first call while the second stays in flight. It verifies distinct ownership claims and that each task's physical execution flag clears on its own return.

## Next step

Verify the pinned Elle workflow and conformance on the published pull request.
