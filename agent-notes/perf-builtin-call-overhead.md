Plan: "Your job: the fixed cost of calling any builtin." "Find where it goes (pprof a Go benchmark of a loop calling task_id() and sin(0.5); vm/perf_bench_test.go has the harness) and remove it."
- [x] Profile the call path with `go test ./vm -run=^$ -bench='BenchmarkVM/(task_id|sin|loop)_1M' -cpuprofile cpu.prof` | Done when the per-call costs are attributed to functions | Evidence: see Findings below
- [x] Remove the overhead in vm/vm.go, vm/op_misc.go, builtins/registry.go, builtins/protected.go, builtins/descriptors.go, checked with `go test ./vm ./builtins -count=1` | Done when both packages pass | Evidence: ok vm 32.3s, ok builtins 53.9s
- [x] Go benchmark before/after with `base.test.exe` and `new.test.exe -test.bench=BenchmarkVM/...` interleaved, minimum of 5 | Done when task_id_1M and sin_1M are faster and no other BenchmarkVM workload is slower | Evidence: load 57%: task_id_1M 127.4 -> 94.5 ms, sin_1M 179.0 -> 153.2 ms, builtin_abs_200k 31.4 -> 26.5 ms. Full set at load 96%: one workload slower, BenchmarkVMListMembership/int_in 7.2 -> 8.2 ms, from listIndex alone, whose machine code is identical in both binaries (objdump) and whose address moved from 32 to 0 mod 64: code placement in the Windows test binary. The Linux deployment build shows no such change (bench_differ in_list 766 -> 759 ns, literal_pair 148 -> 148 ns).
- [x] bench_differ before/after with `python scripts/bench_differ.py --corpus corpus.txt --repeats 5 --barn-linux <binary> --out <dir>` | Done when ns/call for each targeted builtin is recorded for base and new | Evidence: two runs per binary, CPU load 29-66%, table under Results
- [x] gofmt, vet, staticcheck with `gofmt -l`, `go vet ./vm ./builtins` | Done when clean | Evidence: gofmt -l, go vet ./vm ./builtins and staticcheck 0.8.1 ./vm ./builtins print nothing; go test ./vm ./builtins ok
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

- builtins/registry.go: count-only signatures validated inline in ReadyBuiltin; the protection flag is read in offersRedirectForTask (isProtectedEntryForTask folded in) before the receiver test.
- vm/vm.go: the unary attempt is skipped unless the call passes one argument.

# Results (bench_differ, Test.db, net ns per call, minimum of two 5-repeat runs per binary)
loop_baseline ns/iter: toast 14.4, barn before 9.8, after 9.7

| builtin | toast ns/call | barn before | barn after | change |
|---|---|---|---|---|
| time | 30 | 163 | 130 | -20% |
| callers | 172 | 834 | 724 | -13% |
| caller_perms | 27 | 132 | 97 | -27% |
| max_object | 27 | 118 | 86 | -27% |
| buffered_output_length | 29 | 121 | 91 | -25% |
| task_id | 27 | 118 | 83 | -29% |
| set_thread_mode | 29 | 117 | 89 | -24% |
| ticks_left | 27 | 117 | 83 | -29% |
| task_perms | 27 | 117 | 83 | -29% |
| ftime | 46 | 164 | 137 | -17% |
| random | 60 | 156 | 129 | -17% |
| cos | 64 | 163 | 136 | -16% |
| sin | 64 | 167 | 135 | -19% |
| log | 62 | 158 | 130 | -18% |
| exp | 62 | 161 | 131 | -19% |
| is_player | 58 | 142 | 120 | -16% |
| floor | 56 | 140 | 112 | -20% |
| sqrt | 56 | 141 | 112 | -21% |
| ceil | 56 | 138 | 110 | -20% |
| parent | 59 | 138 | 114 | -17% |
| abs | 57 | 131 | 109 | -17% |
| valid | 59 | 140 | 111 | -21% |
| round | 56 | 130 | 105 | -19% |
| trunc | 56 | 129 | 103 | -20% |
| toobj | 71 | 148 | 119 | -20% |
| length_str | 58 | 94 | 91 | -3% |
| literal_pair | 93 | 148 | 148 | -0% |
| maphaskey | 179 | 268 | 227 | -15% |
| typeof | 52 | 68 | 65 | -5% |
| is_member | 290 | 231 | 208 | -10% |
| in_list | 1668 | 766 | 759 | -1% |

# What is left (pprof task_id_1M after the change)
executeCallBuiltin and below are 42% of an iteration: ReadyBuiltin 11%, builtinExecution 4.5%, the builtin 4%, the copy of the 96-byte types.Result out of the call about 5% (a store-forwarding stall on the first 16-byte load; Result is returned on the stack because it has more than nine words), NeedsLineSyncByID about 4%. executeLoop's own instructions are 36%: the loop around the call cannot run in registerLoop, which loop_baseline uses.

# Next step
Open the PR.
