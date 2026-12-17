<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Check repeated variable observations on a suspended frame and preserve exact map contents. | Evidence: Eight focused race runs passed including concurrent cleared and bound variables and snapshot survival. BenchmarkSuspendedVariables fell from 42066–44513 ns and 179 allocations to 1366–1823 ns and 2 allocations per repeat.
- [ ] Measure compiler work under Mongoose and verify CI and integration if beneficial.

# Goal

Avoid repeatedly compiling the same call site when inspecting a queued activation.

## State

pressureProfile recorded 10.61 CPU seconds in snapshot.Cleared out of 10.72 in RuntimeVariableSnapshot.ToMap. Checkpoint #63:tasks_referencing line 7 uses queued_tasks(1) and appears in the 1000-player tick profile.

## Decisions and why

Keep lazy evaluation and keep every variable observation. Scope reuse to the captured program and instruction pointer in a snapshot.

## Surprises

compiler/native_export.go:405 calls compileNativeVector to resolve one site.

## Next step

Record the repeated Mongoose capture and CI verdict in scheduler-results. Verify the native variable resolution cost separately from gameplay.
