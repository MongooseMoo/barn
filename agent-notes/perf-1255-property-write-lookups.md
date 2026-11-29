# perf-1255: defined property write lookups

## Goal

Fix Barn issue #1255: a defined property write performs 4 object lookups,
4 propTable lookups and 2 markPropertyRead calls, plus a built-in name
classification and a map literal per flag write. Remove the redundant work
without changing behavior; open a PR against master (no merge).

## State

Code and tests written; unit tests pass. Real-workload gate and PR pending.

Issue claims checked against origin/master code (all correct):
- `vm/op_property.go` executeSetPropStatic used staticNameFromConstant, not
  staticPropertyName, so every static write ran BuiltinPropertyKey via
  setBuiltinProperty.
- executeSetPropNamed: ObjectExists (tx.object #1), LocalProperty (tx.object #2,
  find #1, mark #1), SetPropertyValue (tx.object #3, find #2, mutableFacets ->
  tx.object #4, find #3, mark #2, put).
- setBuiltinProperty built `map[string]ObjectFlags{...}` per r/w/f/a write.

Change:
- `db/store/store_txn_properties.go`: new `StoreTxn.WriteLocalProperty(objID,
  name, value, check)`: one existingObject (fetch + existence mark), one find,
  one markPropertyRead, check (the VM's permission check), then the shared
  `writeLocalSlot` (same-value elision or mutableFacetsOf + put + stage).
  Outcomes name each failure so the VM builds exactly the errors it built.
  Direct transaction: runs the old stepwise calls itself.
- `SetPropertyValue` uses the same core: one find and one mark for a local
  slot (was two finds/two marks), mutableFacetsOf reuses the fetched object.
- `store_txn_snapshot.go`: `mutableFacetsOf(objID, obj, facets)`.
- `vm/op_property.go`: static writes take the compiler's builtin
  classification; non-builtin names go straight to WriteLocalProperty;
  map literal replaced by a switch.
- Per write now: 1 tx.object, 2 propTable ops (find + put), 1 mark.

## Decisions and why

- Read-mark redundancy proof: markPropertyReadKey is idempotent for a key
  already recorded with the same Property (lazySet of the same version;
  newReads/readClocks only on first sight; staged-write branch only sets a
  whole read if absent). Between the old first mark (LocalProperty) and second
  (SetPropertyValue) nothing changes propertyWrites/Defines/Renames/mapKeys:
  only the pure permission check, MarkFinalizersEscaped, and mutableFacets
  (privatize clones the table: same slot values). rewalkPropMemoHits may add
  marks for other keys between; order only matters for newReads, which is only
  tracked inside FindPropertyRenewing, never during a write.
- `check` is a func param; `-gcflags=-m` confirms "check does not escape" and
  "vm.checkPropertyWritePerm does not escape", allocs/op unchanged.
- Kept the inherited (no local slot) path as it was: rare; marks after
  NotLocal are identical to the old ObjectExists+LocalProperty scan mark.
- Built-in names still go through setBuiltinProperty, which handles all 11
  `builtinPropertyKeys`; static classification uses
  `Program.IsBuiltinPropertyConstant`, which falls back to the run-time check
  for programs without classification.

## Evidence

- `db/store/write_local_property_test.go`: WriteLocalProperty vs the stepwise
  calls, comparing outcome, prev, scalarReads, propertyReads, propertyScans,
  propertyShapeScans, owned, staged writes, elision counter, read-after for 11
  cases (staged, case-different name, elided, repeat writes, clear inherited
  slot, child then parent, not local, refused, refused after write, missing,
  recycled). Mutation check: removing the markPropertyRead makes it fail.
  One-off (not committed): with master's SetPropertyValue body copied into the
  stepwise path, the test also passes, so WriteLocalProperty equals master's
  exact call sequence.
- `vm/property_write_test.go` (direct, snapshot, unclassified program): name
  classification, errors (E_INVIND/E_PROPNF/E_PERM/E_TYPE, E_PERM on a
  same-value write), owner writes, refusal keeps the value, refused write keeps
  the read dependency. Same file passes unchanged on master.

Microbenchmark `vm/property_write_bench_test.go` (`-count=6`, benchstat), CPU
load 43-74% before baseline, 62-99% around new run (shared workstation):

| workload | master | branch | delta |
|---|---|---|---|
| defined_100k | 60.70ms | 42.38ms | -30.2% (p=0.002) |
| map_key_rw_50k | 109.2ms | 105.4ms | ~ (p=0.13) |
| same_value_100k | 36.94ms | 25.92ms | -29.8% (p=0.002) |
| dynamic_100k | 57.24ms | 45.30ms | -20.9% (p=0.002) |

B/op and allocs/op unchanged (630 allocs/op; map_key 51.07k).

Real workload, first attempt (1p/16p, 3 runs each, alternating, CPU load
77-100% at every start, other agents' CI and benches): unusable. master 16p
ran 204/131/81 cmd/s, branch 42/95/64; 1p master 47/42/33, branch 43/40/61.
The spread within one engine exceeds any difference. failed=1 (one 16p
`look` unsettled at the deadline) occurred on master run 2 and branch runs
1-2, so it is load, not this diff. A rerun gated on CPU load <= 35% waited
11:43-12:04 without the load dropping below 63% (com.docker.backend / WSL CI
runners). Now gated on load <= 70% before each run (checked before taking
`.barn-bench-lock`), 5 alternating rounds, medians. At 12:16 load is still
100% and another agent holds the lock.

Local `go test ./vm`: TestProfileSeparatesTasksWithTheSameStack and
TestSplicedCallsAndOneCodeTryDoNotAllocate fail identically on an unmodified
master worktree on this Windows host (0.01 allocs / 0 profile samples), so
they are environment failures, not this diff. `go test ./db/store` and
`go test -race ./db/store` pass.

## Surprises

- The issue's 2x acceptance target is not met by removing the named
  redundancies: the profile after the change is dominated by
  stagePropertyValue and markPropertyReadKey map work (propertyWrites hashed
  three times per write: mark, stage lookup, stage set). Cutting that is a
  change to how staging tracks writes, not a redundant-lookup fix.
- map_key_rw_50k goes through SetPropertyMapKey (keyed path), which the
  issue's root-cause list does not cover; unchanged.

## Next step

The PR's Staticcheck step found an unused VM read helper after the write
path stopped calling it. Removed the helper. Verify the repaired head's
required checks. The real-workload comparison remains pending.
