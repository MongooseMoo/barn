# perf-1233: O(N^2) WAIF dedup in collectDirectFinalizationRoots

## Goal
Fix issue #1233 and open a PR against master (not merged).

## State
Fix implemented and measured; PR opened (see branch `perf/1233-waif-dedup`).

Issue claims checked against origin/master:
- `vm/anonymous_gc.go` `collectDirectFinalizationRoots` called
  `pendingFinalizationValueInList(ref, *waifs)` (a linear scan) for every WAIF
  visited: true. K distinct WAIFs in one value/frame cost K(K-1)/2 `Equal` calls.
- WAIF `Equal` is identity equality (`types/waif.go` `waifRep.equal` compares
  `identity`), so deduplicating by `WaifIdentity` in a map is exactly equivalent.
- The scan was redundant on the VM paths: `appendPendingFinalizationRoots`
  dedups again via `vm.pendingFinalizationWaifIDs` and `recordPendingWaif`
  (`vm/waif_gc.go`), keeping the first occurrence. True.
- Only non-VM caller needing in-call dedup: `CollectDirectFinalizationRoots`
  (`engine/waif_lifecycle.go` `deferPendingWaifs`, retained in
  `PendingWaif.DirectRoots`, ordered input to `canonicalWaifRoots`).
- Not checked: the issue's bench_differ Toast numbers (brief: microbenchmarks
  are the measurement for this issue).

Change (`vm/anonymous_gc.go`):
- `collectDirectFinalizationRoots` appends WAIFs without dedup; the VM paths'
  `appendPendingFinalizationRoots` removes duplicates in O(1).
- `CollectDirectFinalizationRoots` dedups through `directWaifRoots`: linear
  scan up to 8 WAIFs, then a `sync.Pool`ed identity index.
- Deleted `pendingFinalizationValueInList` and
  `collectDirectFinalizationRootsFromVM` (no other callers).

Measurement: interleaved base/after test binaries, 6 runs each, CPU load
53-97% (shared workstation). Allocs/op identical on every row.
| row | before | after |
|---|---|---|
| Waif/256 Direct/Value/Frame | 213/225/227 us | 32.6/27.7/33.3 us |
| Waif/1024 Direct/Value/Frame | 3.29/3.25/3.23 ms | 120/123/129 us |
| Waif/4096 Direct/Value/Frame | 51.2/52.3/54.5 ms | 630/619/645 us |
| Waif/8 Frame | 684 ns | 481 ns |
B/op: Direct 256/1024/4096 +0.4/+0.7/+0.7% (pool refill after GC drops idle
pool entries); every other row unchanged.

## Decisions and why
- Rejected: recording each root straight into the VM (the issue's proposal).
  It changes PendingFinalizations order (anon refs of one collection are
  appended before its WAIFs today), which `vm/pool_review_test.go`
  (`TestPoolReviewFinalizationAlternatingValueShapes`,
  `...ConcurrentIsolation`) pins. Kept the scratch structure so order is
  exactly as before.
- First attempt gave the scratch its own index map; allocs rose on Waif/256+
  rows (4096: 16 -> 61 allocs). Fixed by removing dedup from the VM scratch and
  pooling the Direct index (pooled at any size; sync.Pool drops idle entries
  across GCs).
- Review found the interim traversal could put 600 references to only 300
  identities into scratch. The final VM traversal uses its existing
  finalization identity index, adds only new candidates to scratch, and keeps
  the separately drained WAIF queue. The Direct index pool retains maps up to
  4,096 entries to avoid carrying a large clear into later collections.

Ten interleaved Windows samples at 256, 1,024, and 4,096 distinct WAIFs compared
the final change to the original PR. Warmed Value and Frame medians were
47–52% lower and measured zero bytes allocated per operation. Benchstat did
not detect a significant Direct timing change. The focused tests cover
scratch bounds, finalization order, and draining and refilling PendingWaifs.

## Surprises
- Local Windows `go test ./vm` fails `TestProfileSeparatesTasksWithTheSameStack`
  and `TestSplicedCallsAndOneCodeTryDoNotAllocate` on unmodified origin/master
  too (checked with the change stashed). Not caused by this diff.
- Workstation load swung 53-100% during runs; separate before/after runs moved
  untouched rows +/-15%, so the recorded comparison is interleaved.
- PlainFrameFinalization measured +4-7.6% after, but `go tool objdump` shows
  the instructions of `collectPendingFinalizationsFromFrame`,
  `visitFinalizableCandidates` and the benchmark body identical in both
  binaries; only the function address moved. Code placement, not the change.

## Next step
Verify required CI and the queue result on the repaired PR.
