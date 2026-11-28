# perf/1235: writer transactions and the property memo

## Goal
Fix #1235: once a transaction owns any object, `resolveCacheActive()` turns off
`tx.propResolve`, so repeated reads of unowned objects go through the shared
`sync.Map` memo and a two-pass `replayPropMemo`. Open a PR against master, not merged.

## State
Issue claims checked against origin/master (below). Benchmarks added to
`db/store/resolve_bench_test.go`: `BenchmarkTxnFindPropertyMemoHit`,
`...MemoHitWriting`, `...MemoHitWritingMissing`, `BenchmarkTxnPopulatePropertyMemoWriting`.
Measuring baseline next.

## Claims checked (origin/master)
- `resolveCacheActive()` (`store_resolve_cache.go:249`) is `!tx.live() && len(tx.owned) == 0`;
  `findPropertyFrom` (`store_txn_properties.go:162`) gates both the `tx.propResolve` lookup and
  store on it. True: one owned object turns the per-txn property cache off for every key.
- `lookupPropMemo` (`store_resolve_cache.go:696`) sends every writer hit to `replayPropMemo`
  and returns nil steps, so even if the cache were on, a writer hit gave it nothing to file.
- `replayPropMemo` (`:773-819`) walks `entry.path` twice: loop 1 calls `tx.object` per step and
  looks up the slot on owned objects; loop 2 calls `tx.object` again and looks up every found
  slot again, then marks. True.
- Why the cache is off for writers: an owned object is a private copy written in place, so the
  pointer check in `propStepsCurrent` cannot see its changes. Every path that makes an object
  owned (`privatizeCached` `store_txn_snapshot.go:95`, `createObject` new pointer,
  flush/adopt paths in `store_txn_live.go`) either calls `invalidateResolveCaches()` or binds a
  new pointer, so a cached entry whose steps are all unowned stays exact. `verbStepsCurrent`
  (`:280`) already relies on exactly this for writer verb entries.
- Marks are replayed through `markPropertyReadKey`/`markPropertyShapeScan` on every hit, which
  read the txn's current staged state, so `trackNewReads` (hot-read renewal) and staged-slot
  rules behave the same as for a fresh walk.

## Decisions and why
- Mirror the verb path: per-txn property cache on for writers; never file an entry with an owned
  step; check `tx.owned[id] == 0` on hits for writers (as `verbStepsCurrent` does).
- `replayPropMemo` builds the walk's steps in one pass (one `tx.object` and one slot lookup per
  step), returns them so the per-txn cache can file the hit, then marks via `replayPropSteps`.

## Measurements
Load is `Win32_Processor.LoadPercentage` average, read before and after each run.

Baseline vs first cut (writer cache on + one-pass replay), interleaved, `-count` 6 via 6 alternating
runs, load 94% before and after (CI runners busy):

| benchmark | master | first cut |
|---|---|---|
| TxnFindPropertyMemoHit (reader) | 159 ns, 0 allocs | 162 ns, 0 allocs (~) |
| TxnFindPropertyMemoHitWriting | 732 ns, 0 allocs | 444 ns, 0 allocs (-39%) |
| TxnFindPropertyMemoHitWritingMissing | 354 ns | 221 ns (-37%) |
| TxnPopulatePropertyMemoWriting (64-deep chain, 64 first reads) | 307 us, 15 KiB, 26 allocs | 673 us, 289 KiB, 57 allocs |

The first cut is not enough: the writer hit still replays 6 exact marks per read (a reader hit
replays 2 plus the clock), and filing every first read regresses the populate benchmark.

Second cut: a writer's hit on its own record skips `replayPropSteps` (see Surprises). Writer hit
135 ns, missing 135 ns, 0 allocs (single run, load ~94%). The populate benchmark was rewritten to a
realistic shape (64 receivers under one depth-6 chain): master 114 us / 15 KiB / 26 allocs, branch
213 us / 85 KiB / 48 allocs. That is the cost of filing each first read in `tx.propResolve` (map
growth plus `propSteps` growth, `storePropResolve` 23% of the profile), the same cost a reader
already pays. Real-workload harness decides next.

## Surprises
- A writer's repeat hit on its own record replays marks that are already recorded: an entry is
  filed right after the walk or replay that made its marks, and the only paths that remove a
  property mark from a txn (`ForgetObject` `store_txn_live.go:174-185`, the inheritance refresh
  `store_txn_property_inheritance.go:135-160`) call `invalidateResolveCaches()` first.
  `lookupVerbDispatchMemo` (`store_resolve_cache.go:372-375` on master) already rests on this.

## Next step
Baseline numbers on origin/master code with the new benchmarks.
