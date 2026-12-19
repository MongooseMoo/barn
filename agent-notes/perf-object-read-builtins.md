Plan: "Your job: builtins that read objects." Remove the extra work (allocation, copying, repeated lookups) in properties, children, ancestors, verbs, descendants, parents, locations, isa, respond_to, property_info, verb_info, is_clear_property, is_player, parent, valid and occupants, keeping Toast behaviour and MVCC read tracking.

- [x] Profile each builtin in-process on Test.db | `go test -c ./internal/dbtool` with a temporary EvalSession profiling test (not committed), Done when every targeted builtin has a CPU profile | Evidence: profiles showed properties spending 0.89s of 1.22s in one propTable lookup per name, children/ancestors/parents/locations dominated by result-list allocation, property_info/verb_info allocating a perms string and a 2-allocation list, occupants/isa allocating parent slices.
- [x] Add a Go benchmark of the builtin bodies | `go test ./builtins -run '^$' -bench BenchmarkObjectReadBuiltins -cpu 1`, Done when it runs on the corpus shapes (#1 with 7 children, #3 player in #2, #0 with 6 properties, verb foo, child #9) | Evidence: builtins/object_read_bench_test.go, baseline recorded below.
- [x] Remove the extra work | `gofmt -l db/store builtins`, `go vet ./db/store ./builtins`, Done when allocations drop with no behaviour change | Evidence: perms strings from tables; NewList2/NewList3 in property_info/respond_to/verb_info; ancestors/descendants box straight from the walk's inline buffer; occupants/isa use stack buffers and skip the repeated valid checks; verbs with one verb uses one allocation; properties drops the range-over-func call per name.
- [x] Test the touched packages | `go test ./db/store ./builtins -count=1` and `go test -race ./db/store ./engine -count=1`, Done when all pass | Evidence: all ok (store 4.5s, builtins 51s; race store 15.9s, engine 122.6s).
- [x] Measure before and after | `python scripts/bench_differ.py --corpus <targets + loop_baseline + task_id> --repeats 5 --barn-linux <bin>`, Done when both binaries have two interleaved runs | Evidence: table in the PR body; workstation load 40-60% throughout (never idle in 9 minutes of polling).
- [ ] Open the PR and get checks green | `gh pr create --repo MongooseMoo/barn --base master`, `gh pr checks <n> --repo MongooseMoo/barn --watch`, Done when every check passes.

## Decisions and why
- definedPropertyNames keeps its per-name slot lookup. Trusting the leading propDefsCount entries halved properties() in the Go benchmark, but db/store/readable_names_test.go builds propDefsCount=4 with a clear inherited slot and a missing name among the leading entries and requires properties() to omit them.
- children() still boxes a fresh list: Toast returns var_ref of its stored list (objects.cc bf_children), Barn stores children as orderedEdges and would need a boxed-list cache invalidated at every children write site (orderedEdges.replace mutates in place).
- walkHierarchy keeps a comment where the removed `var inline` line was, so the call sites below keep their line offsets in default.pgo.

## Surprises
- bench_differ on the PGO build shows is_player and is_clear_property 5-15 ns slower after, but go tool objdump shows identical instruction streams at the same 64-byte alignment for every function on those paths (builtinIsPlayer, builtinIsClearProperty, builtinValid, Session.dispatch, CallByIDWithExecution, VM.executeCallBuiltin, VM.executeLoop, StoreTxn.object/existingObject/markObjectScalarRead/markExistenceRead/FindLivePropertyWithClearState/resolvePropertyFromAt), and the PGO-built Go benchmark shows them equal. The shift is binary layout, not work.

## Next step
Open the PR, queue auto-merge, watch checks.
