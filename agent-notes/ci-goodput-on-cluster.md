# Goodput on the server cluster

## Goal

Q, 2026-12-25: "We have an entire server cluster with seven massive servers. We can use for CI." Q then chose "Move to cluster": change the workflow, put the sound catalog in the cluster's snapshot folder, start a new baseline there, and open a pull request.

Plan: "We have an entire server cluster with seven massive servers. We can use for CI. Come on, don't be silly."

- [x] Route `measure` and `repin` to the runner label `barn-goodput`: `actionlint .github/workflows/goodput-series.yml`. Done when it is clean. | Evidence: exit 0, no output.
- [x] Copy the pinned sound catalog to the cluster: `python -m unittest discover -s scripts -p test_distribute_fixture.py`. Done when the tests pass and `python scripts/distribute_fixture.py check` reports it present. | Evidence: 10 tests OK on Linux; check says "on every host".
- [x] Open the pull request: `gh pr create --repo MongooseMoo/barn`. Done when it is open. | Evidence: PR 2611.
- [ ] Wait for the load to fall before each run: `bash scripts/goodput_harness.sh idle`. Done when a five-run series on node7 is not cut short by its own load.
- [ ] Time one run on node7: `gh run view` on the pull request's Goodput run. Done when five runs fit in the job's time limit and the run passes on `cluster-goodput-1`.

## Decisions and why

- New baseline: each point now names its runner, and the alarm compares only points from the same fixture and runner. Needed because PR 2602 merged first, so this PC can record points on the current snapshot before the move merges.
- The session "iDRAC password reset" owns the cluster's runner files. It gives node7 (16 threads) to one runner, `cluster-goodput-1`, with the dump folder mounted at the pin path.
- Pull requests get their own concurrency group. In the shared one, all six Goodput runs of PR 2515 were cancelled, so its slower world was never measured. One runner takes one job at a time, so runs still cannot overlap.
- The merge-queue check is gone (`goodput_admission.py`, the `admission` job and its uses). It existed because Goodput used a workstation runner that merge jobs also needed (`sol-goodput-admission.md`). Node7 takes no merge jobs, so the check only discarded measurements: PR 2611's first run on node7 stopped at it, measured nothing and showed green. The load check stays, and a run that cannot measure now fails.
- `alarm-investigate.yml` stays on the workstation: it compares two commits with each other on one machine, and it also handles the conformance alarm.

## State

- The edits are made. `actionlint` is clean. On Linux the `test_distribute_fixture`, `test_goodput_series` and `test_goodput_admission` tests pass. Run on Windows, other script tests fail because they need Linux; those rerun on Linux pass, except one `test_bench_players` test that needs the `lambdamoo_db` package.
- `distribute_fixture.py check` reports both pinned files on the cluster.
- PR 2602 (the repair fix) merged 2026-12-25 22:37 UTC.

- First full series on node7 (run 51874368641): samples took 251 to 329 s, so five take about 24 of the 90 minutes. Samples 1 to 4 passed; sample 5 failed on a starved command, which is Barn's scheduler (PR 2621), not the runner.
- Samples 2 to 5 started at a load of about 7 left by the sample before. The limit is now 2 instead of 8. A load of 7 falls below 2 in about 75 seconds.

- PR 2621 (scheduler) merged 2026-12-26 03:19 UTC. PR 2624 (Goodput's placement step) is in the merge queue.

## Next step

When PR 2624 is merged, push this branch, so that its Goodput run on `cluster-goodput-1` includes both fixes. Tell the session "iDRAC password reset" when the run starts. Merge when it passes.
