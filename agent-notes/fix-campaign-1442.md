<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix redundant renumber publication. | Evidence: focused regression found excess history before and passed after.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1442

## Goal

Preserve renumbering references while avoiding redundant publication.

## State

`builtins/objects_misc.go` calls `RenumberLiveObject`, which holds the store
write lock for the whole operation. In the numbered-directory walk
(`db/store/store_lifecycle.go`), each matching relationship or owner republishes
the object independently. `republishForMutation` clones the image, retains it
in history, and rescans the reader shards. Each rewrite stamps the same
renumber timestamp. Same-timestamp history entries replace each other, leaving
an intermediate image in history even though readers cannot see it.

Retain each pre-renumber image once and apply all its rewrites to one clone.
Sample the history floor once for the numbered reference walk. Under the store
write lock a new snapshot cannot register, so the sample stays safe even when
an existing reader releases during the operation.

## Measurement

The focused regression uses one object as the owner, parent and location of
another. It verifies both images and finds two history entries for the
referencing object before the repair and one after. It also verifies the newly
assigned ID does not retain an image that no reader could have observed.

Ten alternating runs with 256 referring numbered objects reported median
renumber time of 755.1 µs before and 114.7 µs after. Allocations per operation
fell from 3,094 to 1,041. Raw samples are in
`G:/barn-sol-campaign/evidence/1442`.

## Next step

Verify pull request checks, including the pinned Elle workflow.
