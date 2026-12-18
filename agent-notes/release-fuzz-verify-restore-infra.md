# release-fuzz-verify-restore-infra

## Goal
Resolve nightly fuzz issues #2348 (FuzzVerifyProgram) and #2347
(FuzzRestoreVMSnapshotDoesNotPanic) before v1.0.0: reproduce, find the cause,
fix Barn or the harness, or record what fixed it.

## State
Done. One cause for both issues, outside this repository: a GitHub-side network
outage. No Barn or harness change is warranted. Nothing posted on GitHub.

### Evidence (run 50348422128, commit 291c3336, runner mongoose-barn-fuzz-1)
- Both issues have Kind: infrastructure and no failing input ("Failing input
  (none recorded)"). Artifact 17262237918 named in #2347 holds the retained
  corpus, not a finding.
- Job 155319117939 (FuzzRestoreVMSnapshotDoesNotPanic, 20:08:04-20:08:36 UTC)
  and job 155319118097 (FuzzVerifyProgram, 20:09:09-20:09:40 UTC) both failed in
  step 3, actions/checkout. All three fetch attempts in each job logged
  `fatal: unable to access 'https://github.com/MongooseMoo/barn/': Failed to
  connect to github.com port 443 after 17 ms: Couldn't connect to server`
  (17-346 ms). setup-go and the fuzz step were skipped. Step 8 (capture) then
  ran on the previous checkout with no Go (`go: command not found`) and raised
  `ValueError: zero measured native fuzz executions; campaign is inconclusive`
  (scripts/fuzz_retention.py:262), a consequence of the skipped fuzz step.
- The lane before (FuzzStructuredSourceExecution, done 20:07:59) and every lane
  after (FuzzReadDatabase from 20:09:36 onward) on the same listener succeeded.
- GitHub status incident "Incident with GitHub services", 2026-12-18: "starting
  around 19:55 UTC, some users may have encountered errors when pushing commits
  ... followed a network infrastructure change ... rollback was complete at
  approximately 20:13 UTC" (githubstatus.com/api/v2/incidents.json). Both
  failures fall inside that window.
- Host (mongoose.world) journal 20:00-20:15 UTC: no nft reload, no
  barn-compute or network unit change. Guest journal 20:06-20:11: only the
  runner's job start/finish lines. Guest now resolves github.com to
  140.82.114.3 and three curl fetches of the repo return 200 in 17-27 ms. The
  egress table (.github/runner/egress.nft) allows tcp 80/443 to public
  addresses, so it was not the rejecter.
- Previous cycle 50258226148 (commit 099b0eb0): both lanes succeeded.
- Current master (dcc15779): `go test ./bytecode -run '^FuzzVerifyProgram$'
  -count=1` ok; `go test ./vm -run '^FuzzRestoreVMSnapshotDoesNotPanic$'
  -count=1` ok (seed corpora).
- Prior issue #773 shares #2348's signature but failed in a different step
  (Upload retained corpus, run 43087028220): not the same cause.

## Decisions and why
- No harness change: actions/checkout already retried three times over about
  30 s; the outage was GitHub's and lasted about 18 minutes. A longer retry
  would be new machinery for a provider incident, with no recurring checkout
  failure on this runner in the record.
- No corpus addition: neither issue recorded an input.

## Surprises
- `gh run view --log` refuses while the cycle is still in progress; job logs
  came from `gh api repos/.../actions/jobs/<id>/logs --allow-escape-sequences`.

## Next step
None in Barn. Both issues can be closed as caused by the GitHub incident.

## PR draft
No PR: no change to Barn or its harness. Suggested closing comment for both
issues: "Checkout failed on the runner with 'Failed to connect to github.com
port 443' during GitHub's 2026-12-18 19:55-20:13 UTC network incident; the
fuzz command never ran. Both targets passed in the previous cycle and their
seed corpora pass on current master."
