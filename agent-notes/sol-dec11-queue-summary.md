<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify queue selection, terminal reporting and summary safety. | Evidence: run 48707670806 is completed/cancelled with the two known Jepsen summary jobs and three previously cancelled sibling jobs.
- [x] Implement and test the narrow transition with mocked API data. | Evidence: 14 focused tests passed, #2071's 10 tests passed against the candidate, and CLI help retained the same commands and options.
- [x] Integrate the landed normal cancellation reporting and retain both test suites. | Evidence: `Ran 15 tests`, `OK`, and help lists `{status,cancel-superseded}` with the original options.

## Goal

Finish previously accepted stale-run cancellations that stall on orphaned read-only summaries.

GitHub documents a five-minute normal cancellation timeout and HTTP 202 for either cancellation endpoint. Force cancellation is intended for runs that do not respond to normal cancellation. Run 48707670806 was CI's Jepsen workflow: its two `always()` summaries only check dependency results. CI's conformance summary uploads evidence and is not eligible. Force cancellation will require an accepted normal request, a fresh stale selection, the same run attempt, and queued summary jobs as the only work left after the normal cancellation window.

The existing command waits once per sweep, and only if GitHub accepted normal cancellation of at least one run from the verified Barn workflows. The same sweep also included CI and Elle runs. The CI cross-engine and Elle aggregate jobs are read-only verdicts like the two Jepsen summaries, so their exact workflow paths and job names are eligible. The MOO conformance aggregation job has artifact duties and remains ineligible.

The follow-up fetches all jobs for the same attempt. It requires a cancelled sibling and excludes any run containing a nonterminal cleanup job, unknown job or running summary. Current heads, active merge groups, and other workflows retain their existing handling. Both HTTP 202 responses are labelled accepted. A terminal result is printed only if the REST run read confirms completion. No live cancellation was attempted.

#2071 landed and overlapped the cancellation routine and test imports. The integration keeps its normal request output and exact test alongside the five-minute revalidation tests. The ordinary non-Barn path does not add reads or wait time.

References: [GitHub workflow cancellation](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation) · [Force cancel an Actions run](https://docs.github.com/en/rest/actions/workflow-runs#force-cancel-a-workflow-run)

## Artifact follow-up

Of seven terminal attempt-1 runs, four had no conformance artifacts (48755403608, 48752108334, 48752086855, 48755924909). Run 48744984874 published a partial aggregate from two shards with 8,556 case records and 31 skips. Two other runs had all four shard artifact names but no aggregate. For 48747968758, shard 3's upload lacked JUnit XML, leaving a local partial merge of three shards with 11,827 case records and 9 skips. For 48747165422 all four shard jobs passed and all four XMLs survived. The local merge has 14,762 case records and 34 skips. Neither local merge supplies a CI aggregate coverage verdict. All three XML reports recorded zero failures and errors in the available cases.

Metadata, original artifact files and the two local merges are under `.tmp`, indexed by `.tmp/force-cancel-artifacts.md`. The missing aggregates confirm why the automated force path excludes the evidence-producing MOO conformance job. No workflow was rerun or modified.

## PR draft

**Finish superseded cancellations blocked by queued read-only summaries**

After GitHub accepts a normal cancellation, check again after its cancellation window. Force cancellation only for a still-superseded Barn run on the same attempt whose only unfinished jobs are verified read-only summaries. Report an accepted request and a confirmed terminal outcome separately. The command retains its existing options. The focused queue tests and #2071's acceptance-reporting test passed with mocked API calls.

The coordinator prepared a public campaign snapshot for inclusion with this integration.

## Completion during normal cancellation

The live sweep returned the completed-run HTTP 409 for 48767758003,
48756482099, and 48755894927. GitHub's run endpoint returned attempt 1,
`completed/success`, `completed/cancelled`, and `completed/success`
respectively. The sweep now confirms the status and attempt before
counting this specific rejection as already completed.

Accepted cancellations and confirmed completions have separate counts.
Other failures retain the error and return a failing status. A failed
verification prints the cancellation and status-read errors and lets the
sweep continue. Only accepted cancellations reach the existing summary
follow-up. The focused mocked tests exercise this without a live mutation.
