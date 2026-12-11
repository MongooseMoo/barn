<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify issue metrics and coverage of merged and pending changes | Evidence: original checkpoint runs on Windows and Linux, three complete Linux GC settings, source and existing PR trace.
- [x] Fix measured gaps or record proven acceptance with raw evidence | Evidence: paired allocation profile, repeated dispatch benchmark, final 16-player candidate, race tests and pinned Elle.

## Goal

Resolve the remaining allocation, history retention, sweep pause, and harness reporting work in #461.

## State

The earlier #1790 experiment used the October checkpoint and compared three GC settings, then measured the landed numbered-history fix draining cold entries to zero. #577 changed deferred GC from admission pause to a VM checkpoint handshake. #463 repaired sound-catalog setup, and #395 and #1682 resolved different causes of terminal acknowledgement stalls. The original-fixture 240-second Windows verification is active.

## Decisions and why

The pending #2072 reduces history-maintenance cost, and #2075 shares untouched publication facets. This follow-up leaves those owners alone. The same-fixture network transport comparison remains tracked in #265, where both engines and both player levels are required.

The in-process harness measured allocation totals during the command window, but its heap profile only represented the entire process, including loading and warmup. When profiling is requested, capture paired heap profiles around each measured level in addition to the existing final snapshot. Report the existing claimed-sweep service counter separately from admission waits. The counter covers neither the rendezvous nor root collection, so it does not estimate per-command pauses.

## Surprises

The original October checkpoint and the catalog used by #1790 are both available. The Windows run uses the current workflow-pinned sound catalog, so the same-catalog historical Linux run remains the comparison for #1790.

The Windows 240-second run found zero history entries, zero readers, zero floor lag, zero uncaught commands and no `say`/`home` failures. It failed terminal validity with 22 unsettled `look` commands. Captured tasks were running with active leases through the same crowded-room `look_self` path documented by #1675, which previously reduced but did not eliminate the underlying work. The raw cohort is retained privately and its goodput is excluded from acceptance.

The invalid cohort's profile still identifies where it allocated. `storeVerbMemoUse` accounted for 6.60% flat, `CheckpointForRetry` for 2.16% cumulative, and `republishForMutation` for 0.00034% cumulative. The verb memo already transfers map storage to a subsequent slice, but normal invalidation and capacity rollover discard it. The active #2073 uses adjacent call-site code and leaves this allocation owner in place.

The first matched-catalog Linux cohort passed with 2,274 completed commands and zero failed or unsettled at GOGC 400. Its paired allocation profile attributed 3.27% flat to `storeVerbMemoUse`, 0.88% cumulative to retry checkpointing, and 0.0044% cumulative to deep read cloning. The largest flat source was `vm/op_index.go:276`, allocation of the changed string during range assignment, at 26.36%. The list replacement line accounted for 1.50 MiB in the same profile, so the profile does not validate the list hypothesis in #1295. Open #2066 addresses character-count rescans on the string path. This branch keeps the private verb-record map's bounded backing through invalidation and transfers it empty across slices. No lookup result, mark, generation or read dependency transfers.

Three focused writing-slice samples gave median 43,798 to 23,643 ns and 21,782 to 2,649 bytes per slice, with 28 to 17 allocations. The control that populates a fresh read-only memo used 29,120 bytes and 35 allocations on both builds. The focused store suite passed (`ok github.com/MongooseMoo/barn/db/store 0.244s`).

All three baseline 60-second Linux cohorts finished with zero failed or unsettled commands, zero uncaught errors, zero readers and zero numbered history after forced GC. GOGC 400/200/100 completed 2,274/3,530/2,634 commands. Median memory held from the OS was 2,354/1,528/996 MiB and measured GC CPU share was 8.4%/12.1%/20.8%. Deferred sweep service totaled 4.94/3.12/3.00 seconds respectively. These are three separate cohorts and do not establish a throughput ordering or attribute individual command waits to sweeps.

The full store race package and focused engine maintenance and terminal-completion race tests passed (`19.446s` and `1.342s`). Pinned Elle accepted healthy seed 412 in both models and all three held histories. The seed recorded 398 verb-memo uses and 320 reparent operations. The held history observed eight prunes and two refused renewals. Verb-memo, hot-memo and hot-map-after-pruning controls rejected their faulty histories. Raw artifacts are retained privately in `.tmp/issue-461/` and `/tmp/barn-elle-461-followup` in Debian.

At matched GOGC 400 the candidate completed 4,221 commands with zero failed, unsettled or uncaught commands and zero retained numbered history. The baseline's memo-hit recording site accounted for 370.87 MiB and 3.27% flat of its allocation window. The candidate's unified recording site accounted for 192.28 MiB and 1.10% flat, despite the larger cohort. The baseline and candidate each had one timed cohort, so the focused repeated benchmark supports the timing claim. Dry merges with #2072, #2075, #2073 and updated master all succeeded.

## Next step

Coordinator publication. Keep #461 open for the Windows `look` deadline outcome and per-command pause attribution. The same-fixture TCP comparison belongs to #265. The candidate result establishes a smaller allocation source and reliable Linux terminal completion on the tested fixture.

## PR draft

Reuse verb memo storage across slices and report workload allocation windows

Clear obsolete verb records while keeping their bounded map for later lookups and the next slice. The next slice starts with an empty map and its own validation state. The focused writing-slice benchmark used 17 allocations and 2.65 KB per slice, down from 28 and 21.78 KB.

The in-process workload harness can now subtract allocation profiles at the start and end of each command window. It reports time spent servicing claimed deferred GC batches separately from admission waits. All three 16-player Linux GC settings on the original fixture finished with zero failed or unsettled commands and zero retained numbered history.

The 16-player GOGC 400 candidate settled all 4,221 commands. The paired profile attributed 1.10% of allocation samples to the unified verb-record writer, compared with 3.27% at the baseline's memo-hit writer.

The store and focused engine race suites passed. Pinned Elle accepted the healthy seeded and held histories and rejected the faulty memo and pruning histories.

Refs #461.
