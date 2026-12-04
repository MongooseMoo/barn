<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Measure and replace the three polling waits with deadline-preserving readiness waits. | Evidence: Actual park/lease, barrier, timed eval and cancellation tests, with the paired benchmark results below.
- [ ] Verify focused behavior, race checks, and pinned hosted isolation verdicts.
- [ ] Draft and hand off an independently scoped PR, then monitor exact-head checks.
- [ ] Verify native integration and issue closure.

# Barn #1453 scheduler and GC wake paths

## Goal

Wait for lease, barrier and scheduler changes without periodic polling. Preserve fail-closed GC, lock ordering and eval cancellation.

## State

`awaitGCParked` checks the execution-lease map and sleeps for 50 µs. The maintenance sweep does this both before and after taking VMStartMu. The lifecycle's two private barriers use a 50 µs TryLock retry. Synchronous Eval repeatedly allocates 1 ms timers while no tasks dispatch.

Baseline medians for the existing implementation were 532 µs after a scheduled 250 µs GC lease release, 524 µs after a scheduled 250 µs barrier release, and 20.75 ms for a 20 ms eval suspend. Median allocations were 5, 2, and 200 respectively (Windows amd64, one Go processor, three 350 ms repeats). The benchmark uses production waits and task state transitions.

## Decisions and why

Use a wake scoped to each handshake and recheck its predicate under the existing mutex. Make barrier waiting bounded and keep nonblocking opportunistic acquisition. Eval uses the existing whole-runtime scheduler wake plus the eval task's explicit kill context and existing indefinite budget.

GC coalesces progress when a VM parks or drops an execution lease. A ready notification does not bypass the predicate, including the second phase under VMStartMu. The two barriers keep their existing mutex acquisition and add a lightweight release notification only while a maintenance waiter exists. Eval keeps one reusable timer for the next ready deadline or its ten-second indefinite deadline, and independently watches the task's kill context.

## Measurements

Five net code paths were exercised by four test functions: first and second lease observations, a VM staying parked until release, the uncontended-versus-held barrier deadline, timed eval, and explicit kill while the eval is suspended.

Windows amd64, Ryzen 9 5950X, one Go processor, three 350 ms repetitions:

| Case | Before time | After time | Before allocs/op | After allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Scheduled GC lease release | 532.36 µs | 536.11 µs | 5 | 9 |
| Scheduled barrier release | 523.97 µs | 539.95 µs | 2 | 5 |
| 20 ms suspended eval | 20.749 ms | 20.359 ms | 200 | 152 |

## Surprises

The Windows wake benchmarks show no latency improvement for the two short waits. Their timed paths allocate a channel per GC handshake and a timer only when waiting. Ordinary barrier acquisition still uses its mutex. Eval saves periodic timer allocations, around 3.2 KB per measured operation.

## Next step

Hand off the independent local commit and PR draft for publication. The focused tests and benchmark passed three repeats (`ok github.com/MongooseMoo/barn/engine 4.058s`). Native race testing is still running. Preserve the pinned hosted isolation results once published.
