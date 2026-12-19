Plan: "resolve the open nightly fuzz issues #2208, #1139, #1099 on MongooseMoo/barn before Barn's v1.0.0 release" (lead's brief, brief-fuzz-cross-engine-checkpoint.md)

- [x] Read each issue, its run and earlier work: `gh issue view <n> --comments`, `gh run download`. Done when each issue's program, run and the PRs that touched it are named | Evidence: State, "Grouped by cause"
- [x] Reproduce the three inputs on master: `python3 scripts/fuzz_cross_engine.py ... $R/corpus`. Done when each one's result on master is recorded | Evidence: rc=0, {"converted": 3, "match": 3, "oracle-fails": 3}
- [x] Add the inputs to the seed corpus and run them: `go test ./vm -run '^FuzzSuspendedStackCheckpoint$/...' -count=1`. Done when they run on master | Evidence: 2 PASS, 1 SKIP (existing queued-fork rule)
- [x] Commit the note and seeds: `git commit` with named paths. Done when `git status --short` shows them clean | Evidence: commit "Keep the cross-engine checkpoint inputs of #2208, #1139 and #1099 as seeds"; git status --short empty

# Release: fuzz cross-engine checkpoint (#2208, #1139, #1099)

## Goal

Resolve nightly fuzz issues #2208, #1139, #1099 (target ./scripts/ToastCrossEngineCheckpoint,
`scripts/fuzz_cross_engine.py`) before v1.0.0: reproduce each named input on current master,
fix Barn or the harness if still broken, otherwise name the fixing change, and add each input
to the seed corpus.

## State

Done. None of the three reproduces on master dcc15779. No Barn source or harness change was
needed; the three inputs are added to `vm/testdata/fuzz/FuzzSuspendedStackCheckpoint/`.

### Grouped by cause

1. **#2208: harness gap, fixed by PR #2251** (3e6519cb "Rerun toast-self programs the harness
   skipped after a Toast crash", merged 2026-12-14 22:31Z).
   - Its run 49081377160 (master db131bee) report: outcome inconclusive,
     `{converted 249, divergence 152, match 1001, missing 152, oracle-fails 97}`.
   - The issue's program generated_0124ae0c6089c911 had toast-first kind=divergence and toast-self
     kind=missing ("0 harness results"). Every one of the 152 divergences had a missing toast-self
     row, so `classify()` could not excuse it.
   - Cause (PR #2251): after a managed lifecycle failure the harness runs none of the session's
     later tests, and `toast_self_retry` reran only failures that named no step.
2. **#1139 (Toast writes, Barn does not boot) and #1099 (Barn writes, Toast DB_LOAD): Toast's #981
   limitation. The lane now classifies these and Barn boots.**
   - PR #2186 (f6cb37a6, merged 2026-12-13 02:07Z): Barn boots a Toast checkpoint and drops only
     the create/recreate/recycle continuation task (`engine/task_load.go`).
   - PR #2191 (92206815, merged 2026-12-13 02:18Z): a toast-first failure goes under
     `## oracle fails` when Toast fails its own checkpoint. A barn-first boot failure goes under
     `## converted` when the `offline-checkpoint --toast-loadable` copy boots and every omitted
     task was omitted for #981 (built on PR #1087).
   - Both issues were last reported by run 49037705340 (71bb91b8), which has neither PR.
3. **CI since then.** Every ToastCrossEngineCheckpoint job from run 49412168623 (b35963f5, the
   first master with #2251) through run 50258226148 (099b0eb0) concluded success. Run 50258226148
   reported outcome success, `{converted 225, match 825, oracle-fails 225}`, problems [].

### Reproduction on current master

- Inputs were rebuilt as Go corpus files from the runs' `results.json` choices. Each file's
  sha256 equals the issue's failing-input name:
  - 5866bd3e… (#2208)
  - a98004ea… (#1139)
  - 00c592ac… (#1099)
- Run in WSL Debian:
  - Barn: clone at dcc15779, linux build sha256 5aadea9e….
  - Suite: pinned 0698b8f5 with submodules.
  - Toast: stock `/root/src/toaststunt/build-release/moo`, sha256 61dd1799….
  - Command: `python3 scripts/fuzz_cross_engine.py --barn bin/barn --toast …/build-release/moo
    --suite $R/suite --out $R/out $R/corpus`.
  - Result: rc=0, outcome success, `programs: 3; results: {"converted": 3, "match": 3,
    "oracle-fails": 3}`, problems [].
  - Converted copies: 4 conversions, 3 tasks omitted, one each for call_function, recreate and
    recycle, all with the #981 reason.
  - Toast on its own checkpoint (toast-self):
    - 00c592ac (#1099): `*** Shutting down: server panic ***`.
    - a98004ea (#1139) and 5866bd3e (#2208): step 7 compare differs, like Barn.
- `go test ./vm -run '^FuzzSuspendedStackCheckpoint$/^(<3 names>)$' -count=1 -v` (Windows):
  - 00c592ac and a98004ea: PASS.
  - 5866bd3e: SKIP, by the target's existing rule for a restored queued fork whose line numbers
    Toast's format renumbers (suspended_stack_test.go:78).
- `python3 -m unittest discover -s scripts -p test_fuzz_cross_engine.py`: 22 tests OK.
- `go test ./engine -run '^TestToastSuspendedObjectBuiltin' -count=1`: ok.

## Decisions and why

- No Barn change. Toast itself fails every one of these programs on its own checkpoint, so Toast
  gives no behaviour to match. The remaining work is Toast's (#981: `bf_create`/`bf_recycle`
  keep a `Var` but `*_write`/`*_read` persist only an `Objid`, ToastStunt `src/objects.cc`).
  That is outside this repository.
- No conformance test: nothing new about Toast behaviour was found.
- Seeds are added to the Go fuzz seed corpus that `FuzzSuspendedStackCheckpoint` reads. The
  cross-engine lane reads the retained corpus that CI generates, not this directory.

## Surprises

- The worktree's `.git` file holds a Windows path, so WSL cannot clone the worktree; I cloned
  the main checkout and checked out the same commit instead.

## Next step

Lead: open the PR below. #981 (Toast patch) stays open.

## PR draft

Title: Keep the cross-engine checkpoint fuzz inputs of #2208, #1139 and #1099 as seeds

Body:
Adds the three failing inputs of the ToastCrossEngineCheckpoint reports to
`vm/testdata/fuzz/FuzzSuspendedStackCheckpoint/`, and the task note.

None reproduces on master:
- #2208: the toast-self session had no result for the program, so the lane could not excuse the
  toast-first failure. Fixed by #2251.
- #1139: Barn refused to boot a Toast checkpoint holding a recreate continuation. Fixed by #2186
  (Barn drops only that task). #2191 then classifies the result as oracle-fails, because stock
  Toast fails the same program on its own checkpoint.
- #1099: Toast could not load Barn's checkpoint. #2191 classifies it as converted: the
  Toast-loadable copy boots and omits only #981 tasks.

Checked:
- `scripts/fuzz_cross_engine.py` on the three inputs (WSL, stock Toast 61dd1799…, pinned suite):
  rc 0, `{"converted": 3, "match": 3, "oracle-fails": 3}`.
- `go test ./vm -run FuzzSuspendedStackCheckpoint/<inputs>`: 2 pass, 1 skipped by the target's
  existing rule for queued-fork line numbers.
- `test_fuzz_cross_engine.py`: 22 tests OK.
- Every nightly ToastCrossEngineCheckpoint job since run 49412168623 succeeded.

Toast's own limitation stays tracked in #981.

Fixes #2208
Fixes #1139
Fixes #1099

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires every input added under testdata/fuzz/ to fail on the base commit. These inputs pass on master, because master already fixed their bugs, so the check failed on PR #2369. They are removed from this branch: 00c592acc9af08d0d7cc7f3883c1b9b28a682dac7fc3fdf4953022ae0f703d0d, 5866bd3eb0619432f09a6895234f64bbadc273802ca39cee7d3743305c91814c, a98004ea59d7b758b5eb5256ae0d93506fee058432f8289bd30db862f11975bb. The evidence above (bisect results, replays at the reported commits) stands without them.
