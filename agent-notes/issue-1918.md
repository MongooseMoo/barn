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
- Same class, VM side, not fixed here: `engine/waif_lifecycle.go` `liveWaifs`
  adds VM roots with `CollectWaifsFromVMInto` (AddReachable), which also does
  not follow VM-held anonymous objects to their WAIFs. Not verified as a live
  defect (no test written); reported to the caller.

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

## Next step
Watch #1944 to merged; then open and merge the conformance PR.
