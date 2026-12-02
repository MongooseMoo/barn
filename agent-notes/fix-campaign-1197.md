# Issue 1197

## Goal

Verify code, executed checks and present merge readiness of the existing linked PR.

## State

Open non-draft PR #1359 has 32 successful attached checks, including unit, hosted conformance, both checkpoint directions, Elle, Jepsen and workstation Toast. It links #1197 and has no comments, labels, submitted reviews or review decision. The description still says implementation in progress, but the diff contains the builtin registration and implementation, recorder integration, an oracle manifest, and a 31-case fixture. The managed fixture's execution and latest-base integration need separate exact evidence.

## Decisions and why

Read-only verification and local notes. The code registers zero-argument `coverage_start` and `coverage_stop` under `BarnExtensions`. Both check wizard permission. A session owns the recorder, related forks and resumed tasks join the initiating task's recording, and execution samples are buffered per slice before publication. These paths are part of the actual linked PR, despite its stale description.

## Surprises

The exact hosted CI artifact 15360291406 has zero `coverage.yaml` cases. Ordinary CI runs the packaged upstream suite and a fixed list of local Mongoose fixtures, which omits this PR's coverage fixture. That is a verification gap, even though all required checks attached to the published head are green. Older managed files from the original coverage worktree, copied with identical hashes to `G:/barn-sol-campaign/evidence/issue-1197/managed-existing`, contain 29 passing cases plus passing admission on each engine. The two current cases for collection-loop `continue` and an if arm ending in a loop are absent in both saved XML reports. The Barn final receipt records the earlier Toast line-table change; the later two-line-case fix postdates it. The case-authoring commit reports both cases passed on Toast and initially failed on Barn, but the saved XML does not verify those outcomes or the corrected Barn code. The current PR fixture declares 31 cases.

## Next step

Hold readiness until the current 31-case fixture runs with capability admission on the candidate Barn code. The Mongoose oracle's Test.db SHA-256 matches the suite fixture. Its admission also requires numeric promotion, so the local follow-up runs only `coverage.yaml` in a second invocation within the established local-fixture shard and archives its separate exact XML and admission record. The other local cases still use the stock oracle. The fork manifest pins the managed profile's comparison parameters. This Barn job does not execute the oracle binary. Upstream has a clean textual merge, verified using `git merge-tree --write-tree` with the fetched base matching the remote branch. The original attached checks ran on an older base. No publication changes were made.

`actionlint .github/workflows/ci.yml` and `git diff --check` exited 0. No installed `zizmor` command resolved. The follow-up is confined to the existing shard and preserves existing required check names and permissions. Exact candidate execution is pending publication by the PR owner.
