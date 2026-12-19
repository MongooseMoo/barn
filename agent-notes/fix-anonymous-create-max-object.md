Plan: "Read Toast's source to establish exactly what it does (including recycled_objects() and later create() results), then: (1) write a conformance test in moo-conformance-tests that passes on the managed WSL Toast oracle and fails on Barn, committed on its own; (2) make the smallest Barn fix so it passes, keeping MVCC correctness (`go test -race ./db/store ./engine`); (3) run the focused managed conformance selection on Barn (keep capability_admission in the selection, per AGENTS.md)."

- [x] Read Toast's source: `git -C /root/src/toaststunt show origin/master:src/db_objects.cc` and `src/objects.cc` Done when the rule is known | Evidence: db_objects.cc:97-101 db_set_last_used_objid loops while the top slot is empty and num_objects > last; objects.cc:389 takes last, :410 and db_objects.cc:430 (db_make_anonymous) restore it after a failed or anonymous create, so max_object() drops by exactly one when slot last is recycled; objects.cc:1268-1285 recycled_objects() scans to db_last_used_objid().
- [x] Confirm on both engines: `python scripts/bench_differ.py --corpus <probe> --repeats 1` Done when Toast and Barn values are recorded | Evidence: anon create Toast {#8, #7, {}, #8} vs Barn {#8, #8, {#8}, #9}; two recycled slots Toast max #8 vs Barn #9; failed create({p, p}) Toast max #8 vs Barn #9; failed create({p, q}) with a shared property, numbered and anonymous, Toast #9 vs Barn #10; live top unchanged on both.
- [x] Toast-green / Barn-red suite test: `make conformance-toast` and `make conformance` with `CONFORMANCE_PATHS=_tests/builtins/create_lowers_empty_top_slot.yaml K=create_lowers_empty_top_slot` Done when Toast passes and Barn fails | Evidence: Toast "6 passed"; Barn master "4 failed, 2 passed". Suite commit 1cc046dda797b21194251f18e534e0caf53fc8ce on test/anonymous-create-max-object.
- [x] Barn fix and unit tests: `go test ./db/store -run DropEmptyTopSlot -count=1` Done when both new tests pass | Evidence: TestDropEmptyTopSlotLowersOneRecycledSlot and TestDropEmptyTopSlotKeepsUncommittedAllocation PASS.
- [x] Package and race tests: `go test ./builtins ./db/store -count=1` and `go test -race ./db/store ./engine -count=1` Done when all pass | Evidence: ok builtins 58.8s, ok db/store 5.7s; race ok db/store 19.3s, ok engine 138.8s. gofmt -l and go vet ./db/store ./builtins clean.
- [x] Focused managed conformance on Barn: `make conformance CONFORMANCE_PATHS=_tests/builtins/create_lowers_empty_top_slot.yaml K=create_lowers_empty_top_slot` Done when all pass with capability_admission | Evidence: "6 passed, 2 deselected"; wider selection (create, anonymous, anonymous_identity_numbering, recycled_slot_visibility, max_object, recycled_objects, reset_max_object, objects, object_hierarchy) "335 passed".
- [ ] Pin the suite and open PRs: `gh pr create --repo MongooseMoo/barn --base master` then `gh pr merge <n> --repo MongooseMoo/barn --auto` Done when both PRs exist and Barn CI is green.

# Goal
Barn matches Toast: an anonymous create() or a create() whose parent change fails lowers max_object() by one when the top slot is recycled.

# State
Fix in builtins/objects.go (anonymous create path and failedParentChange) and db/store/store_metrics.go (StoreTxn.DropEmptyTopSlot). Pin moved to the suite commit carrying the test.

# Decisions and why
- Mirrors reset_max_object's store mutation (write lock, then ids.max/highWater), so recycled-read validation already covers the shortened range.
- highWater is lowered only by CAS from the top number: a higher mark means another task holds an uncommitted allocation, and reusing that number would duplicate it. In that case Barn keeps the slot where Toast (single-threaded) would drop it.
- The failed-create path goes coarse (beforeCoarse) only on its E_INVARG, which is rare.

# Surprises
Toast also lowers on a failed create (duplicate parents, conflicting parent properties), not only on anonymous create; both covered.
