<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Trace current return-time finalization and overlapping changes | Evidence: frame/value visitors and linked PR source.
- [x] Measure and verify a scoped improvement | Evidence: aliased/distinct/plain benchmarks and focused race test.
- [ ] Verify hosted managed conformance.

# Barn issue 275

Review ordinary frame release and finalization candidate scans.

Original #275 asks for a frame-level may-hold bit and identity deduplication. Current code uses per-value MayHoldFinalizable and a broader frame visitor, including pending errors, loops, intrinsic operations and continuations. A frame-level skip would need to track more producers than the original description.

#253 merged one pass and cached value predicates, #258 added identity sets, and the current frame collector already indexes direct WAIF and anonymous roots. #1301 covers displaced local values; #1594 covers a different in-frame unwind, #1577 covers store-side closure batching, #1633 changes WAIF containment and #1637/#1640 change list producers. The frame still scans the current inventory. One independent allocation appears when any finalizable frame value is a map: the direct-ref visitor materializes `Pairs()` before walking the exact same lookup tree. Walking nodes directly can preserve the established pair order without allocating the temporary slice.

Do not add a second ordered traversal: #1633 already implements an in-order `VisitMapPairs`, and #1642's ranked operation is for small result maps. The submitted change instead skips only consecutive exact-value aliases among filtered frame candidates. A frame aliases a map across locals and arguments without changing its direct references, so the second walk adds no new identity. Distinct payloads retain their original traversal and encounter order. The check uses exact representation and is local to one frame collection. It changes no write producer, root field enumeration or restored state. The focused race test passed five times while preserving two distinct WAIF roots and both pending queues.

Four short benchmark samples per side: aliased map drops 96 → 48 B/op and 2 → 1 allocations, median 360 → 257 ns/op. Distinct maps stay 96 B/op and 2 allocations; median 404 → 420 ns/op with overlapping ranges. The plain control median is 103 → 97 ns/op. Treat timings as short-run measurements only. Raw `G:/barn-sol-campaign/evidence/275-alias-before.txt` and `275-alias-after.txt`. The frame-level skip and 16-player <=1% CPU gate remain open.
