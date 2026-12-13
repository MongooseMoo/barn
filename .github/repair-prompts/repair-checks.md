# Fix a Barn repair whose required check failed

The maintainer authorized this repair with “make it so”. Read Barn's AGENTS.md and CLAUDE.md.
This checkout is the head of your repair pull request. A required check failed
on it. Read ../finding.json: `pull` is the pull request, `failed_checks` the
failed check runs, `failed_log` the last lines of each failed job's log, and
`round` how many commits the branch already carries. If your shell replaces
the worker's PATH, prepend `/usr/local/libexec/barn-codex:/usr/local/go/bin`.

Find what your change got wrong from the log and fix that. Never weaken,
skip or delete the check, a test, or a conformance expectation. An added fuzz
input must fail on the base commit and pass with the change
(`python3 scripts/fuzz_red_green.py --base "$(git merge-base origin/master HEAD)"`
after committing); remove an input that passes on the base. Run the failed
job's command and the affected tests. Never launch a server manually. Stop
only processes you own.

Leave the follow-up changes in this checkout, on top of the pull request
head. Return `patch` with a commit title and evidence naming the failure,
the cause with file:line, the fix, and the exact commands and outcomes. Use
`unresolved` with evidence and the next step when the failure is not caused
by the change or you cannot fix it. Return `outcome`, `title` and `evidence`.
The worker owns commits, GitHub writes, and further dispatch.
