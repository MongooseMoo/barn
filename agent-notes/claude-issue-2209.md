<!-- codex-stop: 01a2720f-bf47-79b2-a695-e949bc78a9f1 -->
- [x] Preserve and replay the exact #2246 input against master and the cache fix | Evidence: The reported checksum matched the fixture. Two independent replays returned heap-candidate on master and two returned healthy on the repair branch.

# Goal
Resolve #2246 with the regexp cache fix already proposed in #2211.

## State
The memory report shows retained growth on two independent replays. Its input is 619 bytes. TestMemorySourceRecords passed three times with both records (2.379s).

## Decisions and why
Keep the record with the memory replay fixtures. TestMemorySourceRecords exercises the cleanup windows that exposed the growth.

## Surprises
Automatic repair only looked under testdata/fuzz when checking for a new corpus record. The memory replay reads testdata/memory.

## Next step
The parent campaign tracks the PR head, queue and issue closure.
