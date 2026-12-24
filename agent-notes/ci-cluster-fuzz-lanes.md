# Fuzz every target at once on Q's server cluster

## Goal
Q (2026-12-23): "set up fuzzer runners and ci runners for Barn in there", "ensure you pr the work into barn and merge it. show it working and fuzzing actually distrubed across the cluster."

Plan:
- [x] Accept any number of parallel targets and take the worker count from the runner: `python -m unittest scripts.test_fuzz_compute scripts.test_fuzz_report`. Done when both files pass. Evidence: 38 tests OK in test_fuzz_compute (Windows, Node) and 38 tests OK in test_fuzz_report (Debian).
- [ ] Open the pull request: `gh pr create --repo MongooseMoo/barn`. Done when its checks are green.
- [ ] Merge it through the merge queue: `gh pr merge --repo MongooseMoo/barn`. Done when GitHub shows it merged.
- [ ] Raise the limit: `gh variable set FUZZ_MAX_PARALLEL --body 19`. Done when `gh variable list` shows 19.
- [ ] Run a cycle: `gh run view --json jobs`. Done when its targets run at the same time on different servers.
- [ ] Prove the CI runners: `gh workflow run elle.yml`. Done when a CI job passes on a `cluster-ci` runner.

## State
- `scripts/fuzz_compute.cjs` accepts `FUZZ_MAX_PARALLEL` from 1 to 256 (it was 1, 2 or 4).
- `fuzz.yml` takes the Go fuzz workers per target from the runner's `BARN_FUZZ_WORKERS`, 4 when unset, so the Mongoose guest is unchanged.
- The cluster is seven servers under Slurm. Each runner is a Slurm job in an Ubuntu container: `cluster-fuzz-1` to `-20` in group `barn-bug-discovery` with label `barn-fuzz`, ten threads each; `cluster-ci-1` to `-5` in the CI group. Its scripts live in Q's server-cluster repository, not here.
