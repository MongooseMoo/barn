# Keep the merge queue's database comparison on runners that hold the database

## Goal
Let the server cluster's CI runners (`cluster-ci-1` to `-7`) take merge-queue jobs. They passed the Elle suite, their Jepsen jobs and all 45 unit-test packages on 2026-12-23, but do not hold the pinned Mongoose fixture, which has real players' data. Only "Toast loads Barn's Mongoose checkpoint and sees the same world" needs it.

Plan:
- [x] Select that job's merge-queue runners with `MERGE_CHECKPOINT_RUNNER_LABELS`, else `MERGE_QUEUE_RUNNER_LABELS`: `actionlint .github/workflows/toast-reads-mongoose-checkpoint.yml`. Done when actionlint reports nothing. Evidence: no findings.
- [ ] Merge the pull request: `gh pr merge --repo MongooseMoo/barn`. Done when GitHub shows it merged.
- [ ] Label the runners that hold the fixture: `gh api orgs/MongooseMoo/actions/runners/ID/labels -f labels[]=mongoose-fixture`. Done when all of today's `barn-merge` runners carry it.
- [ ] Set the variable: `gh variable set MERGE_CHECKPOINT_RUNNER_LABELS`. Done when it reads `["self-hosted","Linux","X64","barn-merge","mongoose-fixture"]`.
- [ ] Give `cluster-ci-*` the `barn-merge` label: `gh api orgs/MongooseMoo/actions/runners/ID/labels -f labels[]=barn-merge`. Done when a merge-queue job passes on one of them.

The order matters: `barn-merge` goes on the cluster only after the variable is set.
