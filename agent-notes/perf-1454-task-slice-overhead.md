<!-- codex-stop: 01a22dbe-c263-7dc1-a086-20760ae52662 -->
- [x] Remove avoidable slice overhead in Barn #1454 and measure the affected path | Evidence: focused regression passes; 77 to 73 allocations for completion and 156 to 142 for suspend/resume across ten interleaved runs.
- [ ] Publish a dedicated PR and verify its CI and Elle evidence

# Goal

Take the most significant performance issue and fully solve it in its own PR.

## State

Selected #1454, which affects the common admitted task-slice path. Work is isolated on `perf/1454-task-slice-overhead`. The coverage-builtins PR touches the same file at its builtin-attempt setup and verb-frame setup, outside these changes. The baseline regression observed `snapshots open during the error hook = 2, want 1 (the hook itself)`. The candidate passes and the error hook publishes its own write.

Ten interleaved `BenchmarkTaskSliceOverhead` samples per revision on Windows amd64, Go 1.27.1, `GOMAXPROCS=2`, `-benchtime=160ms`, measured by `benchstat`:

| MOO eval | Baseline | Candidate | Allocations/op |
| --- | ---: | ---: | ---: |
| Complete | 18.65 µs/op | 17.48 µs/op | 77 → 73 |
| Suspend and resume | 44.92 µs/op | 41.88 µs/op | 156 → 142 |

A CPU profile of the suspend/resume bench contained both `moo.task` and `moo.verb` tags, including its intrinsic eval label `#-1:`. The benchmark measures the affected engine path. Production command latency remains unmeasured by this change.

## Decisions and why

The latest three completed goodput artifacts report 651–691 commands/s and 138.11–142.08 ms p99 at 16 players, compared with the open alarm's 352 commands/s and 288.7 ms p99. Map ranges and frame reuse already have implementations on master. The remaining slice overhead spans ordinary commands, retries, and resumed tasks. The task ends at the verified dedicated PR.

Use the task's execution lease to reuse the profiling label context across slices, retaining attribution for CPU and goroutine profiles. Capture the retry frames once with the existing frame-cloning helper and give each retry its own copy. Deferred finalizers and server hooks own their transactions, so use a direct view after publication and remove the stale post-commit commit paths. Use the existing pinned Elle PR workflow for isolation evidence.

## Surprises

The map-range issue remains open even though its optimization is present on master. The historical goodput alarm also remains open.

## Next step

Publish the dedicated PR and inspect its CI and Elle artifacts.
