<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair Barn #1481 | Evidence: Ten samples per head measured list allocation 2,064 to 22 and count allocation 2,063 to 10 per call. The anonymous count and restored suspension tests passed.
- [ ] Verify PR checks, merge and issue closure

# Barn #1481

## Goal

Avoid building invisible and unused queued task listings while preserving current visibility and order.

## State

`GetQueuedTasks` selects candidate tasks, and `builtins/tasks.go:43–90` excludes the caller and staged kills before building and sorting every remaining MOO task row. Only afterward does it filter on the activation programmer and anonymous receiver ownership, or discard the rows in count mode. This builds variable maps unnecessarily for count calls and for callers who cannot see the corresponding activation.

`task/task.go:1328–1371` derives visibility from the current activation, the saved slice entry for a running task, or the task programmer if no frame is available. The task owner can differ from that programmer. Anonymous receiver ownership is a store-transaction check and must remain in both count and list modes.

## Decisions

Apply the effective-programmer filter within the same task lock that captures the activation. In count mode only capture the receiver for the anonymous ownership check, then return the visible count without building rows or sorting. List mode retains the start-time, queue sequence, and ID ordering.

## Benchmark

The benchmark registers 256 suspended tasks with three variables each. The nonwizard caller sees one task. Windows amd64, `-cpu 2 -count 10 -benchtime 100ms`, using the same fixture and benchstat for both versions. Filtered listing changed from 573.06 to 22.14 microseconds and 355.172 to 8.070 KiB per call. Counting with variables requested changed from 584.62 to 19.79 microseconds and 355.125 to 6.617 KiB per call.

## Next step

Publish the PR, verify all checks, then submit the verified head to the queue.
