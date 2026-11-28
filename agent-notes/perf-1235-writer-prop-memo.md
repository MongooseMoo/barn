# perf/1235: writer transactions and the property memo

## Goal
Fix #1235: once a transaction owns any object, `resolveCacheActive()` turns off
`tx.propResolve`, so repeated reads of unowned objects go through the shared
`sync.Map` memo and a two-pass `replayPropMemo`. Open a PR against master, not merged.

## State
Two commits on `perf/1235-writer-prop-memo`, rebased on origin/master; PR opened (Refs #1235,
see Next step for what remains). Benchmarks in `db/store/resolve_bench_test.go`:
`BenchmarkTxnFindPropertyMemoHit`, `...MemoHitWriting`, `...MemoHitWritingMissing`,
`BenchmarkTxnPopulatePropertyMemoWriting`, `BenchmarkTxnInterleavedPropertyMemoWriting`.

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

## Takeover review (second agent, 2026-11-28)
- The first harness run died when WSL hung; no harness numbers exist yet.
- Rebased the branch onto current origin/master (clean).
- Re-checked the writer-hit replay skip: the only writes to `tx.owned` are `privatizeCached`
  (invalidates the memos), `CreateObject` (`store_txn_objects.go:208-209`, calls
  `beforeFirstOwn`, which drops `tx.propResolve` only when the txn used the shared memo) and
  the flush reset (`store_txn_live.go:445`, invalidates). An entry that survives `CreateObject`
  is therefore a reader's full walk, which marked every step (`walkProperty`
  `store_txn_properties.go:259-286`); reader memo-hit records (partial marks) are dropped there
  by `rewalkPropMemoHits`. A newly created id that sat on an old path as an invalid step fails
  the pointer check. The only mark deletions are `store_txn_live.go:181-185` and
  `store_txn_property_inheritance.go:160`, both after `invalidateResolveCaches()`.
- One-pass `replayPropMemo` checked step by step against the old two loops: same validity
  checks, same marks in the same order, no partial marks on failure.

- The first agent's harness run did finish (11:44-11:51, before the hang), against the older
  master. Load 40-100% throughout, so goodput is noise, but bytes/op rose on every head run:
  1p base 5.08-5.19 MB (excluding a 7/s outlier) vs head 5.36-5.51 MB; 16p base 3.32-3.48 MB
  vs head 3.55-3.73 MB (+5-7%). Logs in the session scratchpad `harness/`.
- Cause 1, churn: `invalidateResolveCaches()` set `tx.propResolve = nil`, and it runs at every
  `privatizeCached`, so a writer that writes as it goes rebuilt the map after each new object it
  wrote. New `BenchmarkTxnInterleavedPropertyMemoWriting` (8 rounds of privatize + 2x16 reads):
  master 260 us / 8.1 KB / 27 allocs, first-cut branch 268 us / 83.9 KB / 92 allocs. Fix:
  `clear()` the map (invalidate, cap reset, `rewalkPropMemoHits`) so it keeps its storage:
  207 us / 24.9 KB / 43 allocs (load ~60%).
- Cause 2, first-read filing: a writer reading each key once now files every read (map growth
  plus the full path steps); populate bench master ~90 us / 15.4 KB / 26 allocs vs branch
  ~180 us / 84.7 KB / 48 allocs. Readers already pay this; writers did not. Fix: a writer
  files a key only from its second resolution on (`notePropSeen`, a 1024-bit per-txn bitset of
  hashed keys; a shared bit only files a key early). Readers unchanged: their entries also stand
  in for the clock-validated memo's marks. Populate then 104 us / 18.9 KB / 35 allocs, the
  remainder being the ~2-3 keys whose bits collide in a 64-key run (measured 3 at 512 bits).
  `TestRenewalAccountsForEveryTxnField` needed `propSeen: fresh`; the writer tests now read
  twice before expecting an entry.

- Local tests: `go test -race ./db/store` ok; `go test ./builtins` ok. `go test ./vm` fails
  `TestProfileSeparatesTasksWithTheSameStack` and `TestSplicedCallsAndOneCodeTryDoNotAllocate`
  identically on unchanged origin/master in `barn-perf-1235-base` (0.01 allocs/iter, profile
  sample counts), so they are local Windows failures, not this diff. `go test -race ./engine`
  hit the 10-minute default timeout (CI does not run engine under -race); `go test ./engine`
  without -race: ok (60 s).
- Real-workload harness rerun: base = origin/master, head = branch tip, script
  `harness1235b.sh` in the session scratchpad (same knobs as the first run), output `harness2/`.
  Load 82-100% on every run. Surprise: all three head 1p runs had conflicts=0 and no hot-read
  renewals, against 42-98 conflicts on every base run and on both runs of the first commit
  alone. Bisect runs (`one1235.sh`, `harness3/`): first commit alone 98 and 14 conflicts;
  tip without the lazy filing (clear() only) 0 conflicts once, then 78 conflicts on the next
  run. Tip again: 79 and 66 conflicts; base 49. So the zero was run-state variance (all the
  zero runs fell in one window), not this change.

## Final measurements
Microbenchmarks, origin/master vs tip, 6 alternating runs each, benchstat, load 94% before /
70% after:

| benchmark | master | branch | |
|---|---|---|---|
| FindPropertyMemoHit (reader) | 163 ns, 0 B | 171 ns, 0 B | ~ (p=0.13) |
| FindPropertyMemoHitWriting | 760 ns, 0 B | 150 ns, 0 B | -80% |
| FindPropertyMemoHitWritingMissing | 384 ns, 0 B | 145 ns, 0 B | -62% |
| PopulatePropertyMemoWriting | 105 us, 15.1 KiB, 26 allocs | 101 us, 18.5 KiB, 35 allocs | time ~ |
| InterleavedPropertyMemoWriting | 288 us, 7.9 KiB, 27 allocs | 228 us, 24.4 KiB, 43 allocs | -21% time |

Real workload (`harness2/`, medians of 3, load 82-100% on every run, so goodput is noisy):

| players | build | goodput | p99 | allocs/op | bytes/op |
|---|---|---|---|---|---|
| 1 | master | 40/s | 276 ms | 42885 | 5.73 MB |
| 1 | branch | 38/s | 234 ms | 32967 | 5.00 MB |
| 16 | master | 147/s | 688 ms | 26943 | 3.14 MB |
| 16 | branch | 203/s | 558 ms | 28262 | 3.48 MB |

Remaining allocation: a writer that re-reads keys now allocates per-transaction memo storage
(map + step slab) once, as a reader already does; populate's extra 3.4 KiB is the few keys whose
`propSeen` bits collide. Removing it would mean sharing memo storage across transactions
(e.g. pooling on Release), and Release documents that a txn may never be released (finalizer
backstop), so a pooled map could be shared by a txn still in use: a design change, not made.

## Next step
PR open against master. CI (including the Elle isolation workflow the issue's acceptance gate
names) runs there. Remaining: the per-transaction memo storage allocation above, and a clean
real-workload measurement on an idle machine (every run here was at 82-100% load).
