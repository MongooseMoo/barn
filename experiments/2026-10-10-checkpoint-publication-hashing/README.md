# Checkpoint publication hashing (issue #394)

Wall-clock latency of a replacing `format.WriteCheckpoint`, which is the work
`server.checkpointWith` runs inside `Runtime.WithCheckpointBarrier`, at three
commits.

## Fixture

`mongoose.db.new` (106,067,660 bytes) is not present in this Linux container,
so these numbers do **not** satisfy the issue's "measure on `mongoose.db.new`"
criterion. They use a stand-in of the same size:

- Source: `toastcore.db`, 2,083,333 bytes, SHA-256
  `da1c3ea32e57857855be94999efba930eaf8d1f5f3cbd04c16165ce7f54fd483`.
- Padded with 1,040 pending-finalization strings of 100,000 bytes each, giving
  a checkpoint of 106,085,886 bytes (within 0.02% of the Mongoose fixture).
- No WAIFs, so the sidecar is a header line. Hash and copy costs scale with
  database bytes, not object shape, so the size match is the relevant one.

The harness is `checkpoint_latency_measure_test.go.txt`. Copy it into
`db/format/` as `*_test.go` and run
`CHECKPOINT_FIXTURE=$PWD/toastcore.db go test ./db/format -run TestMeasureCheckpointLatency -count=1 -v`.
Each run writes one first checkpoint, then times seven replacing checkpoints.
Two interleaved rounds were run per commit (14 samples each).

Host: 4 vCPU Linux container, go1.27.1, `t.TempDir()` on the container's
local filesystem (hard links succeed, so the copy fallback is not timed here).

## Results (ms per replacing checkpoint)

| Commit | Whole-file hashes | Samples | Median | Min |
|---|---|---|---|---|
| `ab78a08` (before #392) | 1 | 516 518 361 318 316 321 366 / 345 317 327 335 362 347 553 | 346 | 316 |
| `800174d` (after #392) | 5 | 789 807 712 662 703 699 664 / 653 702 654 682 677 667 658 | 680 | 653 |
| this branch | 2 | 436 388 417 393 389 386 401 / 383 405 408 425 408 385 389 | 397 | 383 |

The #392 regression is about 334 ms for four extra passes, about 83 ms per pass
over 106 MB. This branch removes three of them. The remaining 51 ms over the
pre-#392 baseline is the one pass over the previous generation, plus the
journal write and directory syncs that recovery needs.

At both historical revisions `barn.checkpoint_last_ms` starts after
`#0:checkpoint_started` returns and includes task and connection snapshots,
the checkpoint writer, and `#0:checkpoint_finished`. The direct writer timings
above measure only the checkpoint writer.

## Follow-up on the original Mongoose snapshot

The archived `mongoose.db.new` is 106,067,660 bytes with SHA-256
`489ff8d14884392dcfba6cd88d407e53a2140c03d4f0cc4b1b19cf2afd8a031e`,
matching the [earlier Mongoose experiment](../2026-10-04-bench-players-toast-vs-barn.md).
Both historical revisions loaded version 17 with 53,276 objects. With the
restored task queues intact, both checkpoints failed before updating
`barn.checkpoint_last_ms`:

```text
ab78a08  write queued task 43199186: write rtenv: runtime environment has 3 names for 38 values
800174d  write queued task 1343132458: write rtenv: runtime environment has 3 names for 38 values
```

The test invoked the ordinary server checkpoint after `Server.LoadDatabase`,
without starting listeners or background scheduling. The snapshot copy was
kept byte-identical and each trial wrote into its own disposable directory.

For a controlled comparison, the [measurement harness](checkpoint_metric_test.go.txt)
excluded queued forks whose environment-name and value counts differed, only
in the test process and before starting the checkpoint. Both forks `43199186`
and `1343132458` have three names for 38 values. The loader's own warnings
about unrestorable suspended tasks remain visible in the trial logs.

To reproduce, copy the harness into `server/checkpoint_metric_experiment_test.go`
in each historical checkout and build it with `go test -c -o /path/to/metric.test
./server`. Run from each fresh disposable trial directory containing the copied
fixture, using the corresponding test binary:

```sh
CHECKPOINT_FILTER_INVALID_FORKS=1 CHECKPOINT_FIXTURE="$PWD/mongoose.db.new" \
  GOMAXPROCS=4 /path/to/metric.test -test.v -test.run '^TestMeasureCheckpointMetric$' \
  -test.count=1 -test.timeout=90s
```

Omit `CHECKPOINT_FILTER_INVALID_FORKS` to repeat the unchanged-input check.
The first checkpoint creates the previous generation. The second replaces it.
These are sequential WSL2 Debian trials on Linux/amd64, ext4, Go 1.27.1 and an
AMD Ryzen 9 5950X. The run order was `ab78a08`, `800174d`, `800174d`, `ab78a08`,
`ab78a08`, `800174d`, with a fresh process and non-reflink input copy each time.

| Trial | Revision | First publication, ms | Replacing publication, ms |
|---|---|---:|---:|
| 1 | `ab78a08` | 8322 | 7015 |
| 2 | `800174d` | 7484 | 9829 |
| 3 | `800174d` | 7650 | 9516 |
| 4 | `ab78a08` | 9391 | 7591 |
| 5 | `ab78a08` | 9423 | 9971 |
| 6 | `800174d` | 7592 | 7240 |

All six runs completed and the six input copies and source retained the
fixture SHA-256. The replacing checkpoint wrote 105,880,379 bytes in each
trial. The replacement medians were 7,591 ms at `ab78a08` and 9,516 ms at
`800174d`. The observed ranges overlap, and one pair went in the opposite
direction. These samples describe the historical metric on the snapshot after
two in-memory task exclusions. They provide no precise estimate of the cost
of SHA-256 alone.

## Where the pause goes on this branch

Temporary instrumentation (not committed) split each replacing checkpoint:

| Phase | ms (7 runs) |
|---|---|
| Serialize (`WriteDatabase`) | 55–72 |
| `fsync` of the staged file | 96–120 |
| Sidecar hash + publication (journal, links, renames, directory syncs, previous-generation hash) | 220–251 |

Only serialization needs the barrier. About 80% of the pause is file work on
an already-serialized snapshot.

## Decisions

The ordinary publication decision shipped in [#478](https://github.com/MongooseMoo/barn/pull/478).
The subsequent [capture split](https://github.com/MongooseMoo/barn/pull/641)
and [materialization change](https://github.com/MongooseMoo/barn/pull/1656)
also moved ordinary checkpoint work outside admission. Terminal checkpoints
keep the barrier through publication.

**Publication can move outside `WithCheckpointBarrier`; do it as a separate
change.** Once `Writer.WriteDatabase` returns, the barrier's reasons are gone.
The store snapshot and task snapshots are fully serialized, and the WAIF
identities the sidecar needs are captured in `writer.waifIdentities`.
Everything after that (staged `fsync`, sidecar, journal, links, renames)
touches only files, and `lockCheckpointPath` already serializes writers and
loaders on the output path. Moving that tail out would cut the pause from
about 400 ms to about 65 ms on this fixture, a bigger win than the hashing fix.
It is left out of this change because it splits `WriteCheckpoint` into
serialize and publish phases and moves the admission resume ahead of
`#0:checkpoint_finished`. The follow-up must keep `checkpoint_finished(false)`
for a publication failure after admission has resumed, and must keep shutdown
waiting for an in-flight publication.

**Read-only inspection loads refuse; they do not recover.** `-verb-code`,
`-list-verbs`, `-obj-info`, `-eval`, `-eval-file`, `-dump-obj-raw`,
`-verb-lookup`, `-ancestry` and the `-dump` source now use
`format.LoadDatabaseReadOnly`. It takes the path lock and fails with
`format.ErrCheckpointRecoveryPending` when `<db>.publication` exists, without
renaming or removing anything. An inspection flag should not rewrite the files
next to a database. Recovery stays with the process that will own the
database: server startup (`LoadDatabase`) and the next checkpoint write.
