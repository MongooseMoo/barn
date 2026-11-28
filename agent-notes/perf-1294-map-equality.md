# perf/1294: map equality without pair materialization

## Goal

Fix MongooseMoo/barn#1294: `goMap.equal` (`==`) and `builtins.strictEqual`
(`equal()`) build the Toast rbtree and materialize pair slices. Make both
compare without that cost, behavior unchanged. Open a PR against master; do
not merge.

## State

Implemented and measured. `==` and `equal()` on maps pair entries by key
(`types/map.go` `allMatched`, exported for builtins as `MapEntriesAll`),
zero allocations, no lookup tree. PR opened against master.

## Verified against master

- `types/map.go` `goMap.equal`: calls `pairsList()` on both maps, which builds
  and caches the Toast lookup tree (`toastRoot`) and allocates a `[][2]Value`
  each; no early exit before both slices exist. Confirmed.
- `builtins/types.go` `strictEqual`: `a.Pairs()`/`b.Pairs()` (same cost) then
  `sortPairs` (`sort.Slice`) on both; `comparePairKeys` returns 0 within OBJ,
  FLOAT, ANON, WAIF, BOOL. Confirmed.
- Issue's "[1 -> 1] == [true -> 1] is 1 in Toast": Barn's `Value.Equal`
  never crosses INT/BOOL, so Barn's `==` says 0 today. Not changed here (a
  perf fix keeps results); it is a separate Toast divergence if the issue's
  Toast output is right. `strictEqual` keys go through `BoolIntEqual`, so
  `equal([1->1],[true->1])` is 1 in Barn today and stays 1.
- The issue's benchmark names (`BenchmarkWave2_MapEqual`) do not exist on
  master; new benchmarks written: `types/map_equal_test.go`
  `BenchmarkMapEqual`, `builtins/strict_equal_map_test.go`
  `BenchmarkStrictEqualMap`.

## Why lookup is equivalent to the tree lockstep

The Toast tree's in-order sequence is sorted by `toastMapCompare(.., false)`,
which is 0 exactly when `mapKeyMatches` is true, for every key except NaN
(float `<`/`>` both false). For non-NaN keys `Value.Equal` on two keys is also
exactly `mapKeyMatches` (same type required; strings fold ASCII case only;
-0.0 == 0.0). So two maps of equal count compare true in lockstep iff every
key of one is found in the other with an Equal value.

NaN keys: `toastLookupInsert` breaks on comparison 0 without inserting, so a
map with a NaN float key loses entries from its lookup tree. Old `equal`
then iterates `range left` against a possibly shorter `right` (index out of
range panic) or ignores entries (wrong true). New code: any NaN key is not
Equal to its stored match, so the map compares false, which is what
`types/map_flat_test.go` describes ("A map holding a NaN key is not Equal to
itself"). `tofloat("nan")` raises E_INVARG (`builtins/types_test.go`);
`TestMapEqualNaNKey` pins the new answer.

## Baseline (before), -cpu=1 -count=6, workstation CPU load 91-100% (CI runners)

types BenchmarkMapEqual:

| case | sec/op | B/op | allocs/op |
|---|---|---|---|
| Flat4/Same | 542.0n | 384 | 2 |
| Flat4/Diff1 | 473.6n | 384 | 2 |
| Bulk200/Same | 19.69µ | 19.00Ki | 2 |
| Bulk200/Diff1 | 15.68µ | 19.00Ki | 2 |
| Indexed200/Same | 19.37µ | 19.00Ki | 2 |
| Indexed200/Diff1 | 16.02µ | 19.00Ki | 2 |
| Mixed200/Same | 19.88µ | 19.00Ki | 2 |
| Bulk200/SamePtr | 18.21µ | 19.00Ki | 2 |
| FreshBulk200/Diff1 | 190.6µ | 69.25Ki | 404 |

builtins BenchmarkStrictEqualMap:

| case | sec/op | B/op | allocs/op |
|---|---|---|---|
| Flat4/Same | 1.349µ | 624 | 8 |
| Flat4/Diff1 | 1.258µ | 624 | 8 |
| Bulk200/Same | 34.24µ | 19.23Ki | 8 |
| Bulk200/Diff1 | 27.65µ | 19.23Ki | 8 |
| Indexed200/Same | 34.81µ | 19.23Ki | 8 |
| Indexed200/Diff1 | 30.35µ | 19.23Ki | 8 |

## After, same benchmarks, -cpu=1 -count=6, CPU load 73-93%

FreshBulk200 times building both maps plus the compare (the earlier
StopTimer form took over ten minutes once compare got cheap); its before
row was rerun against master's types/map.go under the same load.

| case | before | after | B/op | allocs/op |
|---|---|---|---|---|
| MapEqual Flat4/Same | 542.0n | 127.3n | 384 -> 0 | 2 -> 0 |
| MapEqual Flat4/Diff1 | 473.6n | 70.9n | 384 -> 0 | 2 -> 0 |
| MapEqual Bulk200/Same | 19.69µ | 6.85µ | 19Ki -> 0 | 2 -> 0 |
| MapEqual Bulk200/Diff1 | 15.68µ | 76.1n | 19Ki -> 0 | 2 -> 0 |
| MapEqual Indexed200/Same | 19.37µ | 13.24µ | 19Ki -> 0 | 2 -> 0 |
| MapEqual Indexed200/Diff1 | 16.02µ | 12.29µ | 19Ki -> 0 | 2 -> 0 |
| MapEqual Mixed200/Same | 19.88µ | 19.43µ (~, p=0.18) | 19Ki -> 0 | 2 -> 0 |
| MapEqual Bulk200/SamePtr | 18.21µ | 5.93µ | 19Ki -> 0 | 2 -> 0 |
| MapEqual FreshBulk200/Diff1 | 335.1µ | 123.9µ | 140.8Ki -> 71.6Ki | 1216 -> 812 |
| MapEqual FreshBulk200/BuildOnly | 123.5µ | 125.4µ (~) | 71.6Ki | 812 |
| StrictEqualMap Flat4/Same | 1.349µ | 171.0n | 624 -> 0 | 8 -> 0 |
| StrictEqualMap Flat4/Diff1 | 1.258µ | 93.2n | 624 -> 0 | 8 -> 0 |
| StrictEqualMap Bulk200/Same | 34.24µ | 8.24µ | 19.2Ki -> 0 | 8 -> 0 |
| StrictEqualMap Bulk200/Diff1 | 27.65µ | 96.6n | 19.2Ki -> 0 | 8 -> 0 |
| StrictEqualMap Indexed200/Same | 34.81µ | 15.67µ | 19.2Ki -> 0 | 8 -> 0 |
| StrictEqualMap Indexed200/Diff1 | 30.35µ | 6.75µ | 19.2Ki -> 0 | 8 -> 0 |

Raw files: scratchpad 1294-types-before-all.txt, 1294-types-after2.txt,
1294-builtins-before.txt, 1294-builtins-after2.txt (not committed).

## Decisions and why

- Two indexed maps are walked together (`indexPairMatched`): both tries
  place a key by the same `maphash.Comparable` bits, so descending them in
  step finds each match by `mapHash` equality without hashing, and a shared
  subtree pairs each entry with itself. A first version hashed every key for
  a `mapIndexGet` and left Indexed200 at parity (20.9µs vs 19.4µs), which
  would have been a regression risk.
- A flat map against an indexed one walks the indexed side and looks up in
  the flat side: `flatKeyHash` does not allocate, `keyHash` does for a string
  with upper case. Mixed200 stays at parity; that pairing needs a map built
  whole compared with one grown past 16 entries.
- Flat-vs-flat checks the same position first (maps built from the same
  pairs in the same order line up), then the stored flat hash.
- `mapIndexGet`'s leaf scan moved into `mapIndexLeafGet`, shared with the
  walk; `-gcflags=-m` shows both still inline.

- `strictEqual` keeps the old sort path as a fallback, used only when a key
  of the iterated map that failed to pair is BOOL or INT 0/1. Only those keys
  can be `strictEqual` (via `BoolIntEqual`) to a key of another type, so only
  they can pair with something other than their own map-key match in the old
  sorted lockstep. Every other failure is false under both algorithms.

## Surprises

- NaN keys drop out of the Toast lookup tree (see above).

- `go test ./vm` fails locally on this Windows workstation in
  `TestProfileSeparatesTasksWithTheSameStack` and
  `TestSplicedCallsAndOneCodeTryDoNotAllocate` with this branch's changes
  stashed too (master code, 3/3 runs), so they are not from this diff.

## Tests

- `types/map_equal_test.go`: `TestMapEqualMatchesLockstep` (4000 random map
  pairs across flat/bulk/indexed forms, case variants, -0.0, int/bool keys,
  against the old lockstep comparison, both directions, at least 1000 equal
  and 1000 unequal), `TestMapEqualNaNKey`, `TestMapEqualDoesNotBuildLookupTree`
  (no tree, zero allocations).
- `builtins/strict_equal_map_test.go`: `TestStrictEqualMapMatchesSortedComparison`
  (6000 random pairs including bool/int twin swaps, against the old sorted
  comparison), `TestStrictEqualMapCases` (issue's Toast cases),
  `TestStrictEqualMapDoesNotAllocate`.
- gofmt, go vet, staticcheck, golangci-lint clean on types and builtins;
  `go test ./types ./builtins` pass.

## Next step

CI on the PR.
