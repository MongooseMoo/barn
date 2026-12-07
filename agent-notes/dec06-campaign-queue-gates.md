<!-- codex-stop: 01a24dd8-274f-7c72-bad7-d345dad16558 -->
- [x] Route merge-group gate jobs to the existing merge runners | Evidence: four workflow diffs contain exactly 12 runner selection replacements.
- [x] Verify job routing and draft the PR | Evidence: actionlint exit 0, offline zizmor before/after diagnostics match, and PR draft below.

## Goal

Reduce runner wait for short merge-group gate jobs using the existing merge runner pool.

## State

The Actions API confirms that the #1978 merge group's Jepsen durability aggregate started at 00:24:48 UTC on `ubuntu-latest`, 4m27s after its last dependency completed at 00:20:21 UTC. It finished at 00:24:51 UTC. The CI cross-engine aggregate started at 00:22:46 UTC on `ubuntu-latest`, 4m20s after its last dependency completed at 00:18:26 UTC. It finished at 00:22:48 UTC.

## Decisions and why

Select `MERGE_QUEUE_RUNNER_LABELS` first for these jobs only on `merge_group`. Keep the established gate runner fallback for every other event and for repositories without the merge queue variable. PR #1370 switched gates to hosted runners when PR work saturated the shared pool. The current merge-group compute jobs already use the reserved `barn-merge` pool.

## Verification

`actionlint` exited 0 for the four changed workflows. Offline zizmor 1.33.1 reported `base=12, change=12, findings=13/13, same_diagnostics=True`. The 13 existing advisories concern the syntax of local action references. The workflow diff changes only the 12 `runs-on` expressions.

## PR draft

**Route short merge-queue checks to merge runners**

During the #1978 merge group, two short checks waited several minutes for `ubuntu-latest` after their dependencies finished:

- [Checkpoint durability campaign](https://github.com/MongooseMoo/barn/actions/runs/47720663788) waited 4m27s and ran for 3s.
- [Cross-engine checkpoint restart](https://github.com/MongooseMoo/barn/actions/runs/47720664060) waited 4m20s and ran for 2s.

Use the existing `MERGE_QUEUE_RUNNER_LABELS` for the tested-tree lookups, pass records, and aggregate jobs on `merge_group`. The existing `GATE_RUNNER_LABELS` and `ubuntu-latest` fallback still apply for other events and when the merge queue variable is unset.

Actionlint passed for the four changed workflows. The offline security audit produced the same diagnostics before and after the routing change.

## Next step

The campaign lead publishes the commit and owns queue entry. Verify Actions runner labels on the PR and merge-group events.
