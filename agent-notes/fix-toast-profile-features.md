# Toast manifests declare Toast's features; Jepsen guide corrected

## Goal

Q: "probably we should fix all of these and pr that work", about three problems:
the red nightly Elle upload, the held-task test the Jepsen guide cites, and the
diagnostics script that looked for removed counters. This branch holds the
Jepsen guide's part and the Toast manifest defect found while checking it.

## State

- Elle upload: PR 2324, branch `ci/elle-evidence-upload`, auto-merge on. An
  extended run was dispatched on that branch to prove the upload.
- Diagnostics: PR 2323, branch `fix/mongoose-diagnostics-metrics`, auto-merge on.
- Held-task test: moo-conformance-tests PR 346, auto-merge on.
- This branch, committed, not pushed:
  - `tests/jepsen-checkpoint/README.md` and the comment in
    `scripts/jepsen_checkpoint.py`: the cited test is in the suite once PR 346
    merges, and an indefinite `suspend()` stays suspended after a restart.
  - `profiles/toast/*.json`: eight `feature.*` entries the suite's own CI
    manifest declares for Toast.

Checked: `restart_held_task_semantics.yaml` and `restart_task_semantics.yaml`
pass on stock Toast and on Barn. With `feature.anonymous` and
`feature.index_extensions` declared, 3137 selected tests passed on stock Toast
and 2 failed (`basic/property.yaml` `create_child_of_root`, `create_grandchild`).

Not checked yet: the whole suite on stock Toast before and after the manifest
change, whether those 2 failures exist without it, and the two Mongoose builds.

## Decisions and why

- The harness decides `anonymous` and the other seven names from the manifest or
  from `server_version("features")`, which is empty on Toast
  (`_SERVER_VERSION_FEATURES` in the suite's `test_conformance.py`). Without the
  entries every test that needs them is skipped, and `--fail-on-unexpected-skip`
  does not object because the need is declared. `scripts/repair-conformance-proof.sh`
  uses the same manifest for its Toast proof.

## Surprises

- The held-task test was never on a branch: it was an untracked file in the
  worktree `moo-conformance-tests-jepsen-tasks`. PR 2319 put the wrong statement
  in the guide.

## Next step

Read the whole-suite comparison, explain the 2 failures, run
`go test ./profile`, then push and open the PR after suite PR 346 merges.
