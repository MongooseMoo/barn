<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix the read-only memory inspection path | Evidence: the CLI memory case failed on the recovery loader and the focused three-mode test passed after the fix.
- [ ] Publish and verify PR checks, merge and linked issue closure.

# Issue 1472

## Goal

Keep memory inspection from recovering or changing pending database publications.

## State

CLI Run dispatches memory inspection to MemoryReport with the recovery-enabled load function. The existing CLI test exercises pending-publication refusal for eval and dump.

The added CLI memory case failed before the fix: `Run error = load database: read checkpoint publication journal: invalid checkpoint publication journal fields, want ErrCheckpointRecoveryPending`. This shows the inspection entered the recovery path. The read-only loader must refuse the journal before parsing or recovering it.

## Decisions and why

Pass `LoadDatabaseReadOnly` from `MemoryReport`, matching the other inspection modes. The existing application regression now also runs the memory path and confirms that it returns `ErrCheckpointRecoveryPending` and leaves the journal in place. The three-mode test passed after the change.

## Surprises

A linked checkout on G: failed because its index is stored in the full C: shared repository. This independent checkout uses the same origin with Git metadata on G:.

## Next step

Publish the PR and verify checks, merge and issue closure.
