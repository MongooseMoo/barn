Plan: "builtins that read or change the running task and its frames, and the verb calls they sit on" — remove Barn's extra work in callers(), pass(), verb calls, new_waif(), task_local/set_task_local, set_task_perms, seconds_left and raise relative to Toast.

- [x] Measure before | Evidence: bench_differ on master 291c3336 (Windows load 94%) min ms Toast/Barn: callers 80.79/379.05, callers_in_verb 104.02/463.81, new_waif 10.40/54.35, new_waif_existing 10.00/47.25, pass 71.37/151.26, pass_existing 68.84/135.38, verbcall_baseline 5.96/12.15, verbcall_existing 5.88/9.58, task_local 65.85/158.01, set_task_perms 69.40/185.63, seconds_left 65.58/101.51, raise 66.49/80.06, loop_baseline 1.54/0.85
  `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --barn-linux <scratch>/barn-before --out <scratch>/before`
  Done when: report.md exists with every targeted workload matching values.
- [x] callers(): build frame lists in one block and share the eval wrapper rows | Evidence: go test ./builtins ./types ok; interleaved Go bench (Windows): callers 2,800,105 -> 64 allocs and ~440 -> ~78 ms per 400k calls; callers_in_verb 10 -> 2 allocs per call, ~610 -> ~205 ms
  `go test ./builtins ./types`
  Done when: tests pass and the Go in-process bench shows fewer allocations per call.
- [ ] Profile and fix pass, verb call, new_waif and set_task_perms with `go test ./internal/dbtool -run '^$' -bench BenchmarkScratchFrame -cpuprofile cpu.prof` (scratch bench, not committed). Done when: each change has an interleaved before/after measurement.
- [ ] Remaining hot spots (pass, verb call, new_waif, set_task_perms): profile and fix
  `go test ./internal/dbtool -bench BenchmarkScratchFrame -cpuprofile` (scratch bench, not committed)
  Done when: each change has a before/after measurement.
- [ ] Measure after
  `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/after`
  Done when: report.md exists with all values matching.
- [ ] Package gates for touched packages
  `gofmt -l`, `go vet`, `go test` on touched packages
  Done when: all pass.
- [ ] PR
  `gh pr create --repo MongooseMoo/barn --base master`, `gh pr merge --auto`, `gh pr checks --watch`
  Done when: checks green and auto-merge queued.

## Goal
Bring the task and frame builtins and the verb call path closer to Toast's per-call cost without changing behaviour.

## State
callers() rewritten (builtins/tasks.go): rows built into one value array (types.AppendListRows), eval wrapper rows cached per (player, location, line flag) as immutable lists.

## Decisions and why
- The verbcall_baseline/pass/new_waif corpus lines create their objects in the timed task. Barn's per-transaction verb memo never files walks through objects the transaction owns (db/store/store_resolve_cache.go CORRECTNESS comment), so each of those calls walks the ancestry. Changing that is a dispatch-memo isolation change (AGENTS.md: Elle checker) and is not done here; existing-object variants are measured alongside.

## Surprises
- Workstation CPU load 58-94% from other sessions during every run; Go benchmark numbers vary by up to 2x run to run, so before/after binaries are run interleaved.

## Next step
Profile pass_existing and new_waif_existing.
