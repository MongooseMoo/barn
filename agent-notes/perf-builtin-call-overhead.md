Plan: "Your job: the fixed cost of calling any builtin." "Find where it goes (pprof a Go benchmark of a loop calling task_id() and sin(0.5); vm/perf_bench_test.go has the harness) and remove it."
- [x] Profile the call path with `go test ./vm -run=^$ -bench='BenchmarkVM/(task_id|sin|loop)_1M' -cpuprofile cpu.prof` | Done when the per-call costs are attributed to functions | Evidence: see Findings below
- [x] Remove the overhead in vm/vm.go, vm/op_misc.go, builtins/registry.go, builtins/protected.go, builtins/descriptors.go, checked with `go test ./vm ./builtins -count=1` | Done when both packages pass | Evidence: ok vm 32.3s, ok builtins 53.9s
- [ ] Go benchmark before/after with `base.test.exe` and `new.test.exe -test.bench=BenchmarkVM/...` interleaved, minimum of 5 | Done when task_id_1M and sin_1M are faster and no other BenchmarkVM workload is slower
- [ ] bench_differ before/after with `python scripts/bench_differ.py --corpus corpus.txt --repeats 5 --barn-linux <binary> --out <dir>` | Done when ns/call for each targeted builtin is recorded for base and new
- [ ] gofmt, vet, staticcheck with `gofmt -l`, `go vet ./vm ./builtins` | Done when clean
- [ ] PR with `gh pr create --repo MongooseMoo/barn --base master` and `gh pr merge --auto` | Done when CI is green

# Goal
Cut the fixed cost of a builtin call (OP_CALL_BUILTIN to result push).

# Findings (pprof, task_id_1M on master)
- Every non-unary builtin call took the generic dispatch path in executeLoop and then Execute's large switch.
- The Result (96 bytes, returned on the stack) was zeroed and copied at each of executeCallBuiltin, CallByIDWithExecution and dispatch; the copies read back a struct the builtin had written with narrow stores.
- isProtectedEntry hashed the builtin name on every call when no builtin is protected (empty set projects to a nil byID).
- Signature.optionEnabled took Signature and config.Options by value, copying both on each call of a builtin with an option signature (the math builtins).

# Changes
- vm/vm.go: fkCallBuiltin runs the generic path's steps for OP_CALL_BUILTIN directly and ends on the shared executed tail.
- builtins/registry.go: Session.ReadyBuiltin returns e.fn when dispatch would run it at once (no redirect offered, no replay tape, arguments valid); the VM calls it directly, else CallByIDWithExecution.
- builtins/protected.go: empty protected set answers false without hashing.
- builtins/descriptors.go: optionEnabled takes pointers.

# Next step
Measure and open the PR.
