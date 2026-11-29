# ci/split-ci-jobs

## Goal
Cut `.github/workflows/ci.yml` wall-clock so every job finishes in about 6 minutes or less, without dropping any test:
cross-engine checkpoint restart as a 4-entry matrix, managed conformance sharded by test-file path.

## State
Implemented on branch ci/split-ci-jobs, not pushed (the orchestrator publishes).
- ci.yml: `conformance-shard` matrix (3 shards, "MOO conformance shard K/3"), summary job
  `conformance` ("MOO conformance suite": merges shard JUnit into conformance-results.xml,
  uploads artifact `conformance-results`, collect-only partition check, fails unless every shard
  passed); `cross-engine-session` 4-entry matrix plus summary job `cross-engine` ("Cross-engine
  checkpoint restart"). `record` still needs `conformance` and `cross-engine`, now the summaries.
- scripts/conformance_shards.py (select / merge / check) with scripts/test_conformance_shards.py.
- scripts/cross-engine-checkpoint.sh `--session`, tested by scripts/test_cross_engine_checkpoint.py.
- scripts/conformance_suite_alarm.py sums the shards' "Run conformance suite" steps.

13. Selector proved in WSL on a clean Linux clone of the branch (suite main), barn built there and
   Toast built by scripts/build-toast-oracle.sh: `--session barn-first-suite` ran only that
   session, "83 passed, 11 skipped, 14563 deselected in 257.03s", rc 0, 263 s; `--session
   nonsense` printed the usage and exited 2.

## Surprises
- From Git Bash, `wsl -e bash /mnt/c/...` has its path rewritten by MSYS to
  `C:/Users/Q/scoop/apps/git/.../mnt/c/...`; prefix `MSYS_NO_PATHCONV=1`.

## Next step
Push, open the PR, and check on the first run: shard step times (target under 4 min), the
"Check the shards ran the whole suite" step output, and the session job times.

## Findings

1. Suite CLI (moo-conformance-tests origin/main `src/moo_conformance/cli.py`): a positional
   argument containing a `_tests` path component becomes `--moo-suite-path=<rest>`; the plugin
   (`plugin.py` discover_yaml_tests) accepts files or directories and repeats. So a shard is
   a list of `_tests/<dir-or-file>` positional selectors passed to
   `scripts/run-packaged-conformance.sh` (it forwards `"$@"`).
2. Admission: `test_capability_admission` is a plain test in `test_conformance.py`, not a YAML
   case; path selection only filters `test_yaml_conformance` parametrization, and `-m
   "admission or conformance"` keeps admission in every session. Without it, packaged items
   raise UsageError (plugin.py pytest_collection_modifyitems), so a shard missing admission
   fails loudly rather than silently.
3. Cross-file capability dependency: `_tests/capabilities/queued_tasks.yaml` provides
   `queued_tasks`; `_tests/fork/fork_observation.yaml` and `_tests/fork/fork_timing.yaml`
   assume it. The capability manager is per session, so `capabilities/` and `fork/` must be in
   the same shard. `sqlite` is provided and assumed within `builtins/sqlite.yaml` only.
   A consumer whose provider is absent is skipped with "assumes 'X' which has no provider"
   (capabilities.py can_run), and `_reject_unexpected_runtime_skip` accepts that reason as
   declared, so a split provider/consumer pair is a silent skip, not a failure, and a count check
   would not see it (skips are testcases). The shard rule therefore groups files that share a
   capability name.
4. Timing (junit of run 46246107264, 14,561 testcases, sum of case times 498.6 s, suite 515.9 s):
   server 318.9 s (403 cases, 98 files), audit 99.7 s, builtins 57.2 s (10,370 cases), language
   7.9 s, fork 4.9 s, everything else under 3 s. server/ alone exceeds 4 minutes, so shards split
   individual files, not top-level directories.
5. Non-YAML tests: `test_task_cpu_seconds.py` holds two `@pytest.mark.conformance` tests
   (3.6 s together) that path selection does not filter (selection only drives the YAML
   parametrization), and `test_capability_admission` runs in every session. Without handling,
   the two CPU-seconds tests would run in every shard.
6. Shard rule (scripts/conformance_shards.py): units = YAML files joined by shared capability
   names (today one multi-file unit: capabilities/queued_tasks.yaml + fork/*.yaml); each top-level
   directory's units dealt in path order from shard 1. Shards 2..N get
   `-k "not test_task_cpu_seconds"` (every package `test_*.py` module except test_conformance).
   Simulated on run 46246107264's case times with suite main (704 files): N=3 gives
   198.1 / 166.9 / 133.6 s of case time (global round robin gave 205/129/161; snake, sha1, md5
   and a keyword-weight greedy were worse at 222/219/247/232). N=3 kept because go + 3 shards +
   4 cross-engine sessions = 8 jobs = the 8 WSL runners. The 423 repeat and local regressions
   go in shard 3, the lightest.
7. Collect-only of the full selection needs no server: `moo-conformance -m "admission or
   conformance" --strict-markers --collect-only -q` printed 14,657 node IDs in 18.9 s locally.
   pytest JUnit classname = node ID module path with `/` -> `.` and `.py` dropped (checked
   against the artifact: `moo-conformance-tests.src.moo_conformance.test_conformance`).
8. Alarm time: the sum of the shards' "Run conformance suite" steps. Reason: it measures the same
   work the single step measured, so the week-over-week comparison stays continuous across the
   split and does not move when the shard rule moves a slow file; the longest shard would drop
   to about a third at the split and raise a false alarm, then move with every rebalance. Runs
   from before the split (one "MOO conformance suite" job with that step) are still read.
9. Real-suite partition check (local, suite main, Windows): `conformance_shards.py select` for
   shards 1-3 then `--collect-only -q` with those arguments collected 5,877 / 2,920 (2
   deselected) / 5,862 (2 deselected) = 14,659 = 14,657 full collection + 2 repeated admission;
   `check()` on those IDs reported 0 problems, and with one test removed it named the dropped
   test.
10. scripts/test_cross_engine_checkpoint.py runs the script with a stub session script. It passes
   in WSL (Linux, as CI). On Windows, Python's subprocess "bash" resolves to System32's WSL bash,
   which cannot see C:/ paths, so the test is Linux-only in practice, like the CI step that runs it.
11. The full-selection collection in the summary job uses `scripts/run-packaged-conformance.sh`
   itself with `--collect-only` and later `--junitxml`/`--admission-evidence-output` overrides
   (pytest options: last wins), so its options are exactly the shards' minus the selectors.
   Locally: rc 0, `14657 tests collected`, nothing written to conformance-results.xml or
   conformance-admission.json; no server is started and bin/barn need not exist.
12. Run 46246107264 step timings: cross-engine job setup before the session step took 58 s
   (Build barn 13 s, Build Toast oracle 38 s). Each session job is therefore about 60 s + its
   session: 310 s for the suite sessions, 385 s for the local ones (about 6.4 min, the longest
   job after the split). Conformance job setup 20 s before its suite step.
