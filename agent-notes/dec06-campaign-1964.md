<!-- codex-stop: 01a24df9-15c4-7ca0-8c81-8083f2adeed3 -->
- [x] Preserve byte-size caches through list insertion and deletion and reuse the empty list for empty slices and singleton deletion. | Evidence: `PASS: TestListMutationByteSize` and `PASS: TestListMutationEmptySingleton`.
- [x] Run the authored regression tests and record before-and-after benchmark results. | Evidence: both benchmark runs ended in `PASS`. Samples are below.
- [x] Draft the pull request body with the closing reference. | Evidence: the draft below ends in `Closes #1964`.
- [ ] Observe terminal checks on the published pull request head.

## Goal

Fix [Barn #1964](https://github.com/MongooseMoo/barn/issues/1964) from `dec06-campaign/1964`. The campaign parent publishes and enqueues the pull request.

## State

`Value.InsertAt` and `Value.DeleteAt` used to drop the cached byte size. In `builtins/lists.go`, `listinsert`, `listappend`, and `listdelete` pass the resulting list to the task quota check. Dropping the cache caused that size read to walk the list again. The mutation results now carry forward an adjusted cache when the source size is known.

`go test ./types -run '^TestListMutation(ByteSize|EmptySingleton)$' -v -count=1` returned `PASS` and `ok github.com/MongooseMoo/barn/types 0.950s`. The tests check cold and cached lists, nested elements, aliased backing storage, and empty results with zero allocations.

`go test ./types -run '^$' -bench '^BenchmarkListMutationByteSize$' -benchmem -benchtime=150ms -count=5 -cpu=1` measured mutation plus a byte-size read on Windows amd64, Ryzen 9 5950X, Go 1.27.1. Each row stayed at two allocations per operation.

| Operation | Before samples, ns/op | After samples, ns/op | Median before → after, ns/op |
| --- | --- | --- | --- |
| Insert into 32 elements | 395.3, 444.2, 485.0, 494.5, 490.0 | 283.6, 355.5, 363.4, 354.5, 351.3 | 485.0 → 354.5 |
| Delete from 32 elements | 448.6, 586.8, 562.3, 455.0, 465.1 | 327.6, 334.7, 330.2, 323.3, 320.6 | 465.1 → 327.6 |
| Insert into 1,024 elements | 11101, 10648, 9162, 10194, 8941 | 4701, 4536, 4483, 4391, 4441 | 10194 → 4483 |
| Delete from 1,024 elements | 11157, 11274, 10945, 10597, 10233 | 5429, 4555, 4328, 4950, 5029 | 10945 → 4950 |

## Decisions and why

Adjust a known size by the size of the single changed value. Leave a cold source and result lazy. Return the existing empty singleton for an empty slice and for a valid deletion from a one-element list.

## Surprises

The mutation benchmarks still include allocation and element copying. The cache removes the separate size walk.

## Next step

The campaign parent publishes the branch and opens the PR. Monitor checks on the published head.

## Pull request draft

Preserve a known list byte size across insertion and deletion by accounting for the one changed value. Cold lists still compute their size on demand. Empty slices and deletion of a singleton reuse the shared empty list.

The focused tests cover cached and cold sources, nested element sizes, aliased source storage, and allocation-free empty results. For a cached list of 1,024 elements, the median time for mutation followed by a byte-size read dropped from 10.19 to 4.48 µs for insertion and from 10.95 to 4.95 µs for deletion across five local samples.

Closes #1964
