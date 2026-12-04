<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify current name scan semantics and reproduce the transaction visibility gap. | Evidence: all three baseline subtests failed with wrong matching IDs and zero coarse boundary crossings.
- [ ] Publish the repair with focused visibility and isolation checks.
- [ ] Preserve pinned Elle evidence, pass CI, merge through the queue and verify issue closure.

# Barn issue 1433

## Goal

Make locate_by_name reflect object changes staged in the calling MOO transaction.

## State

Wave 23 cleared with both peer PRs at 30 successful checks and only the workstation Toast comparison queued. #1435 has a documented oracle-blocked disposition.

`builtins/objects_hierarchy.go:459-484` passes the ordinary live Store scan directly after argument and wizard checks. Unlike other global object scans it bypasses beforeCoarse. `builtins/store_reads.go:58-106` crosses the runtime commit gate and flushes staged topology, including create/recycle. The engine's first crossing validates and publishes the prefix, but a task already holding the gate can have later uncommitted scalar name writes. Preserve that data as an overlay on the coarse scan rather than publishing scalar-only writes solely for the scan.

The maintained ToastStunt source at `src/objects.cc:1100-1142` checks authority and synchronously scans valid object IDs and their current names. The recorded Barn builtin spec specifies ascending results and case flag handling. The fix concerns established same-task visibility, while permission, validity, number ordering, and matching semantics stay intact. Reviewed pinned Elle isolation coverage requirements. Open PR #1582 edits a disjoint republish helper in the store file.

Baseline cases observed no match for a created or renamed matching object and still matched a recycled object. The transaction-aware coarse scan reuses the live scanner and presents the current transaction's name writes without publishing them separately.

## Verification

The create, rename and recycle cases and the denied-caller control passed five times. The rename-only case also checks the staged name stays private when the usual coarse boundary is already held and performs no new publication. The permission control checks that denial does not cross the boundary or flush a staged create.
