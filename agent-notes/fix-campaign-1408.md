<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix repeatability of scheduler task-row reads | Evidence: the baseline test observed a changed row, a newly inserted row and a removed row. The fixed repeatability and renewal tests passed ten repetitions.
- [ ] Verify hosted CI and preserve pinned isolation evidence.

# Issue 1408

## Goal

Make task-row reads repeatable within a database transaction with read-your-writes.

## State

Task registration and uncommitted cleanup publish and remove live rows through the task manager. The engine stages task lifecycle changes, and the kill/resume builtins read rows through the active transaction before staging their writes. The task table retains only the current row. ReadTaskRow fetches that live row on every call, while taskReads retains just the first version. A read-only transaction can see both versions and commit without validation.

Retain the first row or absence in the existing taskReads map. A staged row still takes precedence. Direct transactions retain live reads. Hot renewal and commit boundaries that carry read dependencies will carry the exact observation with its version. A normal publishing boundary starts fresh and the existing exception for a row the boundary itself publishes remains.

Each task row is pinned at its first read. The store still has no task-row history from which to reconstruct unread rows at the transaction start.

## Next step

Verify the published PR checks and archive pinned isolation artifacts.
