<!-- codex-stop: 01a24dd8-9a94-7533-9517-13ae54a1424f -->
- [x] Reuse pooled VM builtin execution state and release prior execution references. | Evidence: TestResetReusesBuiltinExecutionAcrossSessions passed after failing at reset on the baseline.
- [x] Verify session rebinding and measure pooled execution in focused tests and a benchmark. | Evidence: focused pool tests PASS and BenchmarkPooledVMBuiltin dropped from 272 B/op and 10 allocs/op to 0 B/op and 0 allocs/op across 10 Windows/amd64 samples per version.
- [x] Prepare the fix and PR body for #1926. | Evidence: git diff --check exited 0 and the PR body is below.
- [ ] Verify checks for the published fix commit.

# Barn #1926

## Goal

Reuse builtin execution state in pooled VMs, bind it to the current session, and release references to prior executions.

## State

The synchronous paths in `engine/call_verb.go` acquire a VM, bind the caller's session and context, and release it when ownership permits. The reset now retains the builtin execution and VM-bound callbacks while clearing the cached session, registry, task, context, pending-finalization hook, and suspension flag.

## Decisions

`builtins/registry.go` checks both session and registry identity before builtin dispatch. Bind both from the current VM's session and use the existing context and task rebinding. The regression calls reset directly to guarantee reuse of the same object, then dispatches `task_id()` from a different session, registry, store, and task.

## Verification

- Baseline regression output: `reset discarded reusable builtin execution or its callback`.
- Updated regression output: `--- PASS: TestResetReusesBuiltinExecutionAcrossSessions (0.00s)`.
- Benchmark command: `go test ./vm -run '^$' -bench '^BenchmarkPooledVMBuiltin$' -benchmem -cpu 1 -benchtime 100ms -count 10`.
- Benchstat allocation output: `272.0 ± 0% → 0.0 ± 0% B/op`, `10.00 ± 0% → 0.00 ± 0% allocs/op`. The benchmark uses a single builtin on a pooled VM with a prepared program and task context.

## Next step

The parent thread owns publication and queue entry. Check the published fix commit when available.

## PR body

Closes #1926

Keep the builtin execution and its VM-bound callbacks when a VM returns to the pool. Clear the previous task, context, session, registry, and per-call flags on release. Bind the next caller's session and registry before dispatch.

The focused VM pool tests passed, including a regression that reuses the execution across distinct sessions, registries, stores, and tasks. Across ten benchmark samples per version, the pooled builtin call went from 272 to 0 bytes per operation and from 10 to 0 allocations per operation.
