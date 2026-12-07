<!-- codex-stop: 01a24dd8-9a94-7533-9517-13ae54a1424f -->
- [x] Diagnose the checkpoint comparator memory failure using the failed merge-queue job and comparator source. | Evidence: Compare was cancelled in job 146332013161, and the guest kernel killed its Python process at 11652648 KiB anonymous RSS.
- [x] Fix the comparator while preserving comparison coverage and fixture privacy. | Evidence: 25 checkpoint comparator tests and 10 shared parser and harness tests passed, including multiline and missing records and the counts-only failure report.
- [ ] Verify the fix with focused tests and the existing fixture on the reported runner hardware.
- [x] Prepare the fix and draft PR body for local commit. | Evidence: git diff --check exited 0 and the PR body is below.

# Barn checkpoint comparator memory

## Goal

Keep the Toast/Barn Mongoose checkpoint comparison within the existing runner's memory while preserving the comparisons and private fixture location.

## State

GitHub job 146332013161 finished with failure after its Compare step was cancelled at 01:29:22 UTC. The barn-ci-04 kernel logged `Out of memory: Killed process 1272263 (python3) ... anon-rss:11652648kB` at 01:29:21 UTC. The guest reports 11973 MiB RAM and 0 swap.

## Decisions

The old comparator captured complete engine output, formatted each transcript as another complete string, and retained every parsed result from both engines. The updated comparator redirects walk output to private per-lane files and compares one record pair at a time using the same per-record comparison. The database mode accumulates mismatch counts, and the generated-world mode retains the existing detailed findings.

## Surprises

The failed job's post-step cleanup was skipped. The coordinator also reports that job 146335098542 on barn-ci-05 exited 137 after its Python process was killed at 11635932 KiB anonymous RSS.

## Verification

- Checkpoint comparator tests: 25 passed. Shared parser and benchmark harness tests: 10 passed.
- Streaming parser parity against the previous result parser: 10,000 of 10,000 generated transcripts matched.
- The pinned fixture and three changed scripts passed SHA-256 verification on barn-ci-04, and the fixture comparison started in a private scope with `MemoryMax=5368709120`. The guest reported no active Actions worker at launch.

## Next step

Collect the complete comparison report and process memory measurements from barn-ci-04. The parent thread publishes the fix and owns its queue entry.

## PR body

The Mongoose checkpoint comparison streams each engine's walk to files in the private case directory, then compares one pair of logical records at a time. It retains database-mode mismatch counts and keeps detailed mismatch records for generated worlds.

The fix addresses the comparator OOM that ejected #1983. The guest kernel measured 11,652,648 KiB of anonymous RSS for the old Python process.

The 25 comparator tests and 10 shared parser and harness tests passed. The regression covers multiline and missing records, generated-world diagnostics, and the private database's counts-only report. The new and previous result parsers agreed on 10,000 generated transcripts.
