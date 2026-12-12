# fix/cross-engine-known-981

## Goal

ToastCrossEngineCheckpoint (scripts/fuzz_cross_engine.py) exits 1 only on
real divergences: plan Q4 parts 3 and 4 (toast-self direction, excused
toast-first and barn-first #981 failures in their own report sections) and
Q's label design (the class carries the failing engine's normalised error).

## State

- scripts/cross-engine-session.sh: direction `toast-self` (Toast as
  --server-command, no restart command, Toast's oracle manifest as target).
- scripts/fuzz_cross_engine.py:
  - per chunk, the programs whose toast-first test failed run again as
    toast-self; a toast-self test that failed before any step (the test after
    one that panicked Toast, "Managed server exited unexpectedly") is run again
    in a further session until a round settles nothing more.
  - classify(): toast-first failure -> `oracle-fails` when toast-self failed
    too at step 5 (restart) or later and no later than Barn's failing step;
    barn-first boot failure -> `converted` when its converted copy passed and
    every task the chunk's conversions left out was left out for
    ErrToastLosesObjectContinuation (#981). Everything else that failed stays
    `divergence`. Exit 1 only for divergence.
  - report.md: `## oracle fails (N)` and `## converted (N)` sections (both
    engines' failure lines), no signature lines; fuzz_report.py reads only
    `## divergence`.
  - failure class gains engine_error(): Barn's `msg="Barn failed"` line or
    the first Toast `***` / Barn ERROR line after the last LOADING line, numbers
    replaced by N, cut at errors.Join's first `\n`. This re-keys the existing
    cross-engine boot-failure signatures once (#1099, #1139).
  - generated tests get a cleanup step (kill the test's tasks, delete
    #0.cross_engine and #0.suspended_stack): toast-self keeps one server and
    database across a session's tests (moo-conformance-tests runner.py
    400-430), and without it every toast-self test after the first failed at
    install with E_INVARG (rerun 1).
- Tests: scripts/test_fuzz_cross_engine.py, fixtures under
  scripts/fixtures/fuzz/cross-engine/: run48941805156-* (three programs'
  test cases copied from the nightly artifact, chunk 11's conversion log,
  and Toast-on-Toast sessions of the same programs), rerun-fixed-* (this
  branch's lane with Barn from fix/boot-drops-object-continuation).
- Rerun (WSL, stock Toast build-release sha256 61dd1799..., Barn
  fix/boot-drops-object-continuation linux build sha256 6704dde4..., suite
  checkpoint-object-continuation-drop) on the three retained inputs
  00d2db2d306fcbb8, 017b6d3977ff463f, 01af6e9f5df9c8da: outcome success,
  {"converted": 3, "match": 3, "oracle-fails": 3}, exit 0. With that Barn,
  toast-first no longer fails at the restart: Barn boots, drops the task, and
  B's result differs (step 7); Toast on its own checkpoint fails at step 6
  (recycle panic) or 7.

## Decisions and why

- toast-self steps 1-4 run on Toast in toast-first too, so a toast-self
  failure there says nothing about Toast's checkpoint; only step 5 or later
  excuses.
- With Barn before fix/boot-drops-object-continuation, toast-first fails at
  the restart (step 5) while Toast boots its own checkpoint, so those rows
  stay divergences: Barn's boot refusal is one.

## Surprises

- The plan's toast-self check ran single programs; in a multi-program session
  the harness shares one Toast database, and a Toast panic fails the next
  test's setup.

## Next step

Lead pushes; needs fix/boot-drops-object-continuation merged for the nightly
to reach exit 0 on #981 programs. Timing of toast-self in the 20-minute
budget: UNVERIFIED on CI.
