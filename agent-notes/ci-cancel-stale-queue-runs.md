# ci: cancel stale merge-queue runs

## Goal
Every merge_group workflow run stops as soon as its queue entry is gone
(merged, ejected, dequeued), so no stale job holds a self-hosted runner.

## State
Research 11:40-11:44 local (stop was 11:55). Built
`.github/workflows/cancel-stale-queue-runs.yml`; actionlint v1.7.12 and
zizmor 1.32.0 `--offline` (default and `--persona auditor`) report nothing.
Read-only dry run of the sweep against MongooseMoo/barn: keeps live run
46296064456 (pr-1370 ref at 6753ecf1), and reads the stale run 46292613896
(e1aaf741) as stale and the deleted pr-1274 ref as deleted.

## Decisions and why
- One sweep, two triggers (`pull_request: dequeued`, `delete` of a
  `gh-readonly-queue/` branch). The sweep lists every unfinished merge_group
  run (statuses requested/waiting/pending/queued/in_progress) and cancels the
  ones whose ref is gone or points at another SHA (findings 3-5). It never
  uses the event payload to pick runs, so a dequeue also catches entries it
  invalidated once their refs are deleted, and a missed event is caught by the
  next sweep.
- Ref lookup via `git/matching-refs` with an exact-name filter: a missing ref
  is `[]`, while any API error fails the step instead of reading as "deleted".
- Plain `cancel`, not `force-cancel`, so `always()` evidence uploads still run.
- `pull_request`, not `pull_request_target`: matches claude-fix.yml and keeps
  zizmor clean. Dequeues of fork PRs or conflicted PRs do not run it; the
  `delete` trigger covers those.
- Merged entries: GitHub deletes the ref after merge, so any still-unfinished
  job of a merged entry's run is cancelled too (as the task asked). Those
  runs' checks also show on the master commit, which will then show cancelled
  jobs for anything non-required still running at merge time.
- Fail-fast (task item 3): no per-job step. A failed required check makes
  GitHub eject the entry, `dequeued` fires within ~3 s (finding 2), and the
  sweep cancels the rest of the run. A per-job `if: failure()` self-cancel
  would add a step and `actions: write` to ~20 self-hosted jobs in 4 files for
  the same effect; a needs-all final job cannot do it because it waits for all
  needed jobs to finish.

## Next step
Publish (caller). After merge, confirm on the next ejection that a `delete`
run appears for the queue ref (finding 5 is unverified until then) and that
the stale run's cancellation is logged in the job summary.

## Findings

1. `merge_group` as an Actions trigger supports only `checks_requested`; the
   webhook's `destroyed` action (reason merged / dequeued / invalidated) cannot
   start a workflow.
   https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#merge_group
   https://docs.github.com/en/webhooks/webhook-events-and-payloads#merge_group
2. `pull_request` `dequeued` ("A pull request was removed from the merge
   queue") is a supported Actions activity type. Verified it fires promptly in
   this repo: claude-fix run 46293674582 (#1370) created 18:10:11Z, 3 s after
   the entry left at 18:10:08Z; run 46295752151 (#1369) 18:31:50Z vs 18:31:47Z.
   Caveat from the same docs page: `pull_request` workflows do not run when the
   PR has a merge conflict, and fork PRs get a read-only token.
   https://docs.github.com/en/webhooks/webhook-events-and-payloads#pull_request
3. `dequeued` fires only for the removed PR, not for later entries the removal
   invalidates. Evidence: #1365 left at 09:33:29Z (claude-fix run 46247994251);
   #1369's entry built on it (`pr-1369-81637487...`, CI run 46246539278) was
   invalidated then, got no dequeued run, and kept running until 09:51:16Z.
4. A dequeued-then-requeued PR on the same base reuses the SAME ref name with a
   NEW SHA: `gh-readonly-queue/master/pr-1370-8d6df098...` was e1aaf741 (CI run
   46292613896, failed) and is now 6753ecf1 (CI run 46296064456, in progress).
   Matching on the branch name alone would cancel the live entry; staleness must
   be "run head_sha != current SHA of its ref (or ref gone)".
5. GitHub deletes queue refs: the repo Events API shows `DeleteEvent`s for
   `gh-readonly-queue/master/pr-*` refs by `github-merge-queue[bot]` (e.g.
   pr-1274 at 2026-11-28T18:04:05Z, pr-1286 at 18:48:34Z). The `delete` Actions
   trigger runs only from the default-branch workflow file, has no branch
   filter, and GITHUB_REF is the default branch.
   https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#delete
   Not verified here: that a `delete` by github-merge-queue[bot] starts a
   workflow (needs the file on master). Public repos rely on it (step 6).
6. Cancel API: `POST /repos/{o}/{r}/actions/runs/{id}/cancel`; `force-cancel`
   additionally bypasses `always()`. The merge_group workflows' `always()`
   steps are evidence uploads (ci.yml:97, jepsen.yml:154/165, ...), short, so
   plain `cancel` is right: evidence is kept and the runner is freed quickly.
   List filter `status` accepts one value from queued/in_progress/requested/
   waiting/pending/...
   https://docs.github.com/en/rest/actions/workflow-runs#cancel-a-workflow-run
   https://docs.github.com/en/rest/actions/workflow-runs#force-cancel-a-workflow-run
   https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository
