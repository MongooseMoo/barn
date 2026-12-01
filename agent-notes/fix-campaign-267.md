<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Distinguish staging from commit and identify independent allocation cost | Evidence: privatizeCached and all staged write constructors and consumers.
- [x] Measure and verify the scoped repair | Evidence: staged and committed benchmark pairs and focused race check.
- [ ] Verify pinned hosted Elle and managed conformance.

# Barn issue 267

Trace property writes through transaction staging and publication using bounded fixtures.

Current `privatizeCached` already copies the Object header only. `writeLocalSlot` elides an identical non-clear value and otherwise requests the property facet. Merged #1387 already shares the compact numbered-property base during staging. Open #1604 separately addresses verb backing storage copied at publication. The historical deep-clone stack cannot be assumed to describe current staging.

Each staged property write still allocates a record with the same value both in the record and inside its Property. Every constructor and normal replacement stores identical values. Net-no-op removal retires the cached record without publishing it. Commit, map-key validation, read renewal and WAIF root visitation can use the existing Property value as the sole copy.

Removed the duplicate field. Retained original-slot state, property flags and metadata, versioning, per-key map merge, hot renewal, and finalizable-value visits. The existing focused race checks for private slots, map keys, local write and elision passed.

Three 100 ms runs per side saved 16 B/op at every measured private-slot size (8, 64, 256, 1,024), both with and without commit. First-write staging was 1,888 → 1,872 B/op and 13 allocations. At 64 slots staging plus commit was 6,872 → 6,856 B/op and 21 allocations. The single-property fixture's commit-inclusive median was 3,960 → 3,943 B/op. Timing varied, so these runs support an allocation-size claim only. Raw before/after output: `G:/barn-sol-campaign/evidence/267-before.txt` and `267-after.txt`. Keep #267 open for the 16-player profile criterion.
