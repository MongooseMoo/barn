<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify reader lifetime, ordering and history floor. | Evidence: actual registration gate, current snapshot overlap and both still-visible object versions exercised.
- [x] Measure and verify a scoped change. | Evidence: fixed floor benchmark 555.0 to 386.7 ns/op, concurrent readers 2.617M to 2.863M reads/s, no significant mixed commit-time change.
- [ ] Monitor published CI and preserve pinned Elle results.

# Barn issue 1402

## Goal

Reduce reader-shard lock acquisition in history floor calculation while preserving safe reclamation.

## State and decisions

Snapshot admission takes a shared store shard, then a shared floor-gate shard, then the timestamp-shard mutex. The floor scan takes the exclusive floor gate while object and WAIF publication retain their existing store locks. Release deregisters under the timestamp-shard mutex alone, drops that mutex, and only then considers history pruning. Under the exclusive floor gate the set can only shrink, and each timestamp shard publishes its oldest atomically. The current scan redundantly locks the timestamp shards. Two existing interleaving tests currently use those redundant locks as pauses, so they need synchronization that retains their original assertions.

The floor scan now uses the shared atomic minimum walk under the unchanged exclusive gate. The registration test pauses real admission inside that gate and confirms two live snapshots still see their respective versions following publication. The WAIF test uses the real gate in ordinary builds and the existing Elle-only probe after floor sampling to preserve the precise stale-floor race. Ordinary, tagged and race selectors passed ten runs; the tagged race regression also preserved live objects across 2,855 concurrent commits and 230,994 reads.

Windows Go benchmarks with five Ps, four concurrent readers and one writer, ten 200 ms samples per version, and benchstat. Isolated floor cost went from 555.0 to 386.7 ns/op (-30.32%, p<0.001), with zero allocations. Mixed median commit time was 15.89 to 14.97 µs (p=0.579), while reader throughput rose from 2.617M to 2.863M reads/s (+9.40%, p=0.005). Mixed allocation counters include all four readers and read throughput varied. They increased 4.98% B/op and 5.15% allocs/op per measured writer commit. Raw comparison is under `G:/barn-sol-campaign/evidence/issue-1402`.

## Next step

Publish the independent scope and verify the hosted build, conformance and pinned Elle controls. Open competing titles were checked for history-pruning changes and no competing reader-floor PR was found.
