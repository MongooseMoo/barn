Plan: "builtins that change objects ... Read Toast's implementations ... and Barn's ..., profile the Go side, and remove the extra work."

- [x] Baseline: bench_differ on the targeted corpus lines plus loop_baseline, CPU load logged `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/before` | Done when report.md exists with all nine rows | Evidence: before/report.md, all nine rows match Toast's values; CPU load 67-87% from other sessions
- [x] Go benchmark and profiles of each workload `BARN_BENCH_DB=<Test.db> go test ./internal/dbtool -run '^$' -bench BenchmarkObjectMutationBuiltins` | Done when each builtin's CPU and alloc profile is read | Evidence: internal/dbtool/object_mutation_bench_test.go; profiles read, findings below
- [x] Cut chparent and chparents allocations and commit, measured with `BARN_BENCH_DB=<Test.db> go test ./internal/dbtool -run '^$' -bench 'BenchmarkObjectMutationBuiltins/chparent' -benchtime 10x -count 3 -benchmem` | Done when the Go benchmark ns/iter drops and go test ./db/store ./builtins passes | Evidence: chparent 25,062 -> 14,196 ns/iter, chparents 25,562-30,673 -> 15,768-16,654 ns/iter (two calls per iter, Windows, k=5000); go test ./db/store ./builtins ok
- [x] Cut create(#1, 1) cost (anonymous create and its orphan recycle) and commit, measured with `BARN_BENCH_DB=<Test.db> go test ./internal/dbtool -run '^$' -bench 'BenchmarkObjectMutationBuiltins/create_anon' -benchtime 10x -count 3 -benchmem` | Done when ns/iter drops and go test ./db/store ./builtins passes | Evidence: create_anon 28,044-34,008 -> 20,516-21,749 ns/iter (Go bench, includes the boundary recycle of the orphans); go test ./vm ./db/store ./builtins ./internal/dbtool ./engine ok
- [x] Cut move cost and commit, measured with `BARN_BENCH_DB=<Test.db> go test ./internal/dbtool -run '^$' -bench 'BenchmarkObjectMutationBuiltins/move' -benchtime 10x -count 3 -benchmem` | Done when ns/iter drops and go test ./db/store ./builtins passes | Evidence: move 2,782-3,020 -> 2,214-2,342 ns/iter (Go bench, GOGC=400 as barn sets, 4 runs each); go test ./db/store ./builtins ./internal/dbtool ok
- [x] Cut add_property/delete_property, clear_property, set_property_info and set_player_flag cost and commit, measured with `BARN_BENCH_DB=<Test.db> go test ./internal/dbtool -run '^$' -bench 'BenchmarkObjectMutationBuiltins/(add_delete_property|clear_property|set_property_info|set_player_flag)' -benchtime 10x -count 3 -benchmem` | Done when ns/iter drops or the remaining cost is measured and explained, and go test ./db/store ./builtins passes | Evidence: remaining cost measured and explained, no change kept: per-call builtin bodies are set_player_flag ~105 ns, set_property_info ~110 ns, clear_property ~250 ns, add_property ~880 ns, delete_property ~530 ns (CPU profiles, GOGC=400); the rest of those workloads is the VM building the {player, "rc"} literal with its list-limit check (fastListPair -> CheckListLimitForTask -> ValueBytes, 29% of set_property_info) and builtin dispatch, outside these builtins. add_property does the lookups Toast db_add_propdef does (db_find_property up the ancestry, property_defined_at_or_below); dropping its separate local-slot lookup measured no change (2,352-2,503 vs 2,411-2,522 ns/iter) and was reverted. go test ./builtins ok
- [x] Remove the extra work found in the profiles (builtins/ and db/store) | Done when the Go benchmark shows the reduction and the changed store functions are listed below | Evidence: the three steps above; store functions listed under "Store functions changed"
- [ ] Gates `gofmt -l`, `go vet ./builtins ./db/store ./internal/dbtool`, `go test ./builtins ./db/store ./internal/dbtool ./engine`, `go test -race ./db/store ./engine` | Done when all pass
- [ ] After: bench_differ on the same corpus `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/after` | Done when every targeted row is measured and none is slower
- [ ] PR `gh pr create --repo MongooseMoo/barn --base master` then `gh pr merge --auto` and `gh pr checks --watch` | Done when checks are green

# Goal
Cut Barn's per-call cost of chparent, chparents, create(#1, 1), move,
add_property/delete_property, clear_property, set_player_flag and
set_property_info toward Toast's (2026-12-18 builtin bench, origin/builtin-bench-vs-toast).

# State
Planning.

# Decisions and why
- chparent/chparents: the builtin walked the new ancestry twice (HasDefinedPropertyConflictWithAncestry, then DefinedPropertyNamesInAncestry); StoreTxn.HasChparentPropertyConflict does it once with the same read marks.
- Published relationship facets (parents, children, contents, anonymousChildren, chparentChildren) are immutable: every writer replaces them whole or edits a clone. AdoptLiveRelationships now shares them instead of copying.
- create: vm.pushInitialize resolves initialize before calling it, so an object without one (the usual case) returns without building and discarding the E_VERBNF MooError (fmt.Errorf, PublicLiteral, list value). The found case passes the resolution, including CallTarget's owner flag, to startVerbCallResolved, so it is not looked up twice.
- move: types.NewMap for last_move was a fifth of move's CPU (generic dedup, two key hashes, byte sizes, allocation). A map value is immutable, so StoreTxn staging keeps the last two last_move maps by (second, source) and a move in the same second from the same source shares an equal one. The renewal field audit lists the memo as fresh.
- ChangeParents: a leaf object skips the descendant reseed bookkeeping (subtree map, changedAncestors, otherAncestors); relationshipWritableImages keeps up to 8 images in a slice.

# Store functions changed
- txnStagedWrites.lastMove (new) and StoreTxn.MoveObject.
- Store.attachChildToParentsLocked: a loaded object's empty chparentChildren map is replaced by a new map, not cloned.
- StoreTxn.resolveVerbByWalk: a not-found verb's error is a verbNotFoundError string type whose message is formatted only when read (same text).
- StoreTxn.HasChparentPropertyConflict (new), StoreTxn.AdoptLiveRelationships, StoreTxn.ReseedInheritedProperties (subtreeSet)
- Store.relationshipWritableImages, Store.ChangeParents, Store.reseedInheritedPropertiesLocked, inheritanceSubtree (returns subtreeSet), otherAncestors, changedAncestors

# Surprises
- Barn runs with GOGC=400 (config.DefaultGCPercent); the Go benchmark at the test default GOGC=100 overstates allocation wins. Measure with GOGC=400.
- create(#1, 1) in a loop: Barn recycles the orphaned anonymous objects at the task boundary (engine/finalization_fast.go), Toast after the task as well, so bench_differ's ftime bookends exclude it; inside the loop #1's anonymousChildren persistent trie grows to every created object, so each create copies about four trie branches.

# Next step
Baseline measurement.
