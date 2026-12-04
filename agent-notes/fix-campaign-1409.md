<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify reset and allocation contract with ordinary lifecycle operations. | Evidence: both direct and committed recycle fixtures returned live #2 where the next free ID was #3.
- [x] Verify the repair and draft for publication. | Evidence: focused store test passed ten runs, package 1.258s.
- [ ] Monitor published CI.

# Barn issue 1409

## Goal

Keep recycled IDs and LowestFreeID consistent after ResetMaxObject.

## State and decisions

The wizard reset builtin calls Store.ResetMaxObject, which holds the directory's exclusive lock and rewinds the numbered maximum and allocation high-water mark. The recycled list is unchanged. The renumber builtin consumes LowestFreeID, which prefers recycled entries without validating the slot. Direct creation publishes through the locked writer and can reuse the rewound ID; a staged snapshot create continues to have the existing allocation-conflict validation. The fix is scoped to the recycled index and lookup.

Renumber checks whether the destination has no occupied numbered image or a recycled one. Use the existing LowestFreeID fallback predicate for both index maintenance and lookup, also preserving the exclusion for anonymous identities. Store.mu already excludes the decentralized recycler and recycled-list reader during reset.

The regression covers direct and transactionally committed recycle, trailing index removal, direct replacement, ordinary staged creation and retained interior free slots. Both previously returned live #2. Next step is publishing the independent repair and verifying PR CI.

The first draft's additional store_metrics import conflicted with #1573's cleanup of nearby imports. The final in-place filter adds no import and preserves that peer's work.

## CI failure on 2026-12-02 (run 46880188637)

Conformance shard 3 failed `server/empty_fork_checkpoint_restart.yaml::empty_fork_survives_two_checkpoint_restarts`
with E_PROPNF after the first restart. The cause is not this branch's change: the test calls neither
renumber nor reset_max_object, the only callers of the changed Store.LowestFreeID and
Store.ResetMaxObject.

The cause is the conformance harness's checkpoint freshness gate. The shard runs
`server/dump_database.yaml` on the same managed server just before. Its tests request checkpoints
and return without waiting for them to finish. The restart step adopts any `.new` that differs from
the file snapshot taken at the start of the empty_fork test (moo-conformance-tests `runner.py:563`,
`server.py:642-681`). When an earlier checkpoint publishes after that snapshot, the harness copies it
before the test's own dump publishes, and the restarted server lacks `#0.empty_fork_task`.

Evidence: the failing run timed the test at 0.149 s (a passing run: 0.354 s) and the preceding
dump_database_requires_wizard at 0.181 s (passing: 0.043 s). With a 400 ms delay added locally before
checkpoint serialization, dump_database.yaml followed by empty_fork failed 3 of 3 with the same E_PROPNF;
empty_fork alone with the same delay passed. Without the delay, Barn passed the test alone 3 of 3, the
three adjacent files 6 of 6, and the two files under 32 busy CPU processes 8 of 8. Toast (managed WSL
oracle) passed the test.

No Barn change was made for it. The branch was brought up to date with master by a merge.
