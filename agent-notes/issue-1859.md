# Issue #1859: keyed map reads drop read dependency

## Goal
Fix MongooseMoo/barn#1859 (keyed map reads `#0.m[#0.hot]`, `#0.m[side_effect()]` drop
read dependency across hot renewal and commit), PR it, merge when CI is green.

## State
- Defect verified on master by reading code:
  - `db/store/store_txn_mapkeys.go` MapPropertyForKey marks nothing for a keyed read
    (forWrite=false); only `hasPendingBase` for writes.
  - `db/store/store_hot_read.go` renewAtCurrentClock resets `c.baseline` to the S1 map
    when the slot has no keyed writes, and checks only `hasPendingBase`.
  - `boundaryMapKeys` checks only `hasPendingBase`; `carryBoundaryMapKeys` resets baseline.
  - VM: `vm/op_property.go` executeGetPropKeyed pushes the S0 map; the index expression
    runs (may renew or hit the boundary); executeIndexKeyed/executeMaphaskeyKeyed then
    call ObserveMapKey(captured S0, key). ObserveMapKey compares captured[key] with the
    reset baseline, sees a difference, treats it as an own write, records no read.
  - restagePropertyValue (keyed branch) puts the S0+own map into the renewed txn's
    view while other slots are at S1: torn in-flight view; later reads of other keys
    record S0 values and lose validation.
- Plain CommitAndRenew (suspend-like slices) is not a defect: Toast also holds the
  pushed map value across a real suspend, the two slices are separate serial tasks.

- Failing tests written first (all four failed on master as the issue states):
  `TestRenewalInsideAKeyedReadKeepsTheEntryDependency` (changed/added entry),
  `TestRenewalRebasesKeyedWritesOntoTheCurrentMap` (store_hot_read_test.go),
  `TestMapKeyBoundaryInsideAKeyedReadKeepsTheEntryDependency` (store_txn_mapkeys_test.go).
  `TestRenewalInsideAKeyedReadOfAnUnchangedMap` guards that renewal still happens when
  the fetched map did not move.
- Fix implemented; the focused store tests pass.

## Decisions and why
- `mapKeyState.pendingReads` counts keyed read fetches not yet reported. Renewal is
  refused only when such a fetch is in flight AND the slot's map moved between the
  snapshots (same payload => resetting baseline is a no-op), so `#0.m[#0.hot]` keeps
  renewing in the common case. The boundary degrades such a slot to a whole read (as
  it already does for `hasPendingBase`): the boundary validates the fetched map whole
  before the effect, and the whole read is carried after it.
- The elision path in SetPropertyMapKey observes through `st.observe` so it does not
  decrement an outer in-flight read's count.
- restagePropertyValue rebases keyed writes onto the renewed snapshot's map when it
  moved, and the carry loop sets baseline to that map for written slots too;
  sameStagedPropertyValues compares a keyed-only slot at its written entries.
- A fetch whose index expression raises never reports, leaving the count up: only
  conservative (renewal refusal on a moved map, boundary whole read) for that task.
- Plain CommitAndRenew (suspend etc.) left alone: real slice boundary, as in Toast.

## Surprises

## Fuzz extension
- FuzzStoreCommitsMatchSerialReplay extended (commit_history_fuzz_test.go): #0.m map with
  ops opMapFetch / opMapEntry (fetch then entry later, as the VM does around the index
  expression), opMapWrite (keyed assignment), opRenewRead (read of hot #0.a through
  FindPropertyRenewing; replayed as a plain read, begin dump reset on renewal). Unread
  fetches are dropped at a boundary. Passes 20000 rapid checks with the fix.
- Checking whether it detects the defect: production fix temporarily reverse-applied
  (patch saved in scratchpad), 200000 rapid checks running. 20000 checks did not catch it.
- Scratch driver db/store/zz_tmp_rapid_test.go is temporary; delete before commit.

- Revised: all property reads in the fuzz go through FindPropertyRenewing (VM path),
  every slot on #0..#3 starts hot, opMapEntry reads #0.a before the entry (the index
  expression `#0.m[#0.a]`), opMapWrite also sets #0.a (the issue's T2 commit shape).
  Renewals with a fetch in flight now occur (~60 per 50k rapid checks).
- Detection check: with the production fix reverted, the extended property FAILED after
  148891 rapid checks (rapid.seed=16673044627024652002): fetch #0.m, renew at the #0.a
  read, entry "z" absent in the old map but present at the commit point, committed.
  With the fix the same seed passes (renewal refused) and 50k checks pass.
- Benchmarks (old/new test binaries alternated, machine ~57% loaded by CI):
  BenchmarkVM geomean +0.01% (all ~, p>0.09); store MapKeyRead (new bench)
  4.453us -> 4.525us ~ (p=0.68), allocs equal; RenewalReaderWait, FindPropertyRenewingNotHot
  ~; DiagOverheadHotRenewal/off +3.96% p=0.043 in the first run, but 20 alternated runs:
  12.84us -> 12.78us ~ (p=1.000), allocs equal. No slowdown.
- Checks: gofmt clean, go vet + staticcheck clean on ./db/store; go test ./vm ok;
  go test -race ./db/store ./engine ok.
- A model bug found and fixed on the way: opMapEntry was replayed even when #0 was
  absent in the txn view; the store records no dependency for an absent object, so
  its #0.a read cannot be compared. Now absent like other ops; replay still pops the fetch.

## Surprises
- Native `go test -fuzz FuzzStoreCommitsMatchSerialReplay` on this Windows box stalls at
  0 execs/sec after baseline, on master's harness too (checked with master's file).
- rapid draws are biased small: transactions mostly commit at once, so cross-txn
  interleavings (stale hot reads) are rare in the property.

## Next step
PR, auto-merge, watch to merged.
