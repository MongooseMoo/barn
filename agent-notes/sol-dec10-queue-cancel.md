<!-- codex-stop: 01a26278-3261-7631-a6f3-f488d50d3670 -->
- [x] Correct cancellation acceptance reporting while preserving CLI and scope. | Evidence: output identifies accepted requests per run and in the total.
- [x] Verify the reporting and help without live writes. | Evidence: `Ran 10 tests in 0.001s`, `OK`, and `CLI help matches baseline`.
- [x] Commit and draft the pull request. | Evidence: local commit titled `Report merge queue cancellation request acceptance`; draft below.

## Goal

Report GitHub's acceptance of a workflow cancellation request accurately.

## State

Independent worktree from origin/master. GitHub documents the cancellation endpoint's successful response as HTTP 202 Accepted. The reported workflow run remained queued after the cancellation request, with some jobs cancelled and two aggregation jobs queued.

## Decisions and why

Update the command's per-run and aggregate reporting using the existing request result. The new mocked regression checks both endpoint arguments and result lines. GitHub's [cancellation endpoint](https://docs.github.com/en/rest/actions/workflow-runs#cancel-a-workflow-run) distinguishes acceptance from an HTTP 409 failure.

## Surprises

The regression reproduced both misleading output lines, `cancelled` on the accepted request and `1 of 2 superseded queued run(s) cancelled` in the total. The fixture uses one accepted request and one HTTP 409, with no real GitHub invocation.

## Next step

Coordinator publication.

## Pull request draft

Report merge queue cancellation request acceptance

Report when GitHub accepts a workflow cancellation request and count those requests in the summary. The command continues to select the same superseded queued runs and report request failures with their original error.

The mocked acceptance and HTTP 409 regression passed with the existing queue tests. The CLI help matched the baseline.
