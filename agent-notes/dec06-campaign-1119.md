<!-- codex-stop: 01a24dbb-3c40-7e51-8ded-1d761d9b8d03 -->
- [x] Verify the second checkpoint and restart against the managed ToastStunt oracle. | Evidence: `toast-second-final.xml`, format 17 checkpoint headers below.
- [x] Verify the same scenario against Barn. | Evidence: `barn-second.xml` reports `3 passed`, format 17 checkpoint headers below.
- [x] Record acceptance results and the outstanding source-line divergence. | Evidence: managed receipts and diagnostic patch listed below.

# Barn #1119 checkpoint and restart acceptance

## Goal

Verify the remaining checkpoint and restart acceptance following the merged production fix.

## State

Barn PR #1643 merged the display fix. The original delayed-fork audit and capability admission both passed on Barn in the same managed session as the two-restart probe. The issue's second queued checkpoint case is separate from the suspended-after-first-restart case described in ToastStunt #110.

Both managed sessions kept the same delayed fork queued across two explicit checkpoints and restarts. The post-second-restart assertion `[[], 1]` passed on each engine, establishing that the fork remained unexecuted and that `queued_tasks()` reported line 1. Both engines wrote `** LambdaMOO Database, Format Version 17 **`. The saved headers from their published `Test.db.new` files were:

| Engine | First checkpoint | Second checkpoint | Caught traceback and `callers()` |
| --- | --- | --- | --- |
| ToastStunt | `0 4 1796604811 851997473` | `0 1 1796604811 851997473` | `[3, 7]` |
| Barn | `0 4 1796604823 211` | `0 4 1796604823 211` | `[6, 10]` |

The uninterrupted control returned `[6, 10]` on each engine. Managed Barn reported `3 passed, 14695 deselected`. Managed Toast reported `1 failed, 1 passed, 14696 deselected`, with the single failure `expected = [6, 10], actual = [3, 7]` after the second restart. Capability admission passed on each engine. The separate attempt to run the original gated audit on the local stock Toast profile reported `Requires feature: fork`, so the two-restart comparison used the existing ungated line-number fixture.

## Decisions and why

The diagnostic patch extends the existing line-number fixture from suite PR #233 and retains its `[6, 10]` expectation. The empty-fork case from #187 covers liveness through two restarts without a source-line assertion. Suite PR #333 touches only the line-number fixture's `requires.builtins` declaration. The same fixture file is present on suite main and at Barn's conformance pin.

Both sessions used the pinned suite's 2,035-byte `src/moo_conformance/_db/Test.db`, SHA-256 `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e`. Commands used the Barn Makefile's `conformance-toast` and `conformance-k` targets in Debian WSL, with separate Linux uv environments and the canonical admission case. Raw checkpoint copies, JUnit, and `two-restart-diagnostic.patch` are under `/root/.cache/barn-dec06-1119` in that distro. The four captured checkpoints are under `barn-headers` and `toast-final-headers`.

## Surprises

Toast's `src/tasks.cc:1904` writes the result of the line lookup, whose cache hit in `src/decompile.cc:1066` returns 1 for the restored fork at its initial instruction. Barn loads the saved source origin in `engine/task_load.go:194`, preserves it in `task/snapshot.go:353`, and writes it in `db/format/writer_task.go:68`. Copying Toast's second checkpoint header and subsequent traceback for this same input and format would undo the source-origin preservation introduced by Barn PR #1626.

## Next step

The evidence is ready for a decision on the source-origin divergence. Issue #1119 still requires a shared passing conformance assertion for the second checkpoint and restart. The diagnostic patch reproduces the divergence with the existing line-number expectation.
