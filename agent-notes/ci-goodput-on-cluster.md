# Goodput on the server cluster

## Goal

Q, 2026-12-25: "We have an entire server cluster with seven massive servers. We can use for CI." Q then chose "Move to cluster": change the workflow, put the sound catalog in the cluster's snapshot folder, start a new baseline there, and open a pull request.

Plan: "We have an entire server cluster with seven massive servers. We can use for CI. Come on, don't be silly."

- [ ] Route `measure` and `repin` to the runner label `barn-goodput`: `actionlint .github/workflows/goodput-series.yml`. Done when it is clean.
- [ ] Wait for the load to fall before each run: `bash scripts/goodput_harness.sh idle`. Done when a five-run series on node7 is not cut short by its own load.
- [ ] Copy the pinned sound catalog to the cluster: `python -m unittest discover -s scripts -p test_distribute_fixture.py`. Done when the tests pass and `python scripts/distribute_fixture.py check` reports it present.
- [ ] Time one run on node7: `gh run view` on the pull request's Goodput run. Done when five runs fit in the job's time limit.
- [ ] Open the pull request: `gh pr create --repo MongooseMoo/barn`. Done when its Goodput run passes on `cluster-goodput-1`.

## Decisions and why

- New baseline: none needed in code. `goodput_series.py check` compares only points on the newest snapshot, and `mongoose.db.new.2026-12-24T0412` has no point yet, because every run on it failed (PR 2602). If this PC records a point before this merges, the two machines would mix; check that at the merge.
- The session "iDRAC password reset" owns the cluster's runner files. It gives node7 (16 threads) to one runner, `cluster-goodput-1`, with the dump folder mounted at the pin path.
- Pull requests get their own concurrency group. In the shared one, all six Goodput runs of PR 2515 were cancelled, so its slower world was never measured. One runner takes one job at a time, so runs still cannot overlap.
- `alarm-investigate.yml` stays on the workstation: it compares two commits with each other on one machine, and it also handles the conformance alarm.

## State

- The edits are made. `actionlint` is clean. On Linux the `test_distribute_fixture`, `test_goodput_series` and `test_goodput_admission` tests pass. Run on Windows, other script tests fail because they need Linux; those rerun on Linux pass, except one `test_bench_players` test that needs the `lambdamoo_db` package.
- `distribute_fixture.py check` reports both pinned files on the cluster.
- PR 2602 (the repair fix) is still in the merge queue. Without it every Goodput run on master fails.

## Next step

Open the pull request when `cluster-goodput-1` is online, then time a run on node7.
