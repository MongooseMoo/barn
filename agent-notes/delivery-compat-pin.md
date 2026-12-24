<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Verify compatibility cases landed | Evidence: MongooseMoo/moo-conformance-tests #363 passed the full suite, including all three profiles, and merged.
- [ ] Publish the conformance pin PR
- [ ] Verify conformance shards and merge

# Goal
Run the new compatibility cases in Barn CI after the eight related fixes landed.

## State
Barn PRs #2537, #2538, #2539, #2540, #2542, #2544, #2546 and #2547 merged.

## Decisions and why
Adopt the tested main merge from the conformance repository. Keep one pin for all consumers.

## Surprises
The pin also picks up the object continuation and raw pattern cases from conformance #341 and #345.

## Next step
Follow all required checks through the queue.
