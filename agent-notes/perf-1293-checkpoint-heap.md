# perf/1293-checkpoint-heap

## Goal

Fix Barn issue #1293 (perf/checkpoint: SnapshotWithRoots and WriteDatabase
bloat live heap, stall commitGate, allocate per dump) and open a PR against
master without merging it.

## State

All bundled costs fixed; unit tests, race on db/store, vet, staticcheck and
golangci-lint pass locally. Dump bytes identical to master on the Mongoose
fixture. Next: commit, real-workload harness A/B, PR.

Issue #1293 bundles these costs (checked against origin/master code):

1. `types/anonymous_refs.go` `collectAnonymousRefs`: no `MayHoldFinalizable`
   short circuit; the map case calls `value.Pairs()`, which goes through
   `goMap.toastRoot()` (`types/map.go`, `rootOnce`) and caches a
   `toastLookupNode` tree on the live map forever. Confirmed.
2. `db/store/store_snapshot.go` `planAnonymousSerializationLocked`: a fresh
   `refs` map per object. Confirmed.
3. `store_snapshot.go` `rewriteValue`: no `MayHoldFinalizable` short circuit;
   the map case always builds `PairsInInsertionOrder()` and an `out` slice.
   Confirmed (PairsInInsertionOrder does not build the tree, but allocates).
4. `db/format/writer.go` `writeMapContents`: `m.Pairs()` builds and caches the
   tree on every live map written. Confirmed.
5. `writer.go` `writeWaif`: rebuilds the class's `:` name list per WAIF;
   `fmt.Sprintf("r %d"/"c %d")`. Confirmed.
6. `waif_identity_sidecar.go` `writeWaifIdentitySidecarFile`:
   `fmt.Fprintln(writer, identity)` (boxing + `hex.EncodeToString`). Confirmed.
7. `writer_object.go` `fmt.Sprintf("# %d recycled")`, `"#%d"`, `"#%d:%d"`,
   `strings.Join(verb.Names, " ")`; `writer.go` `writeFloat` uses
   `fmt.Fprintf("%.19g\n")`. Confirmed.
8. Issue says `store.PropertyNameKey` should get an ASCII fast path. Wrong as
   an allocation claim: it is `strings.ToLower`, which already returns its
   input without allocating when the string is ASCII with no upper case. Not
   changed.

Not proposed by the issue and not changed: `snapshotObjectValue` and
`snapshotPropertyNamesLocked` allocations (the snapshot's own copies).
Issue #394 (hashing during publication) is a separate issue, out of scope.

### Baseline (origin/master code, new gated fixture test/bench)

Fixture: copy of `mongoose_fresh2.db`, 101,244,108 bytes, SHA-256
`33201970097d3d2d2bfc0d5f875f087d587601bf8255ef31ef19b416d65ac925`.
`db/format/checkpoint_fixture_bench_test.go`, `BARN_CHECKPOINT_DB=<copy>`.

`TestCheckpointFixtureLiveHeap` (CPU load 80% before, 68% after): snapshot
2.05 s, write 1.13 s, dump SHA-256
`69cc9130e8c7a8d87181c9e977edbeb05df71e0e7bb870bdbbf834e5f0f0db6d`; live heap
293.3 MB (2,617,961 objs) before, 422.3 MB (4,229,592 objs) after dropping the
snapshot: retained +128.9 MB, +1,611,631 objects. Reproduces the issue.

`-benchtime=3x -count=6` (load 96% before, 100% after; ns/op is noisy, allocs
are stable):
- CheckpointFixtureSnapshot: 1.23-2.78 s/op, 867.0 MB/op, 1,906,109 allocs/op
- CheckpointFixtureWrite: 0.88-1.43 s/op, 106.56 MB/op, 557,440 allocs/op

Existing format benches, `-count=6` (load 68% -> 100%):
- WaifIdentitySidecarRecords: ~25 ms, 2,315,600 B/op, 96,012 allocs/op
- WriterPrimitivesExperiment/ToastcoreSnapshot: 31,310 B/op, 2,391 allocs/op
- VerbSectionSerialization/objects=10000: 319,675 B/op, 39,489 allocs/op
- VerbSectionSerialization/objects=100: 5,144 B/op, 201 allocs/op

Raw files: scratchpad `base-fixture.txt`, `base-format.txt`.

## Decisions and why

- Map key order for the writer: `Pairs()` is the in-order walk of a tree built
  by `toastLookupInsert`, which drops an entry whose key compares 0 with an
  existing one under `toastMapCompare(.., false)` (NaN float keys compare 0
  with everything). So sorting is only equal to `Pairs()` when the sorted keys
  are strictly increasing. Plan: sort raw entries by `CompareMapKeys`; if any
  adjacent pair is not strictly increasing, fall back to building an uncached
  tree locally. Output is identical in both cases and the live map is never
  given a cached tree.
- `writeFloat`: `strconv.AppendFloat(.., 'g', 19, 64)` equals fmt `%.19g`
  except +Inf (strconv "+Inf", fmt "Inf"); non-finite floats keep the fmt path.

### After the change

`TestCheckpointFixtureLiveHeap` (load 91% -> 71%): dump SHA-256
`69cc9130e8c7a8d87181c9e977edbeb05df71e0e7bb870bdbbf834e5f0f0db6d`, identical
to master. Live heap 293.3 MB before and after: retained +0.0 MB, +35 objects
(was +128.9 MB, +1,611,631).

Interleaved A/B (prebuilt test binaries from a detached origin/master worktree
and this branch, 6 alternating rounds, `-benchtime=3x`; per-round load
67/71, 41/87, 73/97, 76/60, 88/94, 100/99 for master/branch):

| benchmark | master | branch | delta |
|---|---|---|---|
| CheckpointFixtureSnapshot sec/op | 1.697 ± 22% | 1.158 ± 33% | -31.8% (p=0.004) |
| CheckpointFixtureSnapshot B/op | 826.9 MiB | 412.7 MiB | -50.1% |
| CheckpointFixtureSnapshot allocs/op | 1,906.1k | 328.6k | -82.8% |
| CheckpointFixtureWrite sec/op | 1.678 ± 25% | 1.205 ± 23% | -28.2% (p=0.015) |
| CheckpointFixtureWrite B/op | 101.6 MiB | 3.93 MiB | -96.1% |
| CheckpointFixtureWrite allocs/op | 557.4k | 30.2k | -94.6% |

Format benches (`-count=6`, not interleaved, load 68-100%):
WaifIdentitySidecarRecords 96,012 -> 591 allocs/op, 2.21 MiB -> 33.6 KiB;
ToastcoreSnapshot 2,391 -> 50 allocs/op; VerbSectionSerialization/10000
39,489 -> 42 allocs/op. WriterPrimitivesExperiment Int64/String showed
+16%/+20% ns/op in that non-interleaved run; that code (`writeInt64`,
`writeString`) is unchanged. Rechecked interleaved (6 rounds, load 71-100%):
Int64 28.62 vs 28.79 ns (p=0.937), String 15.49 vs 16.62 ns (p=0.937), no
difference. Same run: VerbSectionSerialization/10000 8.51 ms -> 2.99 ms
(-64.9%), /100 -72.4%; sidecar records ~ (p=0.093).

CPU profile, 10 snapshots each: `snapshotPropertyNamesLocked` 3.66 s master,
3.61 s branch (scratch with generation stamps; a first version that cleared
reused maps spent a third of the function in `maps.(*table).Clear`, because
clear costs the map's full capacity).

## Surprises

- Python text-mode writes on Windows turned LF files into CRLF; rewrote them
  with bytes. Use the Edit tool or binary I/O for Go files here.
- Checkpoint reference collection must traverse the same map pairs as the
  writer. A map with finite and NaN keys can retain a storage entry that the
  writer omits. Using the uncached pair traversal keeps the reference set
  consistent without populating a live lookup tree. A focused regression
  covers the omitted anonymous reference.

## Next step

Verify the required checkpoint and cross-engine checks on the review fix.
