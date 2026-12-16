<!-- codex-stop: 01a27fe7-4340-7cf1-89ad-b709f00a2524 -->
- [x] Trace timeouts through task execution and completion. | Evidence: The earlier command 748 spent 56.29 seconds and ended with E_MAXREC at frame_depth after 26 recursive settle_heat calls. In the later cohort task 2136429379 also lost more than a million ticks before returning after 113, 134, 155 and 176 ticks on successive retries.
- [x] Verify a supported fix or document remaining evidence. | Evidence: The four-worker reproduction dropped from two full million-tick losses to one. The existing command-budget controls and both pinned Elle models passed.

# Goal

Identify why the paired Mongoose load produced output without completing commands and why home ran for over 100 seconds.

# State

In paired1733, task 2136435338 logged 19 home slices, 17 failed attempts spending 21567082 ticks and 59527 ms. Task 2136435972 logged 11 home slices, 10 failures spending 14532579 ticks and 29644 ms. Commands 1671, 1703 and 1793 produced output then logged input_finished about ten seconds later, without terminal completion.

# Decisions and why

The existing retry budget applies anew on each slice. A command whose expensive loss is followed by a short gated retry ending in suspend(0) now takes the gate once on its immediate resume. Only a command still tracking input handoff qualifies. There is no lock across suspension, no change to task budgets and no second protected continuation without another expensive loss.

# Surprises

The first attempt frequently used over a million ticks and the gated retry only hundreds. engine/task_runtime.go:382 resets retry VM ticks to the current slice entry. The earlier capture does not explain the gap. All 1195 threaded completions reported accepted. Two of the three single-slice commands had accepted SQL completions before their last slice ended. The ten second handoff in engine/task_runtime.go:966 releases the input worker independently of task completion.

The raw command 748 traceback enters #2700:settle_heat at line 58 through 26 instances of line 28. In the paired checkpoint, #2700:117 lines 17–28 explicitly suspend and recurse if outstanding work has fewer than four million ticks or four seconds left and no outer settlement owns the room. Each recursive caller adds work at lines 20–25. The gated retry publishes this short yield and the next slice loses protection. In latest1733 the unfinished #249 home command discarded 70191067 of 78294062 ticks in 37 slices. Its companion say command by #1143 stopped after one 1351961-tick slice, as in paired1733. A transport timeout alone cannot identify which of these happened.

# Verification

The paired #82 server options contain fg_ticks 5000000, bg_ticks 10000000, fg_seconds 5 and bg_seconds 5. Task CPU spending survives a failed attempt. Only a fresh slice resets it. The logs provide wall times, so they cannot quantify CPU remaining at the check.

The pinned Elle 0.1.11 checksum passed. Seeds 412, 395 and 396 returned true for list-append and rw-register, each with 481 suspend and 2 reserved-retry hits. Both split-slice-prefix-unvalidated and mocc-skip-locked-validation returned false as expected. Histories and evidence remain in WSL Debian under /tmp/elle-mongoose-timeouts-1216.

TestCommandExpensiveLossFollowedByImmediateYield originally recorded protected=[false false true false] retries=2 ticks=[1000007 1000004 1000004 1]. With the change it requires one retry and protection only on the next immediate continuation, then checks the return value and committed property. Three repetitions including the expensive optimistic, million-tick and sustained-retry controls passed in 1.628 s.

# Next step

Compare player replies and gate waits on the same checkpoint. Timing out after a single accepted SQL completion is still unexplained by the logs. Check whether it recurs after preventing the home retry loop.
