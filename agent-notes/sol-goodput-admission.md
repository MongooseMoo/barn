<!-- codex-stop: 01a2458b-dda5-7181-b600-1e7032591880 -->
- [x] Implement queue and load admission | Evidence: hosted admission and worker one-shot checks in the workflow.
- [x] Verify focused scheduling checks | Evidence: eight admission tests, actionlint and git diff --check passed.
- [x] Prepare the local commit and PR draft | Evidence: the branch contains this note and the draft is in the delivery record outside the worktree.

# Goodput queue and load admission

Goodput used a merge-capable workstation listener while it waited for local
load to fall, even when required merge jobs were already waiting for a runner.
Production could also measure the event revision after master moved on.

The hosted admission job now waits for the protected master queue and unfinished
merge-group runs to clear. Production uses the confirmed current master commit.
The fixture-eligible workstation checks queue and load without sleeping before
fixture work, before each sample and before accepting the five-sample point.
Existing manual, hourly, push and same-repository PR triggers are retained.

The open fixture repin gate (#1907) changes the same workflow and extracts its
existing copy, idle and benchmark functions. Admission is kept in a separate
module and test file. Combine the workflow changes on the later PR after its
predecessor lands, carrying over its fixture setup and harness invocation while
retaining the hosted admission job and one-shot series checks.
