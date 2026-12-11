<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify Toast queue usage and time against ordinary staged queues | Evidence: managed Toast passed both checks including admission
- [x] Implement and verify remaining Barn accounting gaps | Evidence: final Barn managed run passed five checks and scheduler race test passed 20 repetitions
- [x] Commit and draft | Evidence: independent branch updated through the #2057 master merge

## Goal

Complete the scheduler usage accounting in #1884 after #2057.

## Oracle

The admitted stock Toast run passed both tests. A disconnected ordinary player's queue reports one future fork at usage -1. In the running fork it reports usage 0 and zero queued background tasks; it returns integer 0 after the queue drains. The first attempt observed the same future state but compared the MOO false token with a YAML boolean. The corrected case compares the MOO value directly before returning the tuple.

Toast moves due tasks to the programmer's queue, activates the queue at the minimum active usage (or zero), and charges the integral wall-clock seconds elapsed in each completed scheduler pass. Its queue falls idle when no task can run. Barn has distinct input lanes and a parallel scheduler, so preserve both scheduling policies while reporting their actual work.

## Baseline and production owners

The exact submitted #2057 code, in a detached verification tree, passed admission and returned E_TYPE on the oracle fixture's first wizard metadata check. The builtin returned scalar 0 instead of a metadata map because it charged the future fork to the task's connected owner rather than its fork activation programmer. Managed logs are `/tmp/barn-1884-usage-baseline.xml` and `/tmp/barn-1884-usage-toast-final.xml`; the scheduled worktree was untouched.

The scheduler's existing ready selection determines when a background queue becomes active. The runtime knows when a selected slice begins admitted work and finishes. The queue tally uses that boundary and excludes admission wait. The final scheduler unit test passed 20 race-enabled repetitions, including continuation credit, idle reset and the second owner's starting position.

The disposable verification tree initially failed to build because copying entire engine files from newer master omitted their new task-quota dependencies. Recreated a combined baseline by merging current master into the detached #2057 verification tree and then applying only scoped changes. The candidate passed all five managed checks, including the previously failing disconnected queue and the prior #2057 connection and reader cases. The live branch remains based on master and does not contain #2057's unpublished commits.

Pinned Elle accepted the candidate's seed-412 list-append and register histories. The healthy task lifecycle schedule passed, and the finished-task-index control was rejected. Histories, logs and manifests are under `/tmp/elle-1884-usage.WWQ4mXbV/checked`. The seed manifest recorded 812 parallel commits, 677 exclusive commits, 14 forks and 481 suspensions.

## Next step

After #2057 merged, integrated through master and applied the verified observer and programmer-count consumer. The final managed branch run passed five checks, including admission and both queue fixtures, with receipt `/tmp/barn-1884-usage-final.xml`. The workflow selects both fixtures.

When input and the background scheduler are active simultaneously, report the larger measured position from their independent schedulers. Exact relative serial usage in that case and forced-input transport backpressure remain distinct from the background scheduler change. The separate #2089 integration preserves its input-lane storage and #2057 observations.

The final fixture also gives a second ordinary player permission to query the disconnected worker and observes a public count of one. The extended stock Toast session passed two checks and the combined Barn session passed five. Their receipts are `/tmp/barn-1884-usage-toast-cross-player.xml` and `/tmp/barn-1884-usage-candidate-cross-player.xml`.

## PR draft

**Title** Report background queue usage and count tasks under their programmer

Report a background queue's usage from the scheduler's ready and admitted-slice boundaries. A delayed fork appears under the programmer who queued it, including for a disconnected player. Usage follows activation, completed work and idle reset. Managed Toast and the combined Barn candidate agreed on the disconnected queue and passed admission. The candidate also passed the existing connection and reader cases.

Refs #1884.
