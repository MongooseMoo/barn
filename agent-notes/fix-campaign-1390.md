# Issue 1390

## Goal

Keep gc_stats reference counts coherent across multi-holder publication.

## State

The runtime derives gc_stats green and white from PersistentAnonymousReachability and the recycle candidate scan. A shared-lock commit refreshes each holder under a separate directRefs lock. A reader sharing the store lock can snapshot the index between source removal and destination insertion. Prepare each holder while holding the existing publication locks, then install all entries under one short index lock. Keep reachability traversal outside the index lock.

## Decisions

Build holder entries outside the index mutex, and apply their changes and existing finalizer tag bookkeeping in one batch. Store and commit lock acquisition order is unchanged. Direct single-holder paths share the same publisher.

## Surprises

The baseline pause showed an empty reachable set and the still-referenced anonymous object listed as a recycle candidate. The fixed test pauses after each preparation and checks that the indexed holder remains the source until publication, then becomes the destination. Reachability remains one and the candidate set empty throughout. Twenty race-enabled repetitions passed. The existing Elle precheck explicitly selects its tagged store tests, so the new test is included in that selector.

Merging current master conflicted only in `.github/workflows/elle.yml`: master (81ce9067) added a server Elle precheck line beside the store line this branch widened. The merge keeps both lines. `db/store/store_cow.go` auto-merged; gofmt, go vet, go build, `go test ./db/store ./server`, the tagged Elle store prechecks and `go test -race ./db/store` passed on the merge.

The pushed merge commit produced no pull_request workflow runs (no Actions check suite on the head commit, while other PRs' runs started); a further commit was pushed to raise a new synchronize event.

## Next step

Push the merge, queue auto-merge on PR 1638, and fix any red check.
