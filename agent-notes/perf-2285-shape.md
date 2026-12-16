<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Trace definition shape guards and control paths against issue 2285. | Evidence: store_resolve_cache.go, store_hot_read.go, store_txn_validation.go and engine/elle_boundary_workload_test.go.
- [ ] Validate only affected ancestry for cached resolutions and hot renewals.
- [ ] Demonstrate stale-path rejection and unrelated-path reuse, then commit the isolated changes.

# Goal

Avoid invalidating cached ancestry for unrelated edits while preserving genuine dependencies.

# State

Fresh shared lookups, commit validation and hot renewal currently reject unrelated schema edits. beforeFirstOwn already replays precise marks for ordinary writers. Memo users that never take an object still depend on the global clocks.

# Decisions and why

Keep the epoch as a fast indication that nothing changed. After an advance, check each scanned object's verb list or property shape and the queried clear flags. Preserve immutable path evidence through renewals, including evicted and negative entries. Use the pinned checker and its held missing-dispatch pair to exercise a separate per-chain-shape fault.

# Surprises

FlagInvalid changes validity even without editing a definition. Include it in shape notifications. Property clear flips can move a resolution without changing propertyShapeVersion.

# Next step

The original tests failed on E_INVARG with both memo shape conflicts reporting #-1 after an unrelated edit. A second test dispatched through invalidated #1 to #0. The new per-chain-shape case shares the pinned two-row projection with the hot-memo-guard control. Implement targeted guards and run both controls.
