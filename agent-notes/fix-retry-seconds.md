# Do not charge a rerun for its discarded attempts' seconds

Plan: "Make it so!"

## Goal

A slice rerun after a write conflict gets the seconds its first attempt had,
as it already gets the ticks. Toast runs the slice once, so on Toast the work
of a discarded attempt does not exist.

- [x] The test fails without the fix and passes with it | `go test ./engine -run TestDiscardedAttemptsAreNotChargedSeconds` | Done when: ok | Evidence: ok; without the fix "Task ran out of seconds" on the fourth attempt
- [x] The real world's startup task finishes on Barn | the two-suite run on the saved world | Done when: no "ran out of seconds" in its log | Evidence: none in two runs; one in each run before
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

`RestoreRetryState` kept the CPU spent. A startup slice of 10 million ticks
lost two commits and died on its third attempt after 1,024 ticks, and the rest
of `#0:server_started` was lost with it. `sliceEntryCPU` now sits beside
`sliceEntryTicks` and is restored with it, also for the part of a slice after
external I/O.

## Decisions and why

- Keeping the seconds was added when that limit was wall time, to stop endless
  reruns. The limit is now the program's CPU, and reruns are bounded by the
  retry cap and the commit gate.

## Next step

Watch CI, merge.
