<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Measure WAIF reads, writes and containment walks and fix a measured cost | Evidence: exact eight-sample benchmark improved class reads, scalar/list/map writes and mixed containment; targeted race regression passed 20 repetitions.
- [ ] Verify hosted CI and preserve benchmark and isolation evidence.

# Issue 1236

## Goal

Reduce measured WAIF read and collection-assignment costs while preserving observable traversal and transaction behavior.

## State

Current master reproduces the three reported source costs. Containment materializes map pairs and a second children slice even when the cached finalizable bit rules out any WAIF. Class fallback always concatenates a prefixed string before the transaction lookup. Assignment repeats the WAIF property read even in a snapshot that owns the cached image. The local baseline reproduced about 16.81 MB per 200 map writes, about 100,927 allocations per 100,000 class reads, and seven allocations per mixed containment walk.

## Decisions

Use the cached finalizable proof and walk relevant maps in the same tree order as Pairs, key before value, with early termination. Continue reading WAIF referents through the transaction enumeration method and keep identity-based cycle tracking. Reuse the first held flag only for an owned snapshot image, preserving the live direct transaction's second check. Keep one bounded prefixed string in each VM and continue resolving each fallback through the store.

PR 1631 corrects visibility of staged deletions and renames at WaifProperties. The containment walk keeps calling that method. PR 1577 optimizes a separate pending-finalization queue in the store.

## Surprises

The first fixed series slowed scalar writes. Apply the cached proof before entering recursive containment and avoid checking the direct transaction flag on an already-held fast-path write. The final eight-sample series improved scalar writes from 32.45 to 31.22 milliseconds per 100,000 writes and improved all six measured medians.

The local results compare Barn to Barn. Keep the issue open for the cross-engine target until a current differential run measures it.

The managed differential run with 15 successful samples per engine measured the class-read median at 70.55 ms on Barn and 27.12 ms on Toast. The local-copy control measured 8.46 ms and 3.03 ms. The Windows VM CPU profile sampled 9.15 seconds, including 3.59 seconds in transaction property resolution and 1.42 seconds in dependency replay within that lookup. Evidence is in `G:/barn-sol-campaign/evidence/waif-1236-class-read-profile.md`.

Class fallback now uses the existing combined lookup and keeps the own-property absence dependency. Ordered baseline/candidate/candidate/baseline Barn class-read medians were 70.55, 65.89, 66.64 and 69.86 ms. Candidate map and list assignments remained substantially faster than Toast. Two VM WAIF tests and four store combined-lookup tests passed. Class reads remain 2.35–2.46 times slower than Toast in the candidate cohorts.

The pinned Elle checker accepted the append and register histories for all three healthy seeds. Seed 412 recorded 811 parallel paths, 677 exclusive paths, 6 hot renewals, and 5,576 writer property memo hits. The checker also accepted pruning, room membership, and mixed contention histories. Raw histories, manifests, and fault outcomes are under `G:/barn-sol-campaign/evidence/1236/class-read-elle`.

## Next step

Finish the pinned isolation run and preserve the raw evidence. Generic read-side property memo dependency replay remains a separate optimization target.
