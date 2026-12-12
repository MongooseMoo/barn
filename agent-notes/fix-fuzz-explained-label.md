# fix/fuzz-explained-label

## Goal

Q's 2026-12-12 design (plan-fuzz-cycle.md "REVISION"): a new label
`fuzz-explained` ("Fuzz finding whose cause is stated on the issue; the fuzz
reporter stops commenting on its signature") marks a fuzz issue whose cause
is already stated. The nightly reporter then stops commenting on that
signature while the issue is open.

## State

- scripts/repair_worker.py: --initialize-labels creates `fuzz-explained`.
  A repair-stage Codex outcome `duplicate` posts its evidence (unchanged)
  and adds `fuzz-explained` instead of `repair-needs-attention`. A
  `duplicate` from any other stage still gets `repair-needs-attention`.
- .github/workflows/claude-fix.yml, prompt step 2 (same root cause as an
  open issue or PR, no PR): after its one comment, Claude adds the label with
  `gh api -X POST repos/<repo>/issues/<n>/labels -f 'labels[]=fuzz-explained'`.
  Step 7 (cause not found) does not label.
- scripts/fuzz_report.py publish(): an open matching issue that carries the
  label gets no comment and one step-summary line
  "fuzz-signature <first 12 hex>: explained on #N; not commented". Closed
  issues keep the regression/predates path; the label does not affect it.
  The three step-summary writes now share step_summary().
- Tests: test_fuzz_report.py PublishTests (labelled open issue: no API write
  and the summary line; unlabelled open: commented; labelled closed before
  the commit: regression path; labelled closed plus unlabelled open:
  comments on the open one). test_repair_worker.py ExplainedOutcomeTest
  (repair duplicate: fuzz-explained, not repair-needs-attention; unresolved:
  repair-needs-attention; investigation duplicate: repair-needs-attention).
  The policy-block test helper became the module function run_process(),
  shared by both classes.
- No real issue was labelled; the label does not exist on GitHub until
  --initialize-labels runs or a label call creates it.

## Decisions and why

- Labels are read from the issue list publish() already fetches: verified
  with a read-only `gh api repos/MongooseMoo/barn/issues?state=all...` that
  each item carries `labels` as objects with `name`.
- Codex `duplicate` is defined only in .github/repair-prompts/repair.md:33:
  "`duplicate` for a shared cause with a named issue or PR". The evidence it
  returns is posted on the issue, so the cause is stated there by link. It
  does not require the same file:line, as claude-fix step 2 does. The
  conformance and investigation prompts define no `duplicate`, so only the
  repair stage applies the label.
- Explained issues must stay open: closing one sends later sightings down
  the closed-issue path (new issue and repair when closed before the fuzzed
  commit).

## Surprises

- scripts/repair_worker.py imports `pwd`; its tests run only on Linux (ran
  them in WSL).
- actionlint reports 13 `uses: $/...` errors in claude-fix.yml; the same 13
  are on origin/master, none added here.

## Next step

- Lead pushes and opens the PR; run --initialize-labels (or create the label
  once) so the label exists before the first application.
- UNVERIFIED: that `gh api .../issues/N/labels` with an unknown label name
  creates it on the fly; do not rely on it.
