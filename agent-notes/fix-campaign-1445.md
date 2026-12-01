<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Reproduce the missing verb-scan dependency and verify existing property dependencies. | Evidence: stale commits after verb add, delete and rename incorrectly returned E_NONE. Property-value and property-addition controls conflicted correctly.
- [ ] Publish the repair, precise byte estimates and allocation evidence.
- [ ] Preserve pinned Elle evidence and pass CI, merge through the queue and verify issue closure.

# Barn issue 1445

## Goal

Track verb-list changes read by object_bytes and eliminate redundant name joins and property traversals.

## State

The three wave 18 PRs each reached 30 successful checks and only workstation Toast remained queued.

`builtins/objects_misc.go:161` calls ObjectByteEstimate through the task's read transaction. `db/store/store_metrics.go:72-110` reads immutable object metadata and marks object scalar and property dependencies, but it does not mark the verb-list version that is used for names and count. Add, delete, and rename all stamp the verb-list version. The estimate re-joins aliases despite a canonical cached string, and it does three property traversals including the dependency pass. No open PR touched the file at preflight. Reviewed the pinned Elle read and scan evidence requirements.

Five direct-read benchmark runs on a fixture with 64 two-alias verbs and 64 properties measured 6,176–6,577 ns per estimate, 1,024 bytes and 64 allocations before the change.

## Decisions and verification

Record the existing verb-list version rather than per-verb reads, since the same version changes for add, delete, and rename. Reuse the canonical joined names and compute bytes during the existing property-read pass. The five dependency cases passed after the fix and verified exact estimate deltas. The same five-run direct-read benchmark measured 1,471–1,533 ns, zero bytes and zero allocations per operation.
