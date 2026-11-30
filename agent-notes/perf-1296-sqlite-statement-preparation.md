<!-- codex-stop: 01a22b8d-3654-7242-83bf-9917f9b0c655 -->
- [x] Implement the SQLite preparation and allocation fixes with regression coverage | Evidence: `TestSQLitePreparedBatches` and `TestSQLiteStatementShareable` both passed in Linux.
- [ ] Verify SQLite performance and the paired Mongoose workload
- [ ] Publish one Barn PR and verify its terminal checks, including isolation

# Remove repeated SQLite statement preparation

## Goal

Fully solve Barn issue [#1296](https://github.com/MongooseMoo/barn/issues/1296) in one PR against master and verify its checks. The PR remains open for review.

## State

- The candidate reuses prepared statements, uses a native per-operation authorizer flag, reads the pinned connection's native handles once at open, validates limits without building a map, and retains the original threaded parameter list.
- Ten alternating Linux/amd64 samples per build, measured through the inline builtins with 250 ms per case, gave the following `benchstat` medians. All timing comparisons had p < 0.001. Raw samples and compiled binaries are in `/tmp/barn-1296.0v7i0h` on WSL Debian.

| Benchmark | Master | Candidate | Allocations per call |
| --- | ---: | ---: | ---: |
| Inline query | 6.705 µs | 3.209 µs | 9 → 4 |
| Mongoose sound-catalog version probe | 27.23 µs | 15.35 µs | 10 → 4 |
| Inline execute with a parameter | 6.455 µs | 3.227 µs | 8 → 4 |
| Integer category `sqlite_limit` | 454.30 ns | 62.58 ns | 3 → 0 |

- The issue is open. Its reported profile attributes 44.8% of inline execute CPU and 49.5% of inline query CPU to classification. Its measured workloads include `sqlite_query_inline_5k` (268.38 ms Barn, 34.57 ms Toast), `sqlite_execute_inline_5k` (98.22 ms, 34.42 ms), and `sqlite_limit_50k` (52.32 ms, 10.60 ms). These are issue baselines.
- Current `origin/master` still classifies at `builtins/sqlite.go:135`, executes through a second raw connection callback at `builtins/sqlite.go:158–177`, and re-enters classification after a declined optimistic attempt at `builtins/sqlite.go:187–208`. The classifier explicitly prepares and finalizes each statement at `builtins/sqlite_readonly.go:126–137`. `sqliteLimitCategory` builds the defaults map solely to validate an integer.
- The latest completed master goodput run measured 653 commands/s and 144.01 ms p99 in its third 16-player sample. The older #969 alarm reported 352/s and 288.7 ms. These are recorded results from different runs. Use paired cohorts for any claim about this change. [Current run](https://github.com/MongooseMoo/barn/actions/runs/46337913791)
- The existing `perf/1296-sqlite-classify` worktree is 241 commits behind master and has only an untracked planning note. There is no matching remote branch. The open PR list returned only #1359, for coverage builtins. Use a fresh worktree on current master for this task.
- The November 12 Mongoose database and November 9 sound catalog hash to the values pinned in `goodput-series.yml`. The managed WSL Debian Toast oracle executable check returned exit 0.

## Decisions and why

- Prioritize #1296 for the measured repeated work on both SQLite operations and its connection to Mongoose sound-catalog queries. The ratios for #1234 and #1235 precede implementations already present on master. Measure application impact independently of the issue's isolated CPU percentages.
- Keep one operation owner for native preparation, classification, execution and finalization. Reuse an already-prepared statement on the common shareable path inside the existing connection and operation lifetimes. Preserve autocommit and the authorizer's connection-state checks. Release the operation slot before the irreversible boundary and reacquire it before fallback execution. Recheck any classification that depends on connection state after reacquiring.
- Preserve `sqlite_execute` binding and row conversion, and `sqlite_query`'s sequential SQL batch execution, headers, text conversion, first-error behavior and results. For an optimistic batch, establish that the entire text is shareable before stepping a statement. Preserve ordinary sequential preparation when later statements require earlier schema changes. Preserve close, interrupt, limit and threaded root lifetimes. Validate integer limit categories directly against the defaults table and pass the original parameter list as the threaded root.

## Surprises

- SQLite can compile a statement again during `sqlite3_step` following schema changes. Some PRAGMAs change connection state during prepare. A speculative classification must guard compilation and automatic recompile before effects, preserve the original result on the irreversible path, and leave the authorizer in the correct mode on every exit. [Authorizer contract](https://sqlite.org/c3ref/set_authorizer.html) · [PRAGMA behavior](https://sqlite.org/pragma.html)
- The current classifier walks the entire SQL text even for `sqlite_execute`, whose executor steps only the first prepared statement. Preserve the fallback decision for a nonshareable or unclassifiable tail while preserving what the builtin actually executes.

## Next step

Three alternating 1-player and 16-player Mongoose pairs are running against the pinned database and sound catalog. Each level uses 5 s warmup and 12 s measurement, with GOGC 400. Record command failures and uncertainty before claiming an application-wide change.

Exercise the existing runtime regressions in `engine/sqlite_readonly_test.go` and `engine/sqlite_retry_test.go`, which check commit-gate entry, external-write epoch invalidation and exactly-once threaded execution. Cover mixed SQL batches, schema reprepare, prepare-time connection changes, transaction state, interrupt and parameter retention. Use managed MOO conformance with capability admission for language-visible behavior and the pinned Elle workflow with raw histories and explicit path counts for isolation. Verify checks on the dedicated PR.
