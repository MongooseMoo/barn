# ci/suite-pin-checkpoint-settle

## Goal
Move Barn's conformance suite pin (`.github/conformance-suite.sha`) to the merge of
MongooseMoo/moo-conformance-tests#322. That PR makes a checkpoint restart test adopt only the checkpoint
its own test requested.

## State
- The pin moves from the suite's #319 merge to the #322 merge (9d91643). The range also brings in suite #320
  (E_TYPE detail tests for bitwise and shift operators), which matches Barn #1512, merged 2026-11-30.
- Why: Barn CI run 46880188637 (PR #1609) failed `server/empty_fork_checkpoint_restart.yaml`. The cause
  was a late checkpoint that `server/dump_database.yaml` had requested earlier on the same managed
  server. The full investigation is in `agent-notes/fix-campaign-1409.md` on fix/campaign-1409.

## Next step
Wait for this PR's checks and the merge queue.
