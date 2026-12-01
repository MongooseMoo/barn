<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix the detached staged WAIF property view | Evidence: baseline resurrected both old keys and followed a deleted edge. Fixed regression passed 20 race repetitions.
- [ ] Verify hosted CI and archive pinned isolation evidence.

# Issue 1391

## Goal

Return the complete staged WAIF property image, including deletions and renames, for same-transaction value walks.

## State

Class property deletion and rename stage a complete copy of the WAIF image and remove the old key. Point reads use the staged image, but WaifProperties overlays it on the base image and resurrects every removed key. The VM's ordinary containment walk uses WaifProperties, so it follows removed edges. PR 1620 changes registry and history locking, outside this read method.

## Decisions

At the producing method, clone the staged image when it exists. Keep the already-detached base view for a transaction without a staged image.

## Surprises

The stale map caused a false positive in the ordinary containment walk even though the same transaction had removed the only edge. The regression checks that a rename still preserves the edge under the new name and that mutating the returned map cannot change the transaction.

## Next step

Publish the focused repair and archive exact-head isolation artifacts.
