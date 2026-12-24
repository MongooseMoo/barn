<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Verify compatibility cases landed | Evidence: MongooseMoo/moo-conformance-tests #363 passed the full suite, including all three profiles, and merged.
- [x] Publish the conformance pin PR | Evidence: #2562
- [ ] Verify conformance shards and merge

# Goal
Run the new compatibility cases in Barn CI after the eight related fixes landed.

## State
Barn PRs #2537, #2538, #2539, #2540, #2542, #2544, #2546 and #2547 merged.

## Decisions and why
Adopt the tested main merge from the conformance repository. Keep one pin for all consumers.

## Surprises
The pin includes #341 and #345 from the conformance repository. All four Barn shards passed, but job 159342918253 ran #341 against raw Barn checkpoints. Stock Toast rejected both create and recreate with READ_ACTIV: Bad PC for suspended task. Barn has no equivalent Toast continuation for these tasks (#981).

## Next step
Job 159350711823 passed the raw and converted tests. My first count missed the restart_engine fixture in moo_conformance/plugin.py which probes a fresh Test.db before either test. Require zero omissions in that probe and one for each of create and recreate. Check CI and merge.
