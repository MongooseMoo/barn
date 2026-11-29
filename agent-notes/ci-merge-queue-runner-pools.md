# Merge queue runner routing

## Goal

Make the merge queue's jobs get runners promptly. Q asked for the routing to be researched and fixed in full.

## State

Runner labels changed at the organisation on 2026-11-29, and `CI_RUNNER_LABELS` lost `X64` so the ARM64 Mac runner takes pull-request jobs again. The eight workstation runners gained `barn-merge`. `mongoose-barn-ci-02` to `-04` lost `barn` and keep `barn-merge`. No workflow changed. `CLAUDE.md` now describes the pools.

## Decisions and why

Before the change, merge-queue jobs asked for `barn-merge`, which only the three guests carried. The guests also carried `barn`, so pull-request jobs ran on them. The merge group for #1360 was created at 06:53 UTC, got its first runner at 07:07, and still had jobs queued at 07:26 while a pull-request conformance job held `mongoose-barn-ci-03`.

GitHub's documentation says a runner must carry every label in `runs-on`, and names no way to rank queued jobs. Label sets are therefore the only control. The three guests are now exclusive to the queue, and queue jobs can also use the workstation runners.

`mongoose-barn-ci` did not get `barn-merge`. It has no copy of the pinned Mongoose fixture at the workflow path or under `/var/lib/barn-fixtures`, and the Toast checkpoint comparison would fail there.

## Surprises

`macmini-barn-ci` is online with labels `self-hosted`, `Linux`, `ARM64` and no `barn`, so it takes no Barn jobs. Two things keep it out. Its `barn` label was removed on 2026-11-28 after "Build & unit tests" failed there on the double-double rounding bug that #1349 fixed (`agent-notes/nov28-pr-merge.md`). `CI_RUNNER_LABELS` also gained `X64`, which no ARM64 runner carries.

The runner is the native aarch64 Lima guest `barn-ci-arm` on `q@macmini` (3 CPUs, 3.5 GiB, 18 GiB disk, runner in `/opt/barn-actions`). Its service journal shows every job type it ran passing there except "Build & unit tests", which failed nine times out of nine, the last on 2026-11-28 before #1349 merged.

On 2026-11-29 that job's Go steps were run in the guest at master `8b58114a` with Go 1.27.1 linux/arm64: gofmt, vet, staticcheck, golangci-lint, build, `go test ./... -count=1`, and the race suites for `types`, `db/store` and `task` all passed. The job's uv and actionlint steps were not run by hand. The Mac then got `barn` back and `CI_RUNNER_LABELS` became `["self-hosted","Linux","barn"]`. It has no `barn-merge`, so the merge queue never waits on it.

Undo: `gh api -X DELETE orgs/MongooseMoo/actions/runners/311/labels/barn`.

## Next step

None for routing. Copying the fixture to `mongoose-barn-ci` would let it take queue jobs as well.
