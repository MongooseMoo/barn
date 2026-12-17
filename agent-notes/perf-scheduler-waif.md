<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Separate WAIF byte-size observation from structural publication. | Evidence: TestWaifSizeReaderPublishesOnlyWrittenFields and TestWaifProjectionDependencies passed with -race -count=3, including renewal and structural replacement.
- [ ] Measure the impact on Mongoose and verify pinned isolation and conformance.
- [ ] Open a separate PR and verify checks and merge if beneficial.

# Goal

Remove demonstrated false storage conflicts from the scheduler workload.

## State

db/store/store_txn_waif.go now records readAll for byte sizing, carries it through renewal, validates on any image change and publishes the written fields. WaifProperties and structural operations retain whole replacement.

## Decisions and why

Retain full validation of every observed slot, membership and structural change.

## Surprises

The original broad change failed TestWaifProjectionDependencies/structure in CI. Narrowing the change to byte sizing preserves this dependency. The 32-player schedSize capture still contains 32 session_for line 9 to ensure_room_chain line 24 edges, now whole-image. The cold window recorded 113/s and 7 failures. No throughput win established.

## Next step

Check pinned Elle, managed conformance and PR results.
