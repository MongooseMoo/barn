Plan: "Job: resolve the open nightly fuzz issues #1080, #1060, #1044, #1023, #1003, #988 on MongooseMoo/barn before Barn's v1.0.0 release." (team lead's brief, brief-fuzz-suspended-stack-checkpoint.md in the session scratchpad)

- [x] Read the six issues and their inputs: `gh issue view <n> --repo MongooseMoo/barn --json body,comments`; Done when each issue's input and error are recorded | Evidence: Findings table below; three inputs, each reported twice
- [x] Save the inputs to the corpus: `base64 -d` into vm/testdata/fuzz/FuzzSuspendedStackCheckpoint; Done when sha256 matches the issue | Evidence: sha256sum gives 414b4e27..., 1bcff1c7..., 00439063..., each equal to its file name prefix and the issue's stated sha256
- [x] Reproduce on master: `go test ./vm -run 'FuzzSuspendedStackCheckpoint/<id>$' -count=1 -v`; Done when each input's outcome is known | Evidence: all three PASS on dcc15779, not skipped
- [x] Find the fixing commit: same command at 44a23dba, 8450fa82^1, 8450fa82; Done when the flip is located | Evidence: FAIL at 44a23dba and 8450fa82^1 with the issues' exact errors, PASS at 8450fa82 (#1059); moo-fuzz-source renders identical programs at 44a23dba and master
- [x] Commit corpus inputs and note: `git add <named paths> && git commit`; Done when git log shows the commit and git status shows nothing of mine | Evidence: commit "Keep the six FuzzSuspendedStackCheckpoint reports as seed regressions" on release/fuzz-suspended-stack-checkpoint; git status clean

# Release fuzz: FuzzSuspendedStackCheckpoint issues #988 #1003 #1023 #1044 #1060 #1080

## Goal

Resolve the six open nightly fuzz issues for `./vm/FuzzSuspendedStackCheckpoint` before v1.0.0: reproduce each failing input on current master, fix Barn or the harness if still broken, otherwise name the fixing commit and keep the input as a seed.

## State

Done. All six issues are one defect, already fixed on master by PR #1059 (commit 69399559, "Let recreate() reuse a slot loaded as recycled", merge 8450fa82). No Barn source change was needed; the three failing inputs are added to the seed corpus.

## Findings

Three distinct inputs; each was reported twice (the later issue repeats the earlier one's signature):

| Input (vm/testdata/fuzz/FuzzSuspendedStackCheckpoint/) | sha256 (matches the issue) | Issues | Reported error |
|---|---|---|---|
| 414b4e27753f030e | 414b4e27...86feb1d | #1023, #1080 | E_INVARG at line 63, world history lane 1 |
| 1bcff1c745b74509 | 1bcff1c7...5808d98a | #1003, #1060 | E_VARNF "v" in s2 line 4 |
| 00439063623c917d | 00439063...4ca8d2f7 | #988, #1044 | E_INVARG at line 99 |

Every generated program recycles an object before the checkpoint and calls `recreate()` on that slot after the reload (414b calls it through `call_function("recreate", ...)`, generated line 45; 1bcff in verb s4; 00439 five times, in initialize/exitfunc hooks and at top level).

Cause: after a checkpoint reload, a slot written as "#N recycled" has no placeholder object, so `Store.Recreate` returned "object #N does not exist" and `recreate()` raised E_INVARG. Toast accepts any invalid id in 1..db_last_used_objid() (toaststunt origin/master src/objects.cc:469, bf_recreate). Current master: db/store/store_lifecycle.go:313-319 checks the id range first and only refuses a loaded, non-recycled object.

Evidence (run 2026-12-18 on this workstation, `go test ./vm -run 'FuzzSuspendedStackCheckpoint/<id>$' -count=1`):
- 44a23dba (the commit #1044/#1060/#1080 were reported on): all three FAIL with the exact errors in the issues.
- 44a23dba is the first parent of merge 8450fa82 (#1059): all three FAIL.
- 8450fa82 (#1059 merged; its only code change is db/store/store_lifecycle.go): all three PASS (verbose run shows PASS, not SKIP).
- Current master dcc15779 (this branch): all three PASS, verbose, not skipped.
- `moo-fuzz-source --generator suspended-stack --corpus` renders byte-identical programs for the three inputs at 44a23dba and at master, so master passes on the same programs that failed.
- The earlier reports (#988/#1003/#1023 on c03a0adf, befefbfe, 7bb9dd57) are all on commits without 8450fa82 (`git merge-base --is-ancestor` false).

## Decisions and why

- No Barn change: the defect no longer reproduces and the fixing commit is identified by a one-merge bisect with identical generated programs.
- The inputs go into the seed corpus as regressions; #1059 added only 00a35c17d651def2 (from #1045).

## Surprises

- #1060's symptom is E_VARNF "v" rather than E_INVARG; it flips with the same merge, so it is the same defect surfacing in a different frame.
- agent-notes/sol-open-issues-dec10.md:151 records these issues as blocked by an approval review; they were in fact already fixed on 2026-11-21.

## Next step

Lead pushes, opens the PR below, and the issues close on merge.

## PR draft

Title: Keep the six FuzzSuspendedStackCheckpoint reports as seed regressions

Body:
The nightly fuzz reports #988, #1003, #1023, #1044, #1060 and #1080 are three inputs, each reported twice, that all recreate() a slot recycled before a checkpoint. #1059 (db/store/store_lifecycle.go, recreate() of a slot loaded as recycled) fixed them: all three fail at 44a23dba and at the merge's first parent, and pass at the merge and on current master, where moo-fuzz-source renders byte-identical programs. This adds the three inputs to vm/testdata/fuzz/FuzzSuspendedStackCheckpoint; `go test ./vm -run FuzzSuspendedStackCheckpoint -v` passes them, not skipped.

Fixes #988
Fixes #1003
Fixes #1023
Fixes #1044
Fixes #1060
Fixes #1080

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires every input added under testdata/fuzz/ to fail on the base commit. These inputs pass on master, because master already fixed their bugs, so the check failed on PR #2368. They are removed from this branch: 00439063623c917d, 1bcff1c745b74509, 414b4e27753f030e. The evidence above (bisect results, replays at the reported commits) stands without them.
