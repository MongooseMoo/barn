<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Fix verb lookup diagnostics for multiple inheritance. | Evidence: The focused display regression reproduced the broken secondary path and missing leaf before the fix and passed afterward.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify a two-parent queue merge and issue closure.

# Barn #1502 verb lookup inheritance paths

## Goal

Show the actual inheritance chain to a verb definition and the actual search order for misses.

## State

The `barn verb-lookup` CLI calls `internal/app/app.go:312`, which calls `VerbLookupCommand`. Its two diagnostic loops select `currentParents[0]`, whereas `StoreTxn.walkVerb` visits all parents using depth-first search in declared parent order and skips repeat visits. A definition found on a secondary branch is therefore printed as if it had no valid ancestry path. A miss omits secondary branches entirely.

## Decisions and why

Use a diagnostic-only traversal with the resolver's visit order. Keep `FindVerb` as the authoritative selector. The general `StoreTxn.Ancestors` API is breadth-first and cannot provide the exact path or miss order.

## Surprises

In a diamond, a node reached from the first parent's ancestry must retain that route even if it is also present later in the receiver's immediate parents.

## Next step

The CLI regression covers a secondary-parent definition, a shared ancestor reached first through the first parent's branch, and DFS order on a miss. The fixed test passed (`ok github.com/MongooseMoo/barn/internal/dbtool 0.210s`). Publish the independent PR and watch CI.
