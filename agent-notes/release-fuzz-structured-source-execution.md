# release-fuzz-structured-source-execution

Plan: "resolve the open nightly fuzz issues #2210, #2201 on MongooseMoo/barn before Barn's v1.0.0 release" (team-lead brief)
- [x] Reproduce both records on pre-fix and master builds: `BARN_LEAK_INPUT=<record> BARN_LEAK_OUTPUT=<dir> <vm.test> -test.run '^TestMemorySourceReplay$'`. Done when each has 5 runs per build recorded below.
- [x] Add both records to vm/testdata/memory: `go test ./vm -run '^TestMemorySourceRecords$' -count=3`. Done when all records PASS.
- [x] Failing test then fix for the inconclusive report: `python -m unittest test_memory_check test_fuzz_report`. Done when the new test failed before and all pass after.
- [x] Commit named paths: `git commit`. Done when git log shows the commit.

## Goal

Resolve nightly fuzz issues #2210 and #2201 (target `./vm/FuzzStructuredSourceExecution`, nightly memory check) before Barn v1.0.0. Stop at a local commit on `release/fuzz-structured-source-execution`; no push, PR, comment or issue change.

## State

Done and committed.

- Both issues are one Barn defect: the regexp cache held compiled rmatch() patterns under an entry-count cap only. Fixed by PR #2211 ("Bound the regexp cache by pattern bytes as well as entries", commit 1cae7cbe, merged 2026-12-13). Neither issue's run contained that fix: `git merge-base --is-ancestor 1cae7cbe 71bb91b8` (#2201's commit) and `... 287b9888` (#2210's commit) both exit 1; current master contains it (exit 0).
- Both records added to `vm/testdata/memory/FuzzStructuredSourceExecution/`, which `TestMemorySourceRecords` (`vm/leak_check_test.go:90`) replays on every `go test ./vm`.
- Harness fix for #2201: `scripts/fuzz_report.py` `memory_reports` now puts an inconclusive record's input, portable path and reproduction command into the infrastructure issue, through a new `memory_record` helper shared with confirmed findings. Test: `scripts/test_memory_check.py` `test_inconclusive_replay_report_carries_its_record` (failed before the change with `AssertionError: None != b'go test fuzz v1...'`, passes after).

## Findings

### #2210 (retained growth, record 042fe3d8...)

- Record `042fe3d82acf8f486b88001e3fe08a2abee9b3570768ecbc8dda68f4105d3ca0`, 547 bytes, decoded from the issue's base64 block, sha256 verified.
- Program runs `rmatch("\\\"\t\"", random_bytes(255))`: the pattern argument is a fresh random string each cycle, so every compiled pattern is a new cache entry.
- Replay with `TestMemorySourceReplay`, one fresh process each, test binaries built from the two commits (Windows, this workstation):
  - pre-fix 287b9888: 3 of 5 heap-candidate (e.g. live 1275360 -> 3049976), 2 of 5 healthy.
  - master dcc15779: 5 of 5 healthy (e.g. live 1278280 -> 1483400, not monotonic).

### #2201 (infrastructure: memory replay incomplete, record 04e4625c...)

- Record from artifact 16650341673 of run 49037705340: `.fuzz/memory/FuzzStructuredSourceExecution/04e4625ce2eab8e697ebe65a7eb72b8a583b20bf7c48fed674843789e6a2dc51/input`, 575 bytes, sha256 matches its name.
- Program: `rmatch("\\\"%\"", random_bytes(255))`, the same shape as #2209's record. The first process's heap diff (baseline -> final) puts 524 kB of 1028 kB in `builtinRmatch -> cachedMOORightmostPattern -> compileMOORightmostPattern -> regexp/syntax`. First process live heap 798288 -> 2068176 (heap-candidate); confirm process 798048 -> 2086256, called healthy.
- Replay: pre-fix 287b9888 3 of 5 heap-candidate; master 5 of 5 healthy.
- Why it was filed as "infrastructure": `scripts/memory_check.py:295-296` marks a record whose two processes disagree "inconclusive"; the run verdict is then "incomplete", and `scripts/fuzz_report.py` `memory_reports` filed it through `report()` with no input, so the issue said "Failing input (none recorded)" and "No failing input recorded; inspect the log." although the record was saved and uploaded. That reporting gap is the harness fault fixed here.

## Decisions and why

- No Barn source change: the cause is already fixed on master by #2211; both records are healthy 5/5 there.
- Records go in `vm/testdata/memory/`, not `vm/testdata/fuzz/`: they fail only the retained-heap replay, not the ordinary fuzz target (claude-fix.yml line 163 rule).
- Harness change only reports the record; it keeps the infrastructure kind and the shared infrastructure signature, so issue dedupe and fuzz-explained labelling are unchanged.
- No Toast oracle run: the defect is Go heap retention in Barn's regexp cache; no MOO-visible behaviour is in question.

## Surprises

- The pre-fix leak sits near the detector's limit: `RetentionCandidate` (`internal/leakcheck/replay.go:21-31`) needs more than 1 MiB total growth, and pre-fix runs grow about 1.0-1.8 MB, so 2 of 5 pre-fix processes were "healthy" while still growing in every window. That is why #2201 was inconclusive. The detector threshold is not changed here.

## Tests run

- `python -m unittest test_memory_check test_fuzz_report` (in scripts/): 57 tests OK.
- `go test ./vm -run '^TestMemorySourceRecords$' -count=3 -v`: all four records PASS three times, `ok github.com/MongooseMoo/barn/vm 6.640s`.
- No .go files changed (gofmt/go vet not applicable).

## PR draft

Title: Keep nightly rmatch retention records and name inconclusive memory inputs in fuzz issues

Body:
Issues #2210 and #2201 are the regexp cache retention that #2211 fixed (count-only cap on compiled rmatch() patterns); both nightly runs predate that merge. This adds both records to `vm/testdata/memory/FuzzStructuredSourceExecution/`, where `TestMemorySourceRecords` replays them. On a build of 287b9888 each record was heap-candidate in 3 of 5 fresh processes; on master both were healthy in 5 of 5.

#2201 was filed as an infrastructure failure with no input because one replay process crossed the retained-growth threshold and the other did not. `fuzz_report.py` now puts an inconclusive record's input, its `vm/testdata/memory` path and the `TestMemorySourceReplay` command into that issue.

Checked: `python -m unittest test_memory_check test_fuzz_report` (57 OK, including the new `test_inconclusive_replay_report_carries_its_record`); `go test ./vm -run '^TestMemorySourceRecords$' -count=3` passes.

Fixes #2210
Fixes #2201

## Resume check (2026-12-18, after session restart)

- Worktree clean; commit on branch above origin/master. Re-ran `python -m unittest test_memory_check test_fuzz_report` (57 OK) and `go test ./vm -run '^TestMemorySourceRecords$' -count=1` (ok).

## Next step

Team lead: push and open the PR when ordered.
