<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace definition shape guards and control paths against issue 2285. | Evidence: store_resolve_cache.go, store_hot_read.go, store_txn_validation.go and engine/elle_boundary_workload_test.go.
- [x] Validate only affected ancestry for cached resolutions and hot renewals. | Evidence: TestMemoChainUnrelatedEdits and the ten TestMemoChainWaifWriter cases. Focused Linux race run passed three repetitions.
- [x] Demonstrate stale-path rejection and unrelated-path reuse, then commit the isolated changes. | Evidence: the paired WAIF matrix, three healthy Elle seeds, five rejected fault histories and both rejected projections.

# Goal

Avoid invalidating cached ancestry for unrelated edits while preserving genuine dependencies.

# State

Fresh shared lookups, commit validation and hot renewal now check the scanned paths after an epoch change. beforeFirstOwn already replays precise marks for ordinary writers. Memo users that never take an object, including WAIF-only writers, keep the deferred path through hot renewal. A snapshot older than the latest shape notification still uses its own ordinary walk on a new lookup. Only unowned snapshots advance the shared proof. A changed verb list or property shape on a scanned object can still invalidate a different name on that object.

# Decisions and why

Keep the epoch as a fast indication that nothing changed. After an advance, check each scanned object's verb list or property shape and the queried clear flags. Preserve immutable path evidence through renewals, including evicted and negative entries. Use the pinned checker and its held missing-dispatch pair to exercise a separate per-chain-shape fault.

# Surprises

FlagInvalid changes validity even without editing a definition. Include it in shape notifications. Property clear flips can move a resolution without changing propertyShapeVersion.

# Verification

The original tests failed on E_INVARG with both memo shape conflicts reporting #-1 after an unrelated edit. A second test dispatched through invalidated #1 to #0. A paired Go overlay using the previous guards failed four WAIF cases. It rejected an unrelated schema change at commit and refused a valid hot renewal. It also allowed a commit and a renewal through invalidated #1. With these changes all ten cases pass. Both direct commit and hot renewal accept unrelated changes and reject shadows, clear flips, reparenting and invalidation, with the WAIF unchanged on abort.

Debian, pinned JAR verified, Java 21, 40 rounds. scripts/check_elle.py exited 0. The list-append and rw-register models each returned true on seeds 412, 395 and 396. Aggregate manifest counts in that order were 612/582/593 verb_memo, 12/5/9 hot_renewal, 814/809/815 parallel, 481 suspends and 14 forks per seed. The hot-memo-guard, property-shapes, verb-memo, resolution-absence and per-chain-shape controls each returned false, as did both isolated hot-memo projections. The new fault fired once. Raw histories, manifests, witness directories and results.json are under /tmp/barn-2285-paths in Debian.

# Next step

Integrated CI covers the combined branch. These are targeted validation results, with no gameplay performance assertion.
