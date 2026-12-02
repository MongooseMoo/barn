<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair the reported defect. | Evidence: the focused lock-held scan timed out before and passed after.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1443

## Goal

Verify the report and deliver a scoped correction through integration.

## State

`Store.Players` and the direct built-in route reach `StoreTxn.Players`
in `db/store/store_lifecycle.go`. That branch holds the same
`commitMu` that serializes numbered commits throughout the directory
scan. Shared-lock commit publication reserves a future timestamp, and
snapshots pinned to the clock resolve those images through history.
Reuse that read path for the direct scan so normal commits can publish
during it while membership still comes from one timestamp.

## Measurement

Ten alternating runs of `BenchmarkDirectPlayersConcurrentCommit` with
8,192 numbered objects and two logical processors measured median
numbered commit time of 1,265.447 µs before and 4.366 µs after. The
concurrent scan averaged about 13,800 vs 10,500 scans per second from
the median ratios. This workload drives both paths to saturation.
Raw samples are under `G:/barn-sol-campaign/evidence/1443`.

## Next step

Verify pull request checks, including the pinned Elle workflow.
