# Carry WAIFs across the irreversible boundary at their current image

Plan: "Run in-game test suites on both servers from the same save; fix differences"

## Goal

A task that has crossed the irreversible boundary must not lose its final
commit to a change the boundary already accepted.

## State

- [x] A test fails without the fix | `go test ./db/store -run WaifEntryRead` | Done when: it fails on master and passes here | Evidence: "commit after the boundary: E_INVARG" before, passes after
- [x] The test holds on current master, whose WAIFs drop undefined properties | `go test ./db/store -run WaifEntryRead -count=1` | Done when: it fails without the fix and passes with it | Evidence: "commit after the boundary: E_INVARG" without the fix, ok with it; db/store, engine, builtins and vm pass
- [ ] The suites are rerun with this fix built in | `ssh root@192.168.0.110 'grep -h "not retryable" /var/lib/barn-switch/runs/three*/server.log'` | Done when: no line names a stale WAIF read
- [ ] The world's suites that lost commits to a WAIF run without one | rerun on the cluster | Done when: the log has no "commit conflict not retryable" with a stale WAIF read

## Cause

An entry read of a map held in a WAIF validates by entry, so a concurrent change
to another entry is accepted. `CommitAndRenewCarryingReads` then turns it into a
read of the whole field but kept the old image, so the field's version could
never match again. Ordinary properties already refresh theirs
(`carryBoundaryMapKeys`). The carried image is now the current one, after
checking it against the same dependencies.

The same stale image also served fields the task had not read yet: a field
another commit changed before the boundary read as its old value afterwards, and
the final commit failed on it. The diagnostic run `why1` showed this for the
SQLite handle WAIF's `txn_task`. Every carried image is refreshed now, not only
those with entry reads (`TestWaifFieldFirstReadAfterBoundaryIsCurrent`).

## Surprises

Master rewrote WAIF property layouts while this was open: a WAIF now drops a
property its class does not define, so a test must define what it stores.
The rerun `three1` on the cluster is this branch plus the replay fix on master.

## Next step

Merge once CI is green.
