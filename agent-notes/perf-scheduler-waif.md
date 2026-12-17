<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Reproduce and fix unrelated WAIF field invalidation without weakening whole observations or structural publication. | Evidence: TestWaifWholeReaderPublishesOnlyWrittenFields failed with E_INVARG on unchanged n. Four repetitions passed including same-field, missing, ABA, whole and rename cases.
- [ ] Measure the impact on Mongoose and verify pinned isolation and conformance.
- [ ] Open a separate PR and verify checks and merge if beneficial.

# Goal

Remove demonstrated false storage conflicts from the scheduler workload.

## State

db/store/store_txn_waif.go now records readAll separately, carries it through renewal, validates on any image change and publishes the written fields. Structural operations retain whole replacement.

## Decisions and why

Retain full validation of every observed slot, membership and structural change.

## Surprises

In the 32-player captures cp-split-16 and schedWaif the session_for line 9 to ensure_room_chain line 24 structure conflict had 32 distinct reported edges before and zero afterward. say against say went from 172 to 57 retries. Workload variation limits the comparison.

## Next step

Check pinned Elle, managed conformance and PR results.
