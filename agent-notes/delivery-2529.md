<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2529 with focused coverage | Evidence: TestIndexedListRepeatedBoxedWrite and both existing indexed list tests passed. Median direct Go time at 1000 rows went from 39424 to 136.7 ns per update across three samples.
- [x] Publish the issue fix to a separate PR against master | Evidence: PR #2557.
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/types: writing one element of a list that holds strings, objects or lists copies it at 3x to 5x the cost on Toast

## State
The focused regression passes. CI found that the two-element constructor returned before propagating finalization information in types/list.go. Use the same metadata update for both allocation paths.

## Decisions and why
Share immutable backing elements and keep replaced references out of the base so published aliases can still be read concurrently.

## Surprises
At 1,000 rows the Go benchmark allocated 24,720 bytes per write. Both the row and the backing list were copied.

## Next step
Verify TestPlainSetRetainsFinalizableProof and the indexed list cases, then follow the PR checks and verify closure.
