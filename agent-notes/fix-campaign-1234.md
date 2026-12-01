# Issue 1234

## Goal

Confirm current ordered map markers and range costs, then address remaining measured work while preserving semantics and immutable results.

## State

Merged #1279 already replaced whole-map materialization with warm tree ranks and bounded pair traversal, including the former Unicode/escape first-match behavior. It recorded 43.06 ns and zero allocations for the two warm boundaries and 874.4 ns and one allocation for a six-pair rank-and-copy operation. Current VM range reads still allocate an intermediate slice before copying those pairs again into the result map. Test that remaining cost without changing comparison, map ordering, or the frozen iterator view.

Current master measurements confirmed about 39.95 ns, zero allocations for two warm boundaries and 724.5 ns, 288 bytes and one allocation for the six-pair rank-and-copy benchmark. The report's unpadded MOO keys mean that the actual k100..k105 interval includes the shorter labels and their longer numeric suffixes, so it produces more than six pairs.

## Decisions

Reuse rank-based AppendMapPairs and NewMap. Collect up to 64 pairs on the stack and let NewMap copy them into the owning result. This covers the issue's observed 56-pair interval. Larger intervals use the existing heap-backed buffer. The full-map visitor in #1633 serves a separate unordered scan. The ordered tree construction policy, marker and assignment paths, mixed-key ordering and empty-map validation are unchanged.

## Verification

The benchmark from the issue selected 56 entries, confirmed by the focused test. Median times from 16 alternating samples on Windows were 20.70 to 17.25 ms, with 14.56 to 8.70 MiB per operation. Marker and point-read controls showed no significant timing change. The warmed result-only six- and 56-pair microbenchmarks each removed one allocation, with 672 to 384 and 6,624 to 3,552 bytes. The 200-pair control retained its allocation and byte counts. Ten race-enabled repetitions passed the mixed key, empty and descending interval, insertion-order and immutable map version tests (types 2.189s, VM 2.101s).

## Surprises

A cold map version still constructs its ordered tree on first ordered access. The zero-allocation marker result is for a warmed tree. The test that checks empty markers uses ordinary `m[^..$]` and keeps its current result. The separate argument typing case #1207 remains governed by its own validation and PR.

## Next step

Publish with Refs #1234 and follow exact-head CI. The ≤1.5× Toast comparison remains open. The Debian WSL oracle did not start its file probe (`execvpe(/usr/bin/stat) failed: I/O error`). Raw measurements and probe details are in `G:/barn-sol-campaign/evidence/1234`.
