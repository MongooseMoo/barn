# Issue 1918: WAIF root sets ignore anonymous objects

## Goal
Fix MongooseMoo/barn#1918: PersistentWaifRootSet and CommittedWaifRootSet must
count WAIFs held by live anonymous objects, so they are never recycled. Open a PR,
merge when CI is green.

## State
- Defect confirmed on master by reading code:
  - `db/store/store_reachability.go` `persistentWaifRootSet` seeds only from
    `indexedWaifTop` (direct-ref index; numbered holders, plus directory-resident
    anonymous fixtures) and expands with `WaifSet.AddReachable`, which follows
    lists, maps and WAIF properties but stops at TYPE_ANON. Anonymous objects in
    `s.anonObjects` are never visited, so `#10.a = anon; anon.w = waif` leaves the
    WAIF out of the root set.
  - Callers: `engine/waif_lifecycle.go` `liveWaifs` (deferred `:recycle` of
    pending WAIFs) and `vm/anonymous_gc.go` `CanonicalizePendingFinalizationValues`
    (shutdown pending-finalization roots via `CommittedWaifRootSet`).

## Decisions and why
- Fix inside `persistentWaifRootSet`: one walk that alternates WAIF and
  anonymous edges. Seeds: the indexed WAIF top, plus the anonymous refs of
  numbered holders (property refs and last_move, same seeds as
  `persistentAnonymousReachability`). Each anonymous object reached contributes
  its property values and last_move to the walk (same edges as
  `collectObjectAnonymousRefs`). The anonymous step needs `s.mu.RLock`, the same
  lock the anonymous reachability walk already holds while reading WAIF images.
- Memo: the closure is keyed by (waifRoots.epoch, WaifGraphEpoch). A commit
  writing an anonymous object's property sets waifRootsDirty through
  `applyTailWrites` (store_cow.go) like any other entry, and recycle bumps the
  epoch, so the memoized closure is invalidated by anonymous writes. The anon
  seeds come from the direct-ref index (keyed by waifRoots.epoch) and are
  memoized with `top`; the anonymous expansion runs with the closure, so a
  WAIF-property change (graph epoch only) re-walks it.
- Anonymous objects' last_move values are walked too (Toast refcounts every
  held Var). Numbered holders' last_move WAIFs stay out of the top as before;
  that is unchanged pre-existing behaviour, outside this issue.
- Toast evidence: `src/utils.cc` free_var TYPE_WAIF queues destruction only when
  `delref(v.v.waif) == 0`; an anonymous object's property holds a reference.
- Types: `WaifSet.AddReachableReportingAnonymous` (types/waifset.go) is
  AddReachable that reports anonymous refs; AddReachable calls it with nil.

## Tests
- New `db/store/waif_roots_anonymous_test.go`
  `TestPersistentWaifRootSetFollowsAnonymousObjects`: failed on master
  (`obj -> anon -> waif: WAIF root set (retained=true) is missing <waif #1>`),
  passes with the fix.
- `TestDirectRefIndexMatchesFullScan` oracle extended: root set must equal the
  full-scan WAIF closure plus everything persistently reachable anonymous
  objects' values reach; new drive step "reachable anonymous holds a WAIF" and a
  vacuity flag. Against master's store_reachability.go it fails at that step.

- New `engine/waif_anonymous_holder_test.go`
  `TestWaifHeldByPersistentAnonymousIsNotRecycled` (end to end through the
  deferred sweep): on the old store code c.hits = 1 (live WAIF's :recycle ran)
  for both obj -> anon -> waif and obj -> waif -> anon -> waif; 0 with the fix.
- gofmt clean; go vet store/types/engine/vm; go test store/engine/types/vm pass;
  go test -race store/engine pass.

## Surprises
- Same class, task side (second PR, branch `claude/issue-1918-task-roots`):
  `engine/runtime.go` `collectAllGCRefs` adds each unfinished task's WAIFs with
  `vm.CollectWaifsFromVMInto` (AddReachable) and its anonymous ids separately;
  `liveWaifs` never receives those anonymous ids, so a WAIF a task reaches only
  through an anonymous object is judged dead.
  - Confirmed by `TestWaifHeldByTaskHeldAnonymousIsNotRecycled` (registered
    background task, crossing two `suspend(0)`): on master after #1944,
    `{c.hits, typeof(held)} = {1, 13}`, want `{0, 13}`. Control: an anonymous
    object alone held by the local survives.
  - `runSuspendOrderTask` does not register its task as a GC root (even the
    anonymous object is recycled across suspend under it); task-root tests
    must use `CreateBackgroundTask`.
  - A temporary conformance probe of the same bodies passed both stock WSL
    Toast and Barn over the real server (sweep timing missed the window), so
    no conformance test is added for this half; probe deleted.

## PR and conformance
- Barn PR MongooseMoo/barn#1944 opened, auto-merge queued (merge queue).
- The defect is Toast-observable (a live WAIF's :recycle runs) and no
  conformance test covered it. Writing two tests in
  `language/waif.yaml` in a moo-conformance-tests worktree
  (`C:/Users/Q/code/mct-issue-1918`, branch `claude/waif-held-by-anonymous`
  from origin/main), CRLF preserved:
  `waif_held_by_rooted_anonymous_object_is_not_recycled` and
  `waif_held_by_anonymous_object_under_rooted_waif_is_not_recycled`.
  Stock WSL Toast (`make conformance-toast ... K=waif_held_by`): 3 passed
  (admission + both). Barn on this branch (`make conformance BIN=bin-linux`):
  3 passed. Barn master fails the same scenario in the engine Go test.
- Order: Barn CI checks out the suite's current main, so the conformance PR
  merges only after #1944 merges, or every Barn PR on master would go red.

- #1944 merged. Conformance #330 updated with main and queued for auto-merge
  by the coordinator.

## Task-held fix (branch claude/issue-1918-task-roots)
- `db/store/store_reachability.go`: the WAIF/anonymous walk is the
  `waifAnonymousWalk` helper, shared by `persistentWaifRootSet` and the new
  `Store.AddReachableWaifs(set, values, anons)`.
- `engine/waif_lifecycle.go`: `liveWaifs` takes anonymous roots and expands the
  sibling WAIFs and those anonymous objects through `AddReachableWaifs`;
  `pendingWaifAnonRoots` = siblingAnon plus each batch entry's
  `DirectRoots.AnonRefs`. Callers: `flushDeferredGCBarrier` and `oracleCheck`
  (`engine/finalization_oracle_on.go`, build tag finalizationoracle).
- `decideConfined` (finalization_fast.go) is also anonymous-blind for
  `ownWaifs`, but a WAIF written into an anonymous object is marked escaped at
  commit, so it never reaches the confined path; not changed, not tested.
- Checks: TestWaifHeldByTaskHeldAnonymousIsNotRecycled passes (3 runs);
  go vet (also -tags finalizationoracle); go test store/engine/types/vm;
  go test -tags finalizationoracle ./engine; go test -race store/engine.

## Next step
PR "Fixes #1918", auto-merge, watch to merged.
