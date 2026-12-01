<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify the current allocator and permission contracts from primary source and recorded conformance. | Evidence: Toast's jemalloc-gated implementation has no wizard check, and the historical oracle recorded a seven-integer result. Go 1.27.1 source calls stopTheWorld in ReadMemStats and verifies the corresponding runtime metrics in its own tests.
- [ ] Publish the repair and benign caller, result shape and mapping checks.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1439

## Goal

Serve optional allocator statistics without a full Go runtime stop while preserving the existing result and permission contract.

## State

All three wave 19 PRs passed ordinary CI. The workstation Toast comparison remains queued.

`builtins/system.go:779-791` calls Go ReadMemStats on each invocation and returns Alloc, TotalAlloc, Sys, Mallocs, Frees, HeapAlloc and NumGC. Go 1.27.1's runtime/mstats.go explicitly stops the world for that read. runtime/metrics.Read uses the metrics lock and aggregates counters without that explicit whole-runtime stop. Go's runtime/metrics_test.go validates heap objects bytes against HeapAlloc, total mapped bytes against Sys, alloc bytes against TotalAlloc, and completed GC cycles against NumGC. It adds the tiny allocation count to both Mallocs and Frees, and Alloc is the same value as HeapAlloc.

The clean local ToastStunt `src/server.cc:2478-2527` has no privilege check and gates registration on JEMALLOC_FOUND. The managed conformance history in `reports/iterations/014/analysis.md` records the seven-integer result. The stock optional-capability record notes that the canonical build lacks jemalloc. The canonical Debian WSL source probe returned `/usr/bin/rg: Input/output error`; permission confirmation comes from the primary ToastStunt source, not a new oracle run. Keep nonwizard access. No load test or resource-exhaustion probe was performed.

## Verification

One benign nonwizard call through the registered builtin passed the seven-integer shape check, confirmed Alloc and HeapAlloc agree and do not exceed Sys, and fell within the before/after legacy counter bounds for TotalAlloc, Mallocs, Frees and NumGC. A separate wrong-arity call returned E_ARGS before sampling. The production method takes one batched runtime/metrics read.
