# perf-1249: startup_repair O(N^2) scans and cycle-detection maps

## Goal
Fix issue #1249 (O(N^2) startup_repair scans and per-object cycle-detection maps on Mongoose load) with startup-repair log messages and order byte-identical. PR against master, not merged.

## State
Done locally: implementation in `db/format/startup_repair.go`, benchmarks in `db/format/startup_repair_bench_test.go`, behavior tests in `db/format/startup_repair_test.go`. gofmt, go vet, go build ./..., go test ./db/format, staticcheck ./db/format and golangci-lint ./db/format/... clean. PR next.

## Issue claims checked against origin/master
- `sortedObjectIDs` called 5 times (repairInvalidObjectReferences, repairCycles twice, top-down, bottom-up): true.
- `containsObjID` linear scans in top-down (location contents, parent children) and bottom-up (child parents): true; hub parents/locations make top-down O(deg^2).
- `hasParentCycle`/`hasLocationCycle` allocate a fresh map per object and re-walk chains: true.
- Semantics noted by the issue are right: `hasParentCycle(start)` = start lies on a parent cycle (checks `parentID == start`); `hasLocationCycle(start)` = the chain from start reaches any cycle.
- ObjectBuilder accessors (`db/store/builder.go:68-70`) return the internal slices, no copy, so the scans are the whole cost.
- Objects map keys equal obj.ID() (only writers: reader_v4.go:50, reader_v5.go:51, reader_v17.go:62).

## Decisions and why
- Sort once in `repairStartupIssues` and pass `ids` to every phase (phases add/remove no objects). `slices.Sort` replaces `sort.Slice`.
- Object state lives in slices indexed by position in the sorted ids. `objectPosition` is an offset when ids are contiguous, else a binary search. A first version used a positions map; it raised B/op and allocs/op on the synthetic benchmark (5.15 MiB vs 4.17 MiB, 967 vs 275 allocs), so it was replaced.
- Parent cycles: one Tarjan SCC pass; on-cycle = component size > 1 or self parent. Same answer as "start reaches start via >=1 parent edge"; edges to absent or nil objects contribute nothing in both.
- Location cycles: functional graph, one state slice (unknown/onPath/acyclic/cyclic); each walk settles every object on its path. ObjNothing checked first, absent ID ends the chain as acyclic, same as the old loop.
- Membership: `relationIndex` scans lists up to max(32, N/64) entries and builds a position bitset for longer lists on first query (so a bitset is never bigger than the list's own 8 bytes/member); appends go through `add`, which sets the bit. A first version used per-hub maps: ~830 allocs/op for two 10k hubs. The old `appendUniqueObjID` rescan was redundant because it ran only after contains returned false.
- Removed `containsObjID`/`appendUniqueObjID`; tests use `slices.Contains`.

## Equivalence evidence
- Fixture repair logs (Broken1-5, toastcore, Anon6) identical before/after.
- Real databases: startupRepairLogs from LoadDatabase on conformance Test.db, mongoose_fresh2.db (sha256 33201970...ac925, 101244108 bytes), mongoose7_snapshot.db, toastcore.db: byte-identical between old and new code (cmp).
- Temporary randomized differential test (not committed: it would be a second copy of the old code): 20,000 random databases up to 120 objects with invalid refs, missing objects, invalid-flag objects, cycles, duplicates and hub lists of 40-80 entries; old vs new repair logs and final location/parents/children/contents equal on every seed (18,013,239 repairs compared).
- Committed tests: `TestRepairCyclesFlagsParentMembersAndLocationReachers` (inherits-from-cycle not flagged for parents, located-in-cycle flagged for location, self parent/location), `TestRepairCyclesLeavesAcyclicGraphs` (diamonds, duplicate parents, missing IDs), `TestRepairTopDownHubMembership` and `TestRepairBottomUpLongParentList` (indexed lists, duplicate entries repaired once), `TestLoadDatabaseRepairLogOrder` (exact log sequence for Broken3-5).

## Benchmarks (old/new test binaries run interleaved, -count=6 each, benchstat)
CPU load sampled before each run: 69-100% (shared workstation; CI runners busy). Time numbers are inflated and noisy; B/op and allocs/op are exact.

| benchmark | old | new | delta |
|---|---|---|---|
| RepairStartupIssuesConsistent (50k objs, 10k hubs) sec/op | 278.4m ± 35% | 119.6m ± 51% | -57% (p=0.004) |
| RepairStartupIssuesHubRepairs (20k repairs) sec/op | 321.3m ± 32% | 140.1m ± 49% | -56% (p=0.002) |
| mongoose_fresh2.db (26,386 objs, local only) sec/op | 240.2m ± 22% | 57.3m ± 59% | -76% (p=0.002) |
| Consistent B/op | 4.170 MiB | 1.138 MiB | -73% |
| HubRepairs B/op | 7.416 MiB | 4.384 MiB | -41% |
| mongoose B/op | 21.9 MiB | 0.63 MiB | -97% |
| Consistent allocs/op | 273.5 | 8 | -97% |
| HubRepairs allocs/op | 39.84k | 39.57k | -0.7% (rest is the 20k log strings) |
| mongoose allocs/op | 121,988 | 28 | -99.98% |

New mongoose profile: remaining time is Objects map lookups and builder pointer chasing in all four phases (validObjectID, Parents()), not the removed scans.

## Surprises
- Workstation CPU at 69-100% from other load the whole session; old and new test binaries were run interleaved so both see the same load.
- mongoose_fresh2.db object numbers are not contiguous (binary search path shows in the profile).
- Review found that medium hubs could still take quadratic scans and sparse
  ID relationships did a binary search per edge. The repair uses an ID
  index for sparse worlds and a cursor or bounded membership index for hubs.
  The reader and repair-order regressions pass. Ten alternating pairs versus
  the original PR showed inconclusive timing differences for both startup
  benchmarks. Allocated bytes rose 1.91% in the consistent case and 0.50% in
  the hub repair case. Consistent allocations rose from 8 to 24 per operation.

## Next step
Verify CI on the repaired PR and its checkpoint comparisons.
