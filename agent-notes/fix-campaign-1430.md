<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair database dump publication and snapshot coverage. | Evidence: eight focused validation, retention, alias, and recovery tests pass.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1430

## Goal

Validate a complete database dump before publishing it at the output path.

## State

The CLI calls `internal/dbtool.dumpDatabase`, which creates the requested
target before writing or verifying it. Its writer receives just the store
snapshot. On verification failure the previous target is already gone. Its
reload also pairs the new database with any old WAIF sidecar at that path.

Reuse the format package's checkpoint target lock and durable pair
publication. Stage into a unique file in the target directory and validate
the database and matching sidecar before publication. Move the existing
fuzzer's persistence capture into production so the dump also preserves
queued and suspended task state and anonymous objects reachable from it.
Compare connection records with the existing persisted-state comparison.
Reject output paths that alias any source database, identity-sidecar,
publication-journal, or lock-sidecar path. A different basename can still overwrite input
if the output publisher appends a companion suffix or the target is a link.

#1429 will change lock acquisition inside `beginCheckpoint`. The dump uses
that function's existing acquisition boundary, with its unique-staging
choice after the lock and recovery.

## Stale sidecar

The first focused run confirmed the shared publisher rejects a previous
database with a mismatched sidecar before journal creation. For a verified
dump only, retain the previous database bytes as a standalone recovery
generation when its companion fails the digest check. This keeps the old
database available if publication is interrupted and replaces the stale
sidecar only after the complete new pair has been verified.

## Verification

Before the repair, the forced verification failure replaced the existing
target and both source aliases were accepted. The revised tests preserve
the existing target on validation failure and reject the source name, a
hard link, a symlink, and collisions through either path's companion
suffixes. The full roundtrip retains queued and suspended
tasks, a connection record, task-only anonymous objects, and the WAIF
identity shared by the tasks and a property. An injected sidecar rename
failure restores the previous database bytes and leaves no recovery
journal.

## Next step

PR #1593 is published. Publish the lock-sidecar alias revision and verify
CI and the checkpoint durability evidence. The publication and locking
branches merged cleanly in a local merge-tree check. Use #1429's named
lock suffix when both changes are on the default branch.
