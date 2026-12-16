<!-- codex-stop: 01a27fe7-7030-7be0-a131-72a2b34ff82c -->
- [x] Locate and measure storage publication costs under Mongoose load. | Evidence: A held own-row publication prevented a second independent commit from publishing. Disjoint store publication with own-row finishes fell from 4989 to 1843 ns/op at 16 workers and from 4845 to 2267 at 32.
- [x] Verify the behavior and isolation of a beneficial fix before committing. | Evidence: The held operation now overlaps while snapshots preserve their cut. Cross-row skew rejected one writer. The focused cases passed 25 times with the race detector. The pinned 200-round Elle results in Debian /tmp/elle-2285-row-shards/results.json have an empty errors array.

# Goal

Reduce #2285 store serialization costs while preserving observations and publication order.

# State

The 32-resident run committed 8808 of 8916 attempts. It recorded 453285 ms of overlapping admission waits and 4998 ms of commit-gate waits. No store mutex profile is present. Its Go CPU profile charged 8.46 s to StoreTxn.Commit (1.94%), 6.79 s to checkReadsLocked and 0.07 s to commitTaskRowsOnly. CPU samples do not measure time waiting for another publisher. The MOO profile's highest flat cost was #9768:_walk. The saved log includes an interrupted bf_read and a closed database, outside the measured cohort.

# Decisions and why

engine/task_rows.go reads the running task's own row. engine/task_attempt.go stages its terminal or suspended row before commit, including on the ordinary property path. At db/store/store_txn_commit.go line 480, any task read or write previously took one mutex through object publication. The prior disjoint writers benchmark bypassed this by never adding a task row. The held publication regression and benchmark now exercise this runtime path.

# Surprises

The prior task-state-store design only requires per-row version monotonicity. Queue enumeration must cover all rows, even newly inserted rows during an enumeration.

# Before and after

The held-publisher regression passed on objects alone and timed out at 5.00 s after adding distinct own-row finishes at cow_disjoint_race_test.go line 259. The first invocation failed PowerShell parsing on an unquoted comma list. Quoting the complete -cpu flag fixed it.

The table now uses 64 task ID shards so a single word identifies all locks for a commit. A mixed commit acquires its read and write shards in ascending order before reserving a timestamp, then publishes objects and rows before releasing them. A queue scan covers every shard for its entire lifetime. Observers are captured under lock and notified afterward.

BenchmarkSnapshotEpochs/SliceTaskWriters medians in ns/op on Windows amd64 Ryzen 5950X, 250 ms x 5. This is a disjoint store benchmark with a running row, own read, property write and finish per transaction. The first implementation and final source were measured separately. The final measurement overlapped the Linux checker on this machine.

| Workers | Original | Initial sharding | Final |
| --- | ---: | ---: | ---: |
| 1 | 4337 | 4201 | 4437 |
| 16 | 4989 | 1620 | 1843 |
| 32 | 4845 | 2099 | 2267 |

Single-worker median increased 2.3% on the last pass, within the original sample range. At 16 and 32 workers the final throughput ratios were 2.71 and 2.14. These results do not establish gameplay speedup.

The focused Windows task row, overlap and skew tests passed 12 repetitions (0.445s). An initial JS invocation of the WSL race command could not access the async cell's helper. Calling the command directly in Debian ran all 25 repetitions under the race detector successfully (1.896s).

The pinned Elle CLI checksum passed. All three 200-round seeds returned true for list-append and rw-register. The five held list-append results returned true. Both read-only fault controls and the commit-exclusion, value-read-lease and mocc-skip-locked-validation controls returned false. Lifecycle passed with the healthy index and rejected the faulty finished-task index. Raw histories, manifests and witnesses remain in Debian /tmp/elle-2285-row-shards.

| Seed | Parallel | Exclusive | Suspend | Native exception |
| --- | ---: | ---: | ---: | ---: |
| 412 | 3612 | 3386 | 2401 | 232 |
| 395 | 3637 | 3369 | 2401 | 232 |
| 396 | 3633 | 3365 | 2401 | 232 |

# Next step

Measure actual player commands against the same checkpoint. Task IDs that share a shard still serialize. Queue enumeration now touches every shard.
