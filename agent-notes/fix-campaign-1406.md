<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix anonymous parent membership after recycling | Evidence: baseline retained the child link and image; the two focused regressions passed ten repetitions under the race detector after the fix.
- [ ] Verify hosted CI and preserve pinned isolation evidence.

# Issue 1406

## Goal

Remove stale anonymous parent membership while preserving the identity and lifetime rules of retained snapshots.

## State

Anonymous allocation and parent changes maintain the numbered parent's separate anonymousChildren list. RecycleLiveObject instead removes every ID from children and leaves the recycled anonymous image in the out-of-band registry. The stale link is present in fresh parent snapshots and traversal scans retain the dead image.

Numbered parent snapshots retain immutable relationship history. Anonymous images have no global history. A snapshot that already copied an anonymous object keeps that copy, while the first read after recycling finds no eligible live image. The checkpoint reader can ingest sparse or out-of-order anonymous identities. Keep the identity reserved without retaining its dead image, including the distinction between recycled and never allocated IDs.

## Decisions

Keep sorted ranges of all issued identities. Consecutive runtime identities extend the highest range, including when live and retired objects interleave. Numbered allocation uses a separate counter. Normal Barn checkpoints write sorted contiguous serialization IDs. A copied Toast Test.db contains 3,502 anonymous records in 700 contiguous ranges, with 1,554 adjacent decreases in file order. A 32-object Barn writer/reader round-trip emitted one contiguous run. Raw loader observations are indexed outside the worktree on the evidence volume.

LowestFreeID uses issued identity membership to preserve the reservation after removing the recycled image. Explicit numbered Add and Renumber historically inspect the numbered directory only. The open recycled-ID PR moves the gap predicate into a helper, which must preserve this reservation when the changes integrate.

## Next step

Publish through the campaign and verify the pinned isolation workflows.

## Surprises

The initial hosted unit run found a retained error distinction. A snapshot created after recycle must report E_INVARG from ObjectExists, whereas a previously untouched older snapshot reports E_INVIND. Remember retirement timestamps in the history index until the reader floor reaches them. Then the issued ID range suffices, and the transient map and queue are released. An older snapshot which already copied the object continues to read that copy.
