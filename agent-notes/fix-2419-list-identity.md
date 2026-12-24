<!-- codex-stop: 01a29af8-fc4b-7f11-9c82-1cba546e1ae6 -->
- [x] Resolve #2419 in an isolated Barn worktree with regression coverage and a comparison benchmark. | Evidence: TestIdenticalSkipsSharedList failed before the change and passed afterward. TestIdentical passed both times.
- [ ] Commit and open a PR against master closing #2419.
- [ ] Verify green PR checks, merge through the queue and confirm issue closure.

# Goal

Avoid walking a list when a property write compares it with the same list.

## State

The list case now returns true for a shared payload before asking for elements. BenchmarkIdenticalSharedList measures one comparison of a list of 3,000 integer pairs with itself. On Windows amd64 the median of five 300 ms runs fell from 59,951 to 4.080 ns/op with zero allocations in both runs. This measures only Value.Identical. The issue reports identical MOO results and attributes 92% of CPU samples to that function.

## Decisions and why

db/store/store_txn_properties.go:695 already checks for an unchanged value. Short-circuit the list case in types/value.go:285 so recursive comparisons and other callers also benefit. Keep distinct payloads on the existing strict comparison path.

## Surprises

types/list_indexed.go:40 copies the base on first materialization. Its cache makes traversal observable without timing assertions.

## Next step

Publish only the Barn fix, tests and this note. Use the MERGE queue after CI passes.
