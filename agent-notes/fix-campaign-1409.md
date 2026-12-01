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
