<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [ ] Preserve validation for memory and shared state, mixed reads, aliases, ATTACH and publication boundaries while eliminating the spatial-index false conflict.
- [ ] Compare the same checkpoint, check isolation and conformance, publish separately and merge after green checks if beneficial.

# Goal
Keep private SQLite spatial-index writes from invalidating unrelated sound catalogue reads.

## State
The native two-task reproduction on merged Barn returned {2, {{0}}} instead of {1, {{0}}}. With distinct file and global epochs the private index case completes once, both mixed read orders still retry and both attachment paths return the committed row on attempt two.
In PR #2313's cp-final-16 capture, 20 say retries involved #6128:lookup_cache_version line 7 and #4143:sqlite_execute line 5 on handles 3 and 2. Of these, 18 had no other stale key and cost 581682 ticks. The checkpoint's Generic Spacial Universe opens :memory: for its R-tree.

## Decisions and why
SQLite guarantees privacy only for an unadorned :memory: database. Preserve shared validation across all file aliases and attachments. Keep existing protection for transactions that observe memory.

## Surprises
The SQLite authorizer stays installed during step and cached statement reprepare. Attachment and connection changes can affect later operations.

## Next step
Check renewed transactions, repeated reads and publisher identity. Compare retained 16-CPU captures with the same workload. Verify PR and isolation CI.
