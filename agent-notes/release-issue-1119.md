# Release issue 1119

## Goal

Fix MongooseMoo/barn#1119 ("queued_tasks() reports the saved line for a delayed fork after restart; Toast reports 1") before the v1.0.0 release, or record what cannot be fixed in Barn.

## State

Done when (from the issue):
1. The row passes on Barn with the `fork` name declared, no expectation changed. **Met on master; no Barn change needed.**
2. A second checkpoint and restart of the same fork gives Toast's line on Barn, pinned by a Toast-passing conformance test. **Not done, on purpose: Toast's second-checkpoint behaviour is the ToastStunt bug lisdude/toaststunt#110 (see Decisions).**

Evidence for 1 (2026-12-18, origin/master dcc15779 in worktree C:/Users/Q/barn-work/rel-1119):
- Barn declares `feature.fork` and `feature.forking` when its parser accepts fork statements: `profile/manifest.go:136-142`. The suite row itself now requires only `builtins: [queued_tasks/1, time]` (suite origin/main 0698b8f, `src/moo_conformance/_tests/audit/task_scheduling_toast_oracle.yaml:713-714`).
- Restored-fork display line 1 comes from #1643; Barn's queue row reads `t.ForkInfo.FirstLine` only when set, else `LineForIP(0)` (`task/snapshot.go:353-366`), and the loader keeps the saved origin (`engine/task_load.go:173`, `:202`).
- Managed run, WSL Debian, suite worktree C:/Users/Q/barn-work/suite-barn-issue-1119 at origin/main 0698b8f, Test.db SHA-256 1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e:
  - Barn (`make conformance-k K=audit_delayed_fork_preserves_identity_locals_and_schedule_across_restart CONFORMANCE_PATHS=_tests/audit/task_scheduling_toast_oracle.yaml`): capability_admission PASSED, row PASSED, "2 passed, 34 deselected".
  - Toast (`make conformance-toast`, same K and paths, /root/src/toaststunt/build-release/moo): "2 passed, 34 deselected".
- Regression test already on master: `engine/queued_fork_display_line_test.go` (`TestQueuedRestoredForkListsLineOneAndRetainsItsSource`: queue line 3 live, 1 after each of two restarts, saved header line 3 both times, traceback line 4). `go test ./engine -run 'TestQueuedRestoredForkListsLineOneAndRetainsItsSource$|TestLoadQueuedForkNumbersLinesFromHeaderFirstLine$' -count=1`: PASS.

## Decisions and why

- No Barn source change. Bullet 1 already holds; a regression test already covers it.
- Bullet 2 not implemented. Toast source (origin/master): `src/tasks.cc:1906` writes `find_line_number(ft.program, ft.f_index, 0)`; `src/decompile.cc:1069-1070` returns the cached line when pc and vector match; `src/program.cc` `new_program` seeds that cache with line 1, pc 0, MAIN_VECTOR. A fork reloaded by `read_task_queue` (`tasks.cc:2069` sets `first_lineno`) is MAIN_VECTOR at pc 0, so Toast writes 1 at the next checkpoint and loses the origin; after the second restart its tracebacks and callers() are shifted (PR #1989 recorded Toast [3, 7] vs the uninterrupted [6, 10]). Barn writes the saved origin again (`db/format/writer_task.go:82`, from #1626) and keeps [6, 10].
- That Toast behaviour is filed upstream as lisdude/toaststunt#110. Q's own comment there (2026-11-23) on this exact queued case: the checkpoint writer "uses the same cached lookup, so saving it again writes 1. The fix should preserve the saved source line in both the queued and suspended cases." Barn already does what that comment asks. Copying Toast would make Barn report wrong traceback lines after a second checkpoint and undo #1626 (which fixed #1354). So no Toast-passing conformance test pinning "1 on second checkpoint" was written: it would pin a Toast bug.
- Suite worktree C:/Users/Q/barn-work/suite-barn-issue-1119 (branch release/barn-issue-1119) was created only to run the managed row; it has no commits.

## Surprises

- The issue's second "Done when" bullet contradicts Q's later upstream comment on lisdude/toaststunt#110. The fix belongs in ToastStunt (`write_forked_task` should not use the line cache for a reloaded fork, or the cache should be seeded from `first_lineno`).

Resume check (2026-12-18, after session restart): branch release/issue-1119 holds the note commit, worktree clean; the two engine tests re-run PASS (`ok github.com/MongooseMoo/barn/engine 0.318s`).

## Next step

Q decides whether #1119 closes with bullet 2 delegated to lisdude/toaststunt#110 (Barn already preserves the line), or whether Barn must copy the Toast bug. Nothing else is left in Barn.

## PR draft

No Barn code change, so no PR is needed. If Q wants the note landed:

Title: Record that issue 1119's remaining second-checkpoint line is ToastStunt #110

Body: Adds the task note for #1119. On master the delayed-fork restart row passes on Barn and on the stock WSL Toast oracle in the same managed selection (capability admission included), and engine/queued_fork_display_line_test.go covers queue line 1 across two restarts. Toast's line 1 after a second checkpoint is the upstream bug lisdude/toaststunt#110; Barn keeps the saved source line, as the comment on that issue asks.

Refs #1119
