# Release fuzz: command-line and read-database (#765, #761)

Plan: "resolve the open nightly fuzz issues #765, #761 on MongooseMoo/barn before Barn's v1.0.0 release" (team-lead brief)
- [x] Decode the five recorded inputs into the corpus and check sha256: `base64 -d` then `sha256sum`. Done when every sha256 matches its issue record. Evidence: all five match (table below).
- [x] Reproduce on master: `go test ./command -run 'FuzzCommandLine/(f416f0c388e109cc|511fba08385bb6b6)' -v -count=1` and `go test ./db/format -run 'FuzzReadDatabase/(362a8fa9b317e0c4|0745b90dfe88fd74|3d838565e02dbec7)' -v -count=1`. Done when each result is recorded. Evidence: all PASS.
- [x] Check whether the lanes still fail: `gh run view <id> --repo MongooseMoo/barn --json jobs` over the last 15 fuzz runs, and the issue list for later hang reports. Done when the last failure is located. Evidence: all 15 runs green for both lanes; no hang report since 2026-11-11.
- [x] Run each target's full seed corpus: `go test ./command -run FuzzCommandLine -count=1`, `go test ./db/format -run FuzzReadDatabase -count=1`. Done when both ok. Evidence: both ok.
- [x] Commit the corpus files and this note with named paths: `git add -- <paths>`. Done when `git status --short` shows none of them. | Evidence: committed on release/fuzz-commandline-readdatabase.

## Goal

Resolve open nightly fuzz issues #765 (./command FuzzCommandLine) and #761 (./db/format FuzzReadDatabase) before v1.0.0: reproduce every recorded input on current master, fix Barn or the harness if either is at fault, otherwise record what ended the failures and keep the inputs as seed corpus.

## State

Done. No Barn or harness defect reproduces. The five recorded inputs are added to the seed corpus and pass.

## Findings

Both issues are one cause: the fuzz worker on host barn-compute died with "fuzzing process hung or terminated unexpectedly: exit status 2" while the host was stalled or its shared cgroup memory was exhausted. Kind is "hang", top frames "Unavailable in Go output".

| Issue | Record | Bytes | sha256 matches issue | Result on master (worktree base dcc15779) |
|---|---|---|---|---|
| #765 | command/testdata/fuzz/FuzzCommandLine/f416f0c388e109cc | 2029 | yes | PASS (0.00s) |
| #765 | command/testdata/fuzz/FuzzCommandLine/511fba08385bb6b6 | 2029 | yes | PASS (0.00s) |
| #761 | db/format/testdata/fuzz/FuzzReadDatabase/362a8fa9b317e0c4 | 933 | yes | PASS (0.00s) |
| #761 | db/format/testdata/fuzz/FuzzReadDatabase/0745b90dfe88fd74 | 7977 | yes | PASS (0.00s) |
| #761 | db/format/testdata/fuzz/FuzzReadDatabase/3d838565e02dbec7 | 4641 | yes | PASS (0.00s) |

Commands: `go test ./command -run 'FuzzCommandLine/(f416f0c388e109cc|511fba08385bb6b6)' -v -count=1` and `go test ./db/format -run 'FuzzReadDatabase/(362a8fa9b317e0c4|0745b90dfe88fd74|3d838565e02dbec7)' -v -count=1`, both ok. Full seed corpus of each target (`-run FuzzCommandLine`, `-run FuzzReadDatabase`) ok.

Why it is infrastructure, not Barn (evidence already on the issues and in agent-notes/sol-dec10-765.md):
- Run 42993955078 (#761 first report): four unrelated fuzz lanes on barn-compute (FuzzReadDatabase, FuzzParseHTTPChunkedBody, FuzzTCPReadInput, FuzzCommandLine) collapsed from 12k-29k execs/sec to under 25 within three seconds at 10:30 UTC and recovered together; the FuzzReadDatabase worker died inside that window.
- Runs 43062378082 and 43087028220: the command and database lanes slowed at the same UTC seconds (18:05:09; 20:49:19; 20:55:07). In 43087028220 the guest kernel logged CONSTRAINT_MEMCG on the shared barn-fuzz.slice at 21:07:16 and killed slot 4 format.test (sol-dec10-765.md, "Historical host telemetry").
- Each recorded input runs in milliseconds; the earlier investigations found no superlinear path and no state growth in either fuzz body.

What ended it: no hang in either target has been reported since 2026-11-11 (the fuzz report keys issues on target|kind|top frames, scripts/fuzz_report.py:147, and posts repeats on the open issue; the last report on #761/#765 is run 43087028220 of 2026-11-11; every later FuzzReadDatabase issue, #814 to #1599, is a different kind: failed check or panic). Infrastructure changes landed after: #776 (workers per lane 6 to 4), guest grown 16 to 32 GiB on 2026-11-12, #807 (per-listener memory limit), #858 (fuzz temp files on tmpfs), #1659 (free-page reporting), #2123 (runner pressure capture on these two lanes, scripts/memory_check.py --observe-runner, .github/workflows/fuzz.yml:175-176). Both lanes passed in all 15 fuzz workflow runs from 49129562898 (2026-12-13) to 50348422128 (2026-12-18). The host stall of the first window (no OOM recorded) has no established cause; no single commit can be named as its fix.

## Decisions and why

- No Barn source change: neither input reproduces and both fuzz bodies are fast on them; the brief forbids inventing a change.
- No harness change: the harness already captures runner pressure for these lanes (#2123); the lanes have been green for every run checked. Adding classification machinery has no shown current problem.
- No conformance test: no behaviour discovery.

## Surprises

- command/testdata/fuzz/FuzzCommandLine did not exist; seeds were only in command/fuzz_test.go. The two new files create it.

## Next step

Resumed 2026-12-18 after restart: commit present on branch, worktree clean; both seed corpora re-run at HEAD, ok.


None in Barn. The lead may close #761 and #765 with the PR below.

## PR draft

Title: Keep the #761 and #765 fuzz hang inputs as seed corpus

Body:
Adds the five inputs recorded by the nightly fuzz hang reports to the seed corpus of FuzzCommandLine (f416f0c388e109cc, 511fba08385bb6b6) and FuzzReadDatabase (362a8fa9b317e0c4, 0745b90dfe88fd74, 3d838565e02dbec7). Each file's sha256 matches its issue record.

Checked: every input passes on master in under 10 ms, and the full seed corpus of both targets passes. The reported failures were worker deaths during host-wide stalls and a shared-cgroup memory kill on barn-compute (evidence on both issues and in agent-notes/sol-dec10-765.md). No hang has been reported for either target since 2026-11-11, after the fuzz runner capacity and memory-limit changes (#776, #807, #858, #1659) and pressure capture (#2123); both lanes passed in all 15 fuzz runs from 2026-12-13 to 2026-12-18.

Fixes #761
Fixes #765

## Seed inputs removed (team lead, 2026-12-18)

CI's fuzz red-green check (scripts/fuzz_red_green.py:46-47) requires every input added under testdata/fuzz/ to fail on the base commit. These inputs pass on master, because master already fixed their bugs, so the check failed on PR #2371. They are removed from this branch: 511fba08385bb6b6, f416f0c388e109cc, 0745b90dfe88fd74, 362a8fa9b317e0c4, 3d838565e02dbec7. The evidence above (bisect results, replays at the reported commits) stands without them.
