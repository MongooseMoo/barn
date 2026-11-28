# perf/1261-small-maps

## Goal

Fix issue #1261: `types.NewMap` allocates small flat maps as two heap objects
(goMap header + []flatEntry) and `NewEmptyMap` allocates a fresh header per
call. Open a PR against master; do not merge.

## State

- `types/map.go`: one shared immutable empty-map payload for `NewEmptyMap` and
  `NewMap` with no pairs. Small `NewMap` finds each pair's slot with stack
  arrays (hashes, slots, first-occurrence indices), then allocates once at the
  exact distinct size. It fuses header and entries through `newFlatMap` only
  at the sizes where that costs no more bytes (`newMapFusesSize`). The
  >16-pair path no longer allocates a header it then throws away.
- Tests: `types/map_constructor_test.go` (allocation counts, layout table
  measured against the allocator, NewMap equal to sequential MapSet including
  repeated and case-folded keys, shared empty payload never changed,
  concurrent readers of the empty payload under -race). Benchmarks in
  `types/map_update_bench_test.go` gained size 0, a duplicate-key variant and
  `BenchmarkNewEmptyMap`.
- Local: gofmt clean, `go vet ./types`, `go build ./...`, `go test ./types`,
  `go test -race ./types`, `go test ./db/format ./db/store` pass. `go test
  ./vm` fails `TestProfileSeparatesTasksWithTheSameStack` and
  `TestSplicedCallsAndOneCodeTryDoNotAllocate` on this Windows workstation;
  both fail the same way on unchanged origin/master (checked by stashing the
  map.go change). No agent-note or issue mentions them.

## Findings (in order)

- Issue claims checked against origin/master `types/map.go`: NewMap (then at
  :778) allocates `&goMap` up front (:779), a separate `make([]flatEntry, 0,
  len(pairs))` (:782), and for >16 pairs discards that first header when the
  bulk form succeeds (:814). NewEmptyMap (:833) allocates a 96-byte header per
  call. All confirmed. PRs #1271/#1277/#1279 touched map.go but not NewMap.
- Empty-map sharing is safe: the only state written after construction is
  `rootOnce`/`root` (toastRoot, a sync.Once) and `finalizableResolved` (only
  read when `finalizable` is unknown). The shared payload resolves its lookup
  tree at package init and has `finalizable = finalizableNone`, so no reader
  writes to it. grep found no code outside `set`/`buildIndexed` that writes
  goMap fields, and both of those write only maps they just allocated.
- Fixture: C:/Users/Q/code/barn/mongoose_fresh2.db, 101244108 bytes, sha256
  33201970097d3d2d2bfc0d5f875f087d587601bf8255ef31ef19b416d65ac925.
- Baseline memory-report (origin/master, 3 runs; counts do not depend on CPU
  load): heap_objects 2619533 / 2619528 / 2619488, heap_alloc 293664072 /
  293664200 / 293643064.
- First attempt (all small maps fused through newFlatMap): heap_objects
  2344801 (-274.7k) but heap_alloc 295288672 (+1.6 MB). Cause, measured per
  size: the fused object is rounded to a Go size class, and objects >512 B
  get an 8-byte malloc header. So fused costs more bytes than header +
  separate entries for n = 3, 8, 9, 10, 11, 12, 13, 15. Examples: n=3 288 vs
  272, n=8 576 vs 544, n=12 896 vs 800. It costs the same or less for
  n = 1, 2, 4, 5, 6, 7, 14, 16. `set()` already has this cost; this PR does
  not touch it.
- Shrinking the goMap header would not fix those sizes: at 88 or 80 bytes,
  fused n=8 still rounds to 576 (> 544), and n=9, 10, 11, 13 and 15 still
  cost more. Fusing them without a byte increase would need a header of 64
  bytes or less, which means a different small-map payload type (the
  optional item 4 in the issue).
- Second attempt (dedupe into a 16-entry stack array, then copy): the
  16 x 56 B array is zeroed and copied on every call. The CPU was at 96-100%
  so timings were noisy, but sizes 8 and 16 looked slower. Replaced it with
  slot-finding on 128 B of hashes plus two 16 B index arrays, then filling
  the exact-size map directly.
- Final memory-report (3 runs): heap_objects 2407009 / 2406952 / 2406938
  (-212.5k, -8.1%), heap_alloc 293608256 / 293602264 / 293602216 (-55 KB).
  pprof inuse_objects for NewMap: 549023 flat before, 107274 after (the rest
  moved to the allocateFlatMap instantiations as single objects).
- Microbenchmarks: allocs/op and B/op are exact. The CPU was at 96-100% the
  whole time (shared with CI runners), so ns/op varied by 45-600%. Base and
  new test binaries ran interleaved 8 times; the minimum ns/op per benchmark
  is recorded in the PR. A second interleaved run of 15 at -cpu=1 for sizes 1
  and 8 flipped the sign of their small deltas, so neither changed measurably.

## Decisions and why

- Per-size layout instead of fusing everything: the brief forbids any
  allocation rise in touched code, and the full fusion raised live heap bytes
  by 1.6 MB on Mongoose. The issue's acceptance gate (>= 230k fewer objects)
  assumed full fusion. Byte-neutral gives -212.5k, so the PR says "Refs
  #1261" and names what remains.
- The layout table is hardcoded but checked by measuring both layouts in
  `TestNewMapLayoutIsTheSmaller`, so a Go release with different size
  classes fails the test instead of silently regressing.
- NewMap does not compute `finalizable` up front (proposed in the issue):
  the issue names no measured cost for the lazy scan, and the scan does not
  allocate.

## Surprises

- The malloc header for objects over 512 B in Go 1.22+ is why old n=16
  costs 1120 B (96 + 1024) and fused n=16 costs 1024 B.
- On Windows 386 the two-entry fused layout measured 160 B against 144 B
  split. The allocation regression now passes with a pointer-width-specific
  layout table on Windows 386 and amd64.

## Next step

- Watch PR CI; fix any red.
- Remaining (not in this PR): a smaller payload for small immutable maps
  would let sizes 3, 8-13 and 15 be one object without a byte increase. That
  is a design change.
