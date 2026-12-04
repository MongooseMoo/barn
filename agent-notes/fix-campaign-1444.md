<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Measure and repair pending finalization scans | Evidence: a mixed closure fixture measured 2026.2 to 470.7 microseconds over ten alternating runs, and the order and membership regression passed.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1444

## Goal

Reduce work under the store lock while preserving pending closure membership and order.

## State

The server wires runtime shutdown finalization handoff directly to the store append. The append walks every queued WAIF closure for each incoming WAIF and rebuilds the queued anonymous closure for each incoming direct anonymous value, all under the exclusive store lock. Distinct composite values remain queued. A replacement preserves slice order and can remove prior direct roots. WAIF coverage tracks identity while separate backing values can represent one identity, so removal must also remove old contributions when its graph differs.

## Decisions and why

Cache closure coverage within each append under the existing lock. Count the queued roots contributing each WAIF identity and remove contributions as roots are replaced. Merge anonymous reachability incrementally, rebuilding only if a WAIF replacement can invalidate it. Continue to choose retained values in their original order.

The mixed graph has 64 queued and 32 incoming direct roots, six-link branches and eight replacements. Ten alternating runs on Windows amd64 at two CPUs measured 2026.2 to 470.7 microseconds (76.77% less) and 10,003 to 1,436 allocations. The timer covers the append with uncontended acquisition and excludes fixture reset, so it approximates time under the existing exclusive lock. The order and membership regression passed ten runs. Raw samples are in G:/barn-sol-campaign/evidence/1444.

## Next step

Publish and verify checks, including the pinned Elle workflow, then track the two-parent merge and linked issue closure.
