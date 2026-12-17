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
- Held-task test: moo-conformance-tests PR 346, merged.
- This branch:
  - `tests/jepsen-checkpoint/README.md` and the comment in
    `scripts/jepsen_checkpoint.py`: the cited test is now in the suite, and an
    indefinite `suspend()` stays suspended after a restart.
  - `profiles/toast/*.json`: eight `feature.*` entries the suite's own CI
    manifest declares for Toast.

Checked, whole suite on stock Toast in WSL with each manifest:

- before: 11428 passed, 3366 skipped, 1 failed
- after: 14721 passed, 73 skipped, the same 1 failed

The failure is `toastcore_interactive_lifecycle`: the test clone had no ToastCore
submodule. With the new manifests, the anonymous-object and held-task tests pass
on both Mongoose `Test.db` builds (177 passed each). `go test ./profile` and the
Jepsen checkpoint script tests pass.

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

- `basic/property.yaml` `create_child_of_root` and `create_grandchild` fail when
  `-k` leaves out the earlier test that creates `$temp`; they pass in a whole run.

## Next step

Merge the PR.
