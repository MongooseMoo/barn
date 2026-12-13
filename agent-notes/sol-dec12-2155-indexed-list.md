<!-- codex-stop: 01a26c60-eae3-72b1-bd15-901db52fd988 -->
- [x] Verify that indexed mutation scales on the compiled MOO producer in #2155 | Evidence: 2,048 writes went from 65.582 to 3.249 ms and from roughly 101,035,277 to 1,967,394 B/op across three samples
- [x] Verify aliasing, type and quota behavior, and checkpoint restoration | Evidence: focused VM tests and race-enabled types tests passed
- [ ] Publish a standalone follow-up and verify required CI and merge

# Indexed list updates

## Goal

Avoid copying the entire list for each integer replacement in the indexed-write loop measured for #2155.

## State

The existing indexed-assignment producer calls Value.Set, which copies the whole array. The 2,048-element compiled MOO control allocated roughly 101 MB across the build and indexed updates, versus 273 KB with indexed reads. The same interpreter path also handles values already visible through other bindings or captured in a continuation.

## Decisions and why

Keep published values immutable. For a large list, use the existing persistent map for integer replacements so each new version only copies the changed path. The source backing retains no overwritten finalizable or boxed value when both the previous and replacement values are integers. Materialize an ordinary list when a consumer requires contiguous elements. Keep reads and byte quotas on the updated logical list.

## Surprises

The benchmark allocates more individual objects after the change because each edit retains a path through the persistent map. It allocates roughly 2% of the baseline bytes and completes in roughly 5% of the baseline time.

The second workload reads each entry immediately after replacement and slices the full logical list at the end. It went from 69.326 ms and 101,085,152 B/op to 4.764 ms and 2,097,067 B/op. Materialization walks the map index without constructing a secondary ordered tree. Focused MOO tests also exercise for-list iteration, unique, append, concat, and equality.

## Next step

Publish the follow-up against master and follow required checks and queue merge.
