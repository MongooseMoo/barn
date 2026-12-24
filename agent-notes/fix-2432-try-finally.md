<!-- codex-stop: 01a29b7b-97b7-7982-b6b7-6c83a09b885e -->
- [x] Resolve #2432 in an isolated worktree with regression coverage and before/after measurements. | Evidence: TestFastFinallyDispatch failed for both wide instructions before the change. All TestFastFinally cases now pass in barn-2432.
- [ ] Commit and open a pull request linked to #2432.
- [ ] Verify green CI, merge, and check issue closure.

# Goal

Reduce dispatch overhead for ordinary try/finally blocks while preserving unwinding.

## State

The compiler emits one TRY_FINALLY_WIDE and two END_FINALLY_WIDE instructions at compiler/lower_control.go:515,611,621. All three previously went through generic dispatch in vm/vm.go. The fast switch now handles normal entry and both normal exits.

For a million empty blocks, scripts/bench_differ.py in Debian WSL measured median Barn time of 99.85 ms before and 52.24 ms after. Toast measured 23.84 ms and 20.95 ms. Each run had ten matching results for each of six probes covering the loop, tick charge, outer handler and pending return, error and jump.

On Windows amd64 the direct BenchmarkVM/try_finally_1M benchmark went from 98.85 to 51.32 ms per million blocks, down 48.08% with 22 allocations on both sides (benchstat, ten samples of three iterations).

## Decisions and why

Charge entry before installing a handler. Share handler creation and matching in vm/control.go so nested cleanup cannot pop another block's handler. Leave pending reasons to executeEndFinally.

## Surprises

The optimized loop still took 2.49 times as long as Toast in the paired run.

## Next step

Publish the PR and follow the required checks through the master merge queue.
