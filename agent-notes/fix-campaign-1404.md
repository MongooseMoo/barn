<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm contention on hot unkeyed readers and repair the measured path | Evidence: at 16 workers, independent Get lookups improved from 32.230 to 6.438 ns/op, and the race regression passed 20 repetitions.
- [ ] Verify hosted checks and archive pinned isolation evidence.

# Issue 1404

## Goal

Reduce observed shard-zero reader contention while preserving matching lock and unlock shards and writer exclusion.

## State

Store.Get is called from each completing or suspending slice's anonymous finalization decisions, using that task's released or created identities. The production lookup takes the same shard-zero reader lock for every identity. The persistent reachability scans commonly run under GC coordination and are outside this measured lookup.

In a bounded Windows run with 16 workers, independent anonymous Get lookups cost a median 32.23 ns/op and the shared-identity control 29.43 ns/op. An isolated lock acquisition comparison using the same candidate IDs measured 249.1 ns per acquisition on shard zero and 43.985 ns when selecting by object ID. Raw baseline samples are archived.

## Decisions

Store.Get selects its read shard by identity and retains the exact mutex pointer through unlock. Store writers still acquire all shards. The change is scoped to Get because the measured workload consists of independent anonymous identity lookups. Instrumented lock-acquisition time is separate from the public Get benchmark.

## Surprises

The first implementation that routed through two keyed wrapper calls regressed the shared-ID control. Selecting the mutex pointer once removed that regression. The direct-pointer shared-ID control had no significant throughput change at four or sixteen workers. The follow-up puts that same selection in the shared lock helper, preserving one selection per Get without duplicating the shard mask.

## Next step

The shared-selector follow-up passed 20 race repetitions. The exact code measured 15.08 and 6.388 ns/op on distinct identities with four and sixteen workers. The same-ID control measured 22.29 and 26.41 ns/op respectively. Verify the published follow-up and archive the hosted isolation run.
