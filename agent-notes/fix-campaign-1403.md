<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Measure and address exclusive locking in renewal validation | Evidence: baseline blocked behind a read lock, fixed test passed 20 race repetitions, and median reader acquisition fell from 172.20 to 45.91 ns.
- [ ] Verify hosted CI and archive the pinned isolation results and controls.

# Issue 1403

## Goal

Reduce measured renewal validation contention while preserving publication exclusion and conflict reporting.

## State

Hot renewal and the irreversible-effect boundary both call validateReads with an exclusive store lock. The validators are shared with ordinary commits, which already hold one read shard plus commitMu. Exclusive writers require every shard, and shared publishers hold commitMu from validation through publication. Task rows have their own trailing leaf lock, used in both paths.

Mutable dependencies are covered by the same locks the existing shared commit route uses. Conflict maps and metadata belong to the transaction, scoring hot properties holds hotProps.mu, object conflict history headers use history.mu, WAIF images use the per-value mutex, and external epochs and player watermarks are atomics. The live snapshot retains its read timestamp while validation runs.

## Decisions

Measure complete hot-renewal rounds under a concurrent ordinary reader and separately record reader acquisition. Reuse the shared commit lock order for the standalone validation wrapper while retaining task-row lock order and every validator.

## Surprises

Reader acquisition improved in eight paired samples, while complete renewal time under the probe stayed statistically unchanged. A separate boundary regression verifies transaction ownership, error classification and both ordered object/task-row conflict records when both dependencies change.

## Next step

Publish the scoped repair and verify exact-head CI and pinned isolation controls.
