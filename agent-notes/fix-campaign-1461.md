<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify the reported gauge registration race and server retention. | Evidence: metrics/metrics.go looks up and publishes separately, and the process-wide expvar.Func captures the first LoadDatabase readers.
- [x] Publish the independent repair with focused coverage. | Evidence: GitHub PR #1558, with both targeted tests passing ten times each.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1461

## Goal

Prevent concurrent gauge registration from panicking and tie gauge readers to the server lifecycle.

## State

The controller reported a merge conflict after #1569 landed. The resolution calls master's `ConnectionCount()` from the weak server-owner callback, keeping the lower-allocation count and server collection behavior. Open PR #1652 changes the same gauge ownership area, while #1645 adds unrelated log-reopen configuration in the same file.

Wave 13 prerequisite verified. All three PRs reached 30 successful checks with only workstation Toast pending. Eight workstation runners were offline.

`server/server.go:146-168` publishes readers from every LoadDatabase, including load-only callers. `metrics/metrics.go:42-46` permits two registrations to pass the same empty lookup and sends both to expvar.Publish, which rejects duplicates. The first reader also remains globally reachable, and later readers are discarded. No open PR touches metrics/metrics.go or server/server.go at the wave boundary.

## Decisions and evidence

The metrics registry serializes publication and atomically replaces the reader of an existing gauge. Server gauges register once and resolve one weak reference to the most recently successful LoadDatabase. The reference covers the gauge set and permits collection even for callers that load without starting or replacing a server. The gauge reports zero after collection.

The two focused tests each passed ten iterations. They check concurrent registration plus live replacement, then two server gauge owners and collection of the latest owner. Full CI runs on the PR.

Initial Build & unit tests annotated metrics/gauge_test.go with "result of (expvar.Var).String call not used". The concurrent read now checks the returned numeric value against the range of installed readers.
