# Carry a WAIF entry read across the irreversible boundary at the version it validated

Plan: "Run in-game test suites on both servers from the same save; fix differences"

## Goal

A task that has crossed the irreversible boundary must not lose its final
commit to a change the boundary already accepted.

## State

- [x] A test fails without the fix | `go test ./db/store -run WaifEntryRead` | Done when: it fails on master and passes here | Evidence: "commit after the boundary: E_INVARG" before, passes after
- [ ] The world's suites that lost commits to a WAIF run without one | rerun on the cluster | Done when: the log has no "commit conflict not retryable" with a stale WAIF read

## Cause

An entry read of a map held in a WAIF validates by entry, so a concurrent change
to another entry is accepted. `CommitAndRenewCarryingReads` then turns it into a
read of the whole field but kept the old image, so the field's version could
never match again. Ordinary properties already refresh theirs
(`carryBoundaryMapKeys`). The carried image is now the current one, after
checking it against the same dependencies.

## Next step

Merge once CI is green.
