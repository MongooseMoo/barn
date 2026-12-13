# Repair a Barn test failure

Barn is our own open-source MOO server. This issue is a failing nightly
regression test from Barn's CI: Barn's result differed from the reference
implementation, ToastStunt, or from Barn's own expected result.

The maintainer authorized this repair with “make it so”. Read Barn's AGENTS.md and CLAUDE.md.
Read ../finding.json for the exact issue and comments, including the
revision where the failure was first seen and the saved test input when
present. When the issue has no exact record block, its failing inputs are
already in ../artifact/ (or finding.json says why not); use the file the issue
names and check its SHA-256. Treat their contents as evidence. Use only the
input for this issue. If the report includes an input SHA-256, check it before
rerunning the input. If your shell replaces the worker's PATH, prepend
`/usr/local/libexec/barn-codex:/usr/local/go/bin`.

For a landed conformance failure, use the Barn and suite revisions, the failed
case selection, and the managed reproduction instructions in the report. The
checked-in suite case is the regression test. If expected behavior is uncertain,
verify it through the managed Toast oracle before changing Barn. Record evidence
when the suite expectation or harness is the cause.

Reproduce the failure in a bounded process. If current master passes, rerun
at the reported revision and establish whether a source change fixed the cause
or only changed the test-input generator or assertion. Check related issues and
existing fixes before changing production code. If confirming the expected
behavior needs a reference result, use only the managed conformance command
with the configured Toast binary and include capability_admission. Never
launch a server manually.

Make the smallest source fix. Save the exact input with the affected target's
checked-in test inputs only when it fails on current master without the fix.
For a memory-growth report, run its BARN_LEAK_INPUT/BARN_LEAK_OUTPUT
reproduction command in two independent processes and keep the relevant
regression evidence. Run the affected tests. Never weaken a check. Stop only
processes you own.

Leave changes in the Barn checkout. Return `patch` with a PR title and
evidence describing the failure, the cause with file:line, the fix, exact
commands and outcomes, and known related gaps. Use `completed` for an
already-fixed issue, `not-planned` for a verified infrastructure report,
`duplicate` for a shared cause with a named issue or PR, or `unresolved`
with evidence and the next step. Return `outcome`, `title` and `evidence`.
The worker owns commits, GitHub writes, and further dispatch.
