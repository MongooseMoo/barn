# fix/repair-worker-gaps

## Goal

Repair-worker plan items R3, R4, R5 (plan-repair-worker.md, 2026-12-12 audit):
R3 log the command and reason of a failed stage; R4 give Codex the fuzz
artifact and turn off the ChatGPT connectors; R5 send a red Codex repair back
to Codex, before the PR (fuzz_red_green) and after it (failed required checks).

## State

Built and unit-tested in scripts/repair_worker.py, scripts/repair_completion.py,
.github/repair-prompts/repair.md and the new repair-checks.md. Not deployed:
the live worker (/opt/barn-repair, WSL) runs master until merge and redeploy
(memory repair-worker-deploy).

- R3: failure_message() prints `gh api <path> exited N: <last 3 stderr lines>`.
  argv is cut to three entries because later ones hold comment bodies. The
  token only reaches gh through GH_TOKEN in the environment (run()).
- R4: fetch_inputs() runs `gh run download <run> --name fuzz-failure-<target>`
  as root with the publisher token into ../artifact for an issue that has a
  "Failing inputs" artifact link and no base64 exact-record block, chowns it
  to barn-codex, and sets finding.json "artifact" to "../artifact/" or
  "unavailable: <stderr line>". repair.md points Codex there.
  codex_profile() passes `--disable apps`.
- R5 A: after a Barn "patch", the worker commits in the Codex checkout and
  runs scripts/fuzz_red_green.py --base <merge-base origin/master>; a
  rejection resumes the same session (`codex exec resume ... <thread_id> -`)
  with the output, two rounds at most, then the result is "unresolved".
- R5 B: wait_for_repair_checks raises ChecksFailed (a ValueError) with the
  failed check URLs. queue_repair, for a codex/ branch, fetches each failed
  job's last 200 log lines, runs stage "repair-checks" on the PR head, pushes
  the result as a follow-up commit (open_pr follow_up=True), closes the
  companion suite PR and deletes its branch, keeps codex-conformance. Past 3
  follow-up commits it posts one PR comment and parks as before.

## Decisions and why

- Connector: the rollouts show codex_apps exposing GitHub write tools
  (create_pull_request, merge_pull_request, add_comment_to_issue,
  create_commit, delete_file, ...) plus Gmail/Drive. None was called; 14
  read tools were. `codex debug prompt-input` as barn-codex lists 15
  codex_apps namespaces by default and none with `--disable apps`.
- Session id: an offline `codex exec --json` (dead localhost provider) prints
  `{"type":"thread.started","thread_id":...}` first; thread_id() reads it.
- Round count for B is commits past the merge base (initial PR = 1). Sends
  back while commits <= 3, i.e. three follow-up rounds.
- process() returns False after a send-back so cycle() keeps the
  codex-conformance request (it strips the request label on True); main then
  waits its 900 s failure interval.
- The companion's branch is deleted with the PR: open_pr(SUITE) refuses an
  existing branch holding a different tree.

## Surprises

- `codex exec resume` has no --add-dir. UNVERIFIED whether the resumed
  session keeps the job directory as a writable root; the follow-up writes
  only in the Barn checkout (its cwd) and -o is written by Codex itself.
- Issues saying "Saved inputs are uploaded as artifact fuzz-failure-<target>"
  (no artifact URL yet, fuzz_report.py:278-279) get no download; the plan's
  pattern matches only the "Failing inputs:" link.

## Next step

Merge, redeploy, then the live checks in the plan: the next "could not
complete" log line names an api path and status; a rollout from an
artifact-only repair reads ../artifact and has no codex_apps; a red Codex PR
(e.g. #2147 relabelled) gets a follow-up commit.
