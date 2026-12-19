Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"
- [x] Reproduce #1042 at its commit and on origin/master, bisect the fix | Evidence: FAIL at 7bb9dd57, skip on dcc15779; first fixed commit 55d80900 (PR #1107)
- [x] Read #799 kill reports and every later FuzzCheckpointResumeEquivalence job log | Evidence: 14 kills 2026-11-12..11-29, 58 later jobs with 0 killed workers
- [x] Add #1042 regression coverage and run it with `go test ./vm -run 'FuzzCheckpointResumeEquivalence/2576f618eab8a1ef|TestCheckpointResumeUnassignedIndexedBaseRaisesFirst|TestCheckpointResumeSeedsReachCheckpoint' -count=1`. Done when all pass | Evidence: PASS (seed SKIP, no task suspended), gofmt clean, go vet ./vm clean
- [x] Commit the seed, the test and this note with `git commit` on named paths. Done when git log origin/master..HEAD shows the commit | Evidence: commit "Cover fuzz issue #1042 in the checkpoint-resume property" on the branch

# release-fuzz-checkpoint-resume-equivalence

Goal: settle open nightly fuzz issues #1042 and #799 (target
./vm/FuzzCheckpointResumeEquivalence) before Barn v1.0.0. Done = each issue
reproduced or shown fixed on current origin/master, regression coverage added,
committed on branch release/fuzz-checkpoint-resume-equivalence. Not included:
push, PR, issue comments or closing.

## State

### #1042 (failed check, input 2576f618eab8a1ef) -- fixed on master by #1107

- Input decoded from the issue's base64 block; sha256
  2576f618eab8a1ef84447011063c82ce8974db9d65ec9f695ddfab3b80aa4142 matches.
- At the reported commit 7bb9dd57 (temporary worktree): FAIL
  `ExportNativeSnapshot: frame 0 (#0:): no held value for native operand kind 0
  from *ir.VariableTarget`.
- On origin/master (dcc15779): the input is SKIPPED, "no task suspended, so no
  checkpoint was taken".
- The generator changed between the two (master generates `f = 0.0;`, the
  reported commit `f = 1.5;`), so I also ran the program the reported commit
  generated, unchanged, on master: same skip. The difference is Barn, not the
  generator.
- The program's loop condition is
  `z[!suspend()..[...]] = s.location = f = 3` with `z` never assigned. Old
  Barn evaluated the range bound first, ran suspend(), and the native exporter
  had no held value for the unbound `z` base (the #950 bound-variable
  fallback, compiler/native_export.go, needs a bound local).
- git bisect --first-parent 7bb9dd57..origin/master, deciding by that program:
  first fixed commit 55d80900, PR #1107 "Raise E_VARNF before evaluating the
  index of an assignment to an unassigned variable" (fixes #1106).
  compiler/lower_assignments.go prepareCollectionBase now emits
  OP_GET_VAR slot; OP_POP before any index or bound, as Toast pushes the base
  first (toaststunt src/code_gen.cc push_lvalue / EXPR_ASGN, cited in
  agent-notes/fix-indexed-assign-varnf.md). The task raises E_VARNF before
  suspend(), so no frame with an unbound base can be exported.
- Bound-base variants on master all pass the property (probe, not kept):
  flat/nested index and range assignment with suspend() in the index or
  bound, list, string and map bases.

### #799 (infrastructure, worker SIGKILL) -- not recurring; cause of the one 11 GB worker not determinable

- 14 reports 2026-11-12 .. 2026-11-29, all "fuzzing process terminated by
  unexpected signal ... signal: killed", no input recorded (SIGKILL).
- Last kill: run 46293037214 (2026-11-29 18:03Z, head 8d6df098). The guest
  journal for it (agent-notes/sol-dec10-799.md) shows a memcg OOM of the
  listener cgroup at 12 GiB, killed vm.test anon-rss 11,101,012 kB.
- Every FuzzCheckpointResumeEquivalence job since, read from GitHub job
  logs: 2026-11-29 21:17Z .. 2026-12-18 08:35Z, 58 jobs, 0 killed workers.
  Failures in that window are all correctness findings (E_TYPE line
  differences, non-finite float, PropertyExpr export #1680, crypt
  randomness), each tracked elsewhere.
- Latest run 50258226148 retained heap captures (#1767 collector, 768 MiB
  anon RSS trigger): 4 workers, peak anon RSS 825-969 MB; top live
  allocations executeRangeSet -> ReplaceListRange (230 MB, 77 MB single
  slices) and the Go mutator (105 MB). Cgroup peak 7.76 GB current, of it
  2.55 GB anon. Barn's range set builds the result then checks
  max_list_value_bytes (vm/op_index.go executeRangeSet, "Check size limits
  on the result"), as Toast's EOP_RANGESET does (execute.cc:2387-2405,
  listrangeset then value_bytes check), so this is bounded at about twice
  the list limit and is Toast's behaviour.
- Toast's OP_ADD on lists checks max_list_value_bytes (execute.cc:1501-1512)
  and so does Barn (vm/op_arith.go:90). The claim in
  agent-notes/ci-fuzz-temp-on-tmpfs.md that list + has no limit on either
  engine is wrong on current source.

## Decisions and why

- #1042: no Barn source change. The defect was fixed by #1107 (Toast pushes
  the assignment base before index/bounds, toaststunt src/code_gen.cc
  push_lvalue). Coverage added: the issue's exact input as seed
  vm/testdata/fuzz/FuzzCheckpointResumeEquivalence/2576f618eab8a1ef (sha256
  verified; on master it skips, since master's generator emits a different
  program), and TestCheckpointResumeUnassignedIndexedBaseRaisesFirst in
  vm/checkpoint_resume_test.go, which replays the program the reported commit
  generated and requires the E_VARNF-before-suspend outcome (skip "no task
  suspended"). The seed alone would not cover the bug because of the
  generator change; the test does.
- #799: no harness change. Kills stopped after 2026-11-29 with no change
  attributable to this target; the worker memory measured since is bounded by
  max_list_value_bytes on range-set and list +, matching Toast. The one
  11 GB worker's input was never recorded (SIGKILL), so its program cannot be
  reproduced. Not marked fixed.
- Removed the earlier agent's untracked probes vm/zz_mem799_test.go and
  vm/zz_scan799_test.go (measurement scratch, not regression tests).

## Surprises

- The generator changed between 7bb9dd57 and master, so the issue's seed no
  longer produces the failing program; a source-level test was needed.

## Next step

Done after the commit. Not included: push, PR, issue comments or closing.

## PR draft

Title: Add checkpoint-resume regression coverage for fuzz issue #1042

Body:
Adds the failing input from #1042 to the FuzzCheckpointResumeEquivalence
seed corpus and TestCheckpointResumeUnassignedIndexedBaseRaisesFirst, which
replays the program that input generated at 7bb9dd57: a range assignment to
an unassigned variable with suspend() in the bound. The export failure
reproduced at 7bb9dd57 and was fixed by #1107 (E_VARNF is raised before the
index or bounds are evaluated, as in Toast), found by bisecting
7bb9dd57..master. The new test and seed pass on this branch; go vet ./vm and
gofmt are clean.

#799 (fuzz workers SIGKILLed, last on 2026-11-29) has not recurred in the 58
FuzzCheckpointResumeEquivalence jobs since; this PR does not change the
harness for it.

Fixes #1042

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires every input added under testdata/fuzz/ to fail on the base commit. These inputs pass on master, because master already fixed their bugs, so the check failed on PR #2370. They are removed from this branch: 2576f618eab8a1ef. The evidence above (bisect results, replays at the reported commits) stands without them.
