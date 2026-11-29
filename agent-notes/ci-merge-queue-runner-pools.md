# Merge queue runner routing

## Goal

Make the merge queue's jobs get runners promptly. Q asked for the routing to be researched and fixed in full.

## State

Runner labels changed at the organisation on 2026-11-29. The eight workstation runners gained `barn-merge`. `mongoose-barn-ci-02` to `-04` lost `barn` and keep `barn-merge`. No workflow or repository variable changed. `CLAUDE.md` now describes the pools.

## Decisions and why

Before the change, merge-queue jobs asked for `barn-merge`, which only the three guests carried. The guests also carried `barn`, so pull-request jobs ran on them. The merge group for #1360 was created at 06:53 UTC, got its first runner at 07:07, and still had jobs queued at 07:26 while a pull-request conformance job held `mongoose-barn-ci-03`.

GitHub's documentation says a runner must carry every label in `runs-on`, and names no way to rank queued jobs. Label sets are therefore the only control. The three guests are now exclusive to the queue, and queue jobs can also use the workstation runners.

`mongoose-barn-ci` did not get `barn-merge`. It has no copy of the pinned Mongoose fixture at the workflow path or under `/var/lib/barn-fixtures`, and the Toast checkpoint comparison would fail there.

## Surprises

`macmini-barn-ci` is online with labels `self-hosted`, `Linux`, `ARM64` and no `barn`, so it takes no Barn jobs. Left as found; the reason is not known.

## Next step

None for routing. Copying the fixture to `mongoose-barn-ci` would let it take queue jobs as well.
