# Supersede checkpoint PR runs

## Goal

Release workstation slots when a new commit supersedes a pull request's checkpoint run.

## State

PR #1608 had two obsolete runs consuming workstation slots alongside the current revision. A later backlog snapshot showed dozens of older PR revisions with queued checkpoint work.

`actionlint` v1.7.12 and `git diff --check` passed. Baseline and changed workflow each reported the same two low `self-repository` findings under `zizmor` v1.32.0 offline, with zero medium or high findings. These checks validate the configuration locally. GitHub-side cancellation remains to be observed after rollout.

The scoped workflow and this branch note are committed. The PR draft is ready for the campaign coordinator.

## Decisions and why

Use workflow-native concurrency keyed by pull request number. Push, merge group and manual dispatch each get their own workflow-run group. The existing stale merge-queue sweeper operates on a separate event lifecycle.

## Surprises

The queued run's nested pull request head can reflect a newer revision. The run's top-level head SHA is the evidence for what it actually tested.

## Next step

The campaign coordinator owns publication. The PR draft is in `G:/barn-sol-campaign/evidence/supersede-checkpoint-pr-runs-pr-body.md`.
