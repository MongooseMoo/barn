<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify the queued display gap | Evidence: exact managed Toast case and local two-checkpoint baseline
- [x] Verify the display change and prepare the PR draft | Evidence: ten race-enabled repeats and body draft in the evidence directory
- [ ] Verify published checks

# Issue 1119

Follow-up: verify dependency ancestry and admit the existing fork-gated managed rows on this branch.

Hosted follow-up verifies the exact published amended run against the original 63 fork/forking skips, including the four individually tracked cases.

Integration follow-up checks combined profile conditions, independent branch composition, and published reading-task oracle coverage.

Both published heads compose with a clean merge tree. The pinned suite's seven files mentioning OUTBOUND_NETWORK or named_log_file declare no fork/forking feature requirement. The named-log requirements are in signals_log_rotation and signals_user_hooks; the four off-only cases are in the targeted network files. There are zero identified joint-gated rows. The combined tree keeps declarations in the manifest and both operator-named log behavior and separate outbound-disabled session from #1645.

The exact suite has reading-state tests for resume rejection, queued variable observation, blocked-read checkpoint restart, and an HTTP reader permission case. Those do not exercise successful kill followed by queue omission in the same task for a reading entry. The archived official Toast #268 evidence proves forked and suspended same-task omission and the simultaneous exec case. No exact reading omission row was located.

The CI follow-up runs an extra packaged session containing only the two #1121 rows and canonical capability admission under the two already-running CPU workers on shard 3. It keeps all 20 #423 runs. It records before and after load and the available CPU count, and uploads JUnit and admission separately. The scope does not assert equivalence to historical load 26.9/8 CPUs. Workflow lint passed and the follow-up still composes without conflicts with the current named-log/outbound branch.

The pinned Toast source's do_resume enqueues the task and returns; run_ready_tasks tries an input task before a background task for a selected queue. Barn's resumeLocked likewise marks the task queued and signals its scheduler, while the resumed slice commits property writes separately. Thus a successful resume does not itself promise publication; a reading task can see the initial empty list before the resumed one publishes. A controlled pause before publication could demonstrate that permitted order independently of load, but it could not establish the historical run's interleaving. The old observed E_RANGE is consistent with that order; the exact old snapshot of the list at that instant is unrecorded. The pinned suite checks the same list contents while polling for publication.

Amended hosted run 46724415369 job 142918442344 completed the ordinary shard and all 20 issue-423 repeats. The loaded focused session ran with four CPUs, before load 0.86/0.46/0.20 and after 1.19/0.56/0.23. Admission passed. Both exact #1121 rows failed E_RANGE in their result-read step. Raw XML, admission JSON and load text, alongside the normal shard receipt, are archived in `evidence/issue-1119/loaded-1e1d8e10`. This is a real failure despite the polling declarations and a much lower sampled load than the original issue.

Downloaded original-head same-branch run 46700737977 to `evidence/issue-1119/fork-profile-before`. Its JUnit has exactly 53 `fork` and 10 `forking` skips, plus 30 64-bit-incompatible, 19 named-log and four outbound-on-incompatible rows. Amended run 46719279619 reports the expected exact head and was queued at first check. #1120 also requires Toast-passing coverage of forked, suspended, reading and exec-blocked queue entries. #1121 expressly requires a diagnosed cause and both tests passing on Barn under high load.

Archived upstream #268 run 45539533048's 64-bit outbound-on Toast JUnit. The managed run passes the exact forked and suspended same-task queue rows and the exec simultaneous case. #268 adds only the forked/suspended tests. This receipt did not identify a same-task reading-state queue row, leaving separate #1120 acceptance evidence outstanding. The baseline comparison script joins exact classname and name, preserving missing/duplicate/failure/skipped distinctions instead of counting a changed skip reason as a pass. Baseline self-check returned 53+10 and all four admission rows passed.

Amended shard 4 passed and was archived. Its admission row passed and its quota-only selection includes none of the 63 fork rows. Await shards 1–3 for the actual admission comparison.

Shard 3 passed, including admission and its 20 previously gated fork rows. None of the four individually tracked cases is in its selection. Its visible loadavg command belongs to the separate issue-423 repeat and cannot establish ambient load for the fork rows.

Shard 2 passed all 33 baseline-gated rows in its selection, including the delayed-fork row and both suspended-VM resume rows. The archived shard 2 log has no load-average report, so these are ordinary managed passes. Shard 1 still owes the simultaneous exec case and ten other baseline rows.

Shard 1 passed its ten previously gated rows, including the simultaneous exec case. All four saved admission JSONs have four passed probes and bind to the same exact run context. Merged conformance job 142913892999 passed. The verified parent of the checked synthetic merge is this exact published head. The exact merged JUnit comparison reports 63 passed, zero other outcomes among previously gated rows; four admission rows passed. The baseline's 30 64-bit-incompatible, 19 named-log, and four outbound-on-incompatible skips remain unchanged. Raw reports and `fork-profile-exact-comparison.json` are under `G:/barn-sol-campaign/evidence/issue-1119`.

All four original gating failures now pass in ordinary Barn CI. #1120 still lacks discovered Toast same-task queue coverage for a reading-state entry. #1121 still lacks measured high-load Barn evidence and a definitive scheduler-order cause. Neither relevant amended shard log reported load. #1119's managed first-restart display is verified; the prior separate second-restart exact Toast oracle gap remains. #1112's fork-profile requirement is now verified on this PR head, with the named-log coverage still separate.

Git confirms merged Barn #1128 is already an ancestor. The exact conformance pin is 398 commits ahead of upstream #196, with none behind and that PR's merge as the merge base. The prior staged-kill visibility and poll-for-resume changes are therefore already present. #1643 itself supplies the remaining queue display correction. The separate #1626 and Toast second-restart concern address durable source origins, distinct from the currently gated queue display assertion.

Declare both aliases based on parsing ordinary unnamed and named fork statements, keeping the existing manifest builtin and listener gates unchanged. Presence with both default and empty registries and the production queued restart test passed three race runs. Previous JUnit records the exact four rows skipped exclusively for fork/forking. Hosted follow-up must compare each new shard and the merged report for those row verdicts, other newly admitted cases and unchanged skip controls. No external suite or host change.

## Goal

Verify the queued line for a delayed fork restored from checkpoint while preserving its source header and runtime locations.

## State

The exact delayed-fork case passed all three Toast profiles in managed suite runs 44958382522 and 46431540166. Its first-restart queue assertion expects line 1 after a live fork reported line 6. The corresponding Barn diagnostic reported 6 after restart; current Barn proof run 46683530123 skips the gated case with `Requires feature: fork`. The restored task's synthetic activation reports the saved source line to `queued_tasks()`, while its actual compiled VM needs that source origin for executed locations. Before the patch, the focused two-checkpoint Barn fixture reported line 3 at both reads after restart. Both headers and the eventual `E_TYPE` traceback on line 4 were already correct.

## Decisions and why

Use a normal MOO delayed fork, production checkpoint writer and production load path. For a queued, unstarted source-restored fork, display line 1 in the task row. The live fork still lists its enclosing source line. The fixture now verifies line 1 after two real Barn checkpoint/restart cycles, both saved headers remain 3, and the eventual `E_TYPE` traceback remains at actual source line 4. The focused ten-repeat race run printed `ok github.com/MongooseMoo/barn/engine 8.657s`.

## Surprises

Open #1626 adjusts source header persistence and the re-save of a fork with a later first emitted instruction. The queued-list display can be repaired independently through the production source-restored `ForkInfo.Body == nil` representation. A new live fork must have a valid nonnil compiled body. Keep the display case confined to queued forks before execution.

## Next step

The ordinary loaded pass measured loadavg 0.84 on four CPUs. The saturation follow-up binds the two existing workers and only the focused session to one common allowed CPU on GitHub-hosted runners, after all twenty original #423 sessions finish. It records measured per-worker CPU-time deltas, affinity, and ambient load. The unchanged session still runs on other configured runners. `actionlint` and `git diff --check` passed. Keep the original host-wide 26.9/8 receipt distinct.

Fixed-head hosted shard 3 job 142927767277 passed the same loaded selector. The JUnit records `tests=3 failures=0 errors=0 skipped=0`: admission (0.115 s), exact frames/locals/continuation/typed map row (0.214 s), exact WAIF row (0.211 s). Four admission probes passed and all twenty unchanged #423 sessions recorded two passes each. Four available CPUs and two live workflow workers, loadavg 0.84/0.39/0.16 before and after. This is a measured loaded pass and the deterministic diagnosis, with the original issue's substantially higher historical load still untested. Raw output is in `G:/barn-sol-campaign/evidence/issue-1119/loaded-75926d38`. The admission context's GitHub test merge includes the repair as its second parent. Pinned Elle run 46726994505 completed successful, with all three raw evidence archives saved under `G:/barn-sol-campaign/evidence/issue-1119/elle-46726994505`.

The exact fixed regression passed ten additional repetitions under the Go race detector (`ok github.com/MongooseMoo/barn/engine 5.121s`).

An independent test-authored in-process fixture checked both the original value shapes, a map and a WAIF. The committed row, snapshot, native database and restored task all contained the typed value before scheduler admission; the old deadline path changed both to zero and both ended in `E_TYPE`. On the fixed scheduler both cases retained the value and published the expected results following dispatch. Ten repetitions under the race detector passed (`ok github.com/MongooseMoo/barn/engine 12.543s`). Raw logs are in `G:/barn-sol-campaign/evidence/issue-1121`.

The same failing-head hosted run's ordinary shard 2 passed both exact rows and admission; its artifact 15527769561 is preserved beside the loaded failure. The packaged launcher supplies the same Test.db, startup directory, profile manifest and configuration; the loaded session narrows selection to the audit file and the two rows plus admission. A canary in the same loaded session supplied the existing four probe results. The checkpoint-before-child-dispatch ordering is sufficient to explain the failure independently of CPU load. It does not identify which order ordinary CI happened to take or establish the same physical load as the original report.

Toast's oldest no-value suspended header form uses a newline after its ID and defaults the wake value to zero. Barn already rejects that two-field header in `readSuspendedTask` before restore. This change does not alter reader support. Existing timer snapshots use encoded zero; the new test controls for a fresh ordinary timer after a typed resumed value. Exact fixed-head checks are tracked under CI 46726995097, Elle 46726994505 and Jepsen 46726994483.

Cause confirmed in source: the native checkpoint header has no Barn ready flag, so `loadSuspendedTask` restores a saved ready native VM as a timed wait with its saved `WakeValue`; `scheduler.Ready` replaced that value with integer zero when the deadline arrived. Pinned Toast `src/tasks.cc` saves the value and supplies it to the VM when the waiting task runs. The fix preserves the loaded value at deadline and initializes new timed suspensions to zero. The focused production-path test captured a committed resume before dispatch, confirmed native write and read retained its value, and failed before the fix with `wake value after timed admission = 0, want "saved resume value"`. After the fix it passed five repetitions, including an ordinary subsequent timeout returning 0. The existing native restart and early-resume controls passed three repetitions. Re-run the identical hosted loaded selector and retain the exact JUnit, admission and load evidence.

Loaded managed shard 3 job 142918442344 admitted the profile and passed all twenty #423 runs. The focused #1121 receipt is 2 failed, 1 passed. It measured four CPUs and loadavg 0.86 before, 1.19 after. The archived test-owned server traces show that both children did run after restart: task 54 threw `E_TYPE` indexing its resumed value as a map, and task 264 threw `E_TYPE` setting a property on its resumed WAIF. The later property reads saw `E_RANGE` because neither child completed its assignment. Next, trace where both typed wake values are lost, preserve the exact focused selector, and verify the correction at the production restore path.

Publish the verified display repair as a partial outcome. Toast #110 records a different path where a restored fork runs and suspends before its next checkpoint. Its queued-fork comment infers second-save header 1 from the cache lookup; neither current managed row nor the comment is an exact second queued checkpoint experiment. Do not apply that inferred write behavior to Barn's saved source origin. #1626 preserves the real header; this patch only changes the displayed row. #1121 and #1120 still lack complete current admitted Barn receipts, and #1112's `fork` admission remains outstanding.

#1643 hosted CI 46700737977, Elle 46700738204 and Jepsen 46700737414 show success. Exact-tree pass markers 15516318185 and 15518156504 and the corresponding raw artifacts were downloaded to `G:/barn-sol-campaign/evidence/issue-1119`. The PR has 30 successful checks; workstation Toast job 142834919831 is queued. These checks leave the issue's remaining managed fork-profile and second-restart oracle scope open.
