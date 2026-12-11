<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify queue selection, terminal reporting and summary safety. | Evidence: run 48707670806 is completed/cancelled with the two known Jepsen summary jobs and three previously cancelled sibling jobs.
- [x] Implement and test the narrow transition with mocked API data. | Evidence: 14 focused tests passed, #2071's 10 tests passed against the candidate, and CLI help retained the same commands and options.

## Goal

Finish previously accepted stale-run cancellations that stall on orphaned read-only summaries.

GitHub documents a five-minute normal cancellation timeout and HTTP 202 for either cancellation endpoint. Force cancellation is intended for runs that do not respond to normal cancellation. Run 48707670806 was CI's Jepsen workflow: its two `always()` summaries only check dependency results. CI's conformance summary uploads evidence and is not eligible. Force cancellation will require an accepted normal request, a fresh stale selection, the same run attempt, and queued summary jobs as the only work left after the normal cancellation window.

The existing command waits once per sweep, and only if GitHub accepted normal cancellation of at least one run from the verified Barn workflows. The same sweep also included CI and Elle runs. The CI cross-engine and Elle aggregate jobs are read-only verdicts like the two Jepsen summaries, so their exact workflow paths and job names are eligible. The MOO conformance aggregation job has artifact duties and remains ineligible.

The follow-up fetches all jobs for the same attempt. It requires a cancelled sibling and excludes any run containing a nonterminal cleanup job, unknown job or running summary. Current heads, active merge groups, and other workflows retain their existing handling. Both HTTP 202 responses are labelled accepted. A terminal result is printed only if the REST run read confirms completion. No live cancellation was attempted.

#2071 is open and overlaps the cancellation routine and test imports. The dry merge reports only those two file conflicts. Land #2071 first, then keep this routine, whose normal output passes #2071's exact test, and retain both test classes with the combined imports. The ordinary non-Barn path does not add reads or wait time.

References: [GitHub workflow cancellation](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation) · [Force cancel an Actions run](https://docs.github.com/en/rest/actions/workflow-runs#force-cancel-a-workflow-run)

## PR draft

**Finish superseded cancellations blocked by queued read-only summaries**

After GitHub accepts a normal cancellation, check again after its cancellation window. Force cancellation only for a still-superseded Barn run on the same attempt whose only unfinished jobs are verified read-only summaries. Report an accepted request and a confirmed terminal outcome separately. The command retains its existing options. The focused queue tests and #2071's acceptance-reporting test passed with mocked API calls.
