<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Reproduce the matched 16-player profile and measure inclusive and maintenance costs | Evidence: the unrounded profile unions, sample denominators, settled commands, and runtime errors are recorded below.
- [x] Remove redundant proof stores and preserve frame root ownership | Evidence: added inherited roots regression and focused frame race tests passed.
- [x] Verify candidate conformance and include the repair in the branch commit | Evidence: managed Barn reported 157 passed, including capability admission.

## Goal

Resolve #275 against the #267 player workload and its CPU denominator.

## State

Independent worktree from origin/master.

#1772 is merged. The prior 1.048% result charges the union of samples
containing frame return collection or either proof-maintenance function.
Use that production CPU profile denominator rather than a percentage of
VM-only samples or an additive sum of nested costs.

The rerun uses #267's pinned December fixture and sound catalog with both
SHA-256 values checked, 16 players, GOMAXPROCS 16, GOGC 400, 30-second
warmup and measurement windows, and a 60-second completion timeout. The
first executable launch parsed the unquoted PowerShell test flag as
`-test` and stopped before loading. The corrected run passes the flags as
literal strings and writes to a fresh per-run file sandbox.

The December-fixture capture measured a matched union of 4.14 / 466.66
sampled CPU seconds (0.887155531%). It settled 3,969 out of 3,969 commands,
but the runtime-wide exception counter advanced by 120 during the measured
window and the abort rate was 7.75%. This confounded profile remains in
the evidence directory. It cannot establish closure.

The first run using #267's exact Linux timing (2 s warmup, 8 s measurement)
settled 3,307 commands with zero failures, uncaught runtime exceptions, or unsettled
commands. The union was 2.15 / 220.72 sampled CPU seconds (0.974084813%),
including 0.13 seconds of proof maintenance. Managed Barn's packaged GC, WAIF, and anonymous
selection with capability admission recorded 157 tests and zero failures,
errors, or skips.

Run two settled all 1,004 commands but counted 70 runtime exceptions. Its
1.176519846% diagnostic result is preserved. Run three settled all 1,839
commands but counted 68 runtime exceptions, with a 1.032247409% union.
The harness counts those exceptions from the runtime's global counter;
saved traceback lines identify forked `handle_uncaught_error` tasks with
`E_FLOAT` in `count_flood`. The foreground failure counter was separately
zero. Both ratios above the gate are retained and the results are sensitive
to ambient workload.
The clean #2073 projection passed focused VM, engine, and type race tests.
The first valid sample and the historical profile both charge
`noteFinalizationRoot`. The candidate avoids storing the existing proof
back on every scalar argument, receiver, and inherited command value, and
keeps proof invalidation sticky across later scalar updates.

The first candidate settled 2,744 commands with zero foreground failures,
unsettled commands, or runtime exceptions. The union was 2.05 / 224.16 CPU
seconds (0.914525339%), including 0.09 s of maintenance. The directly
changed helper fell from 0.09 to 0.05 sampled CPU seconds. Goodput was
337/s candidate versus 410/s in the clean master sample. This is evidence
for the CPU-share gate and the maintenance change, not a throughput win.
Concurrent build and test activity was present during the baseline
series. No launch-time machine load was recorded, so the historical load
cannot be reconstructed from those profiles. The second candidate cohort
settled 2,183/2,183 with zero foreground failures or unsettled commands.
Its runtime-wide exception counter advanced by 93. The union was 2.64 /
283.17 CPU seconds (0.932302151%). The load sampled during this cohort was
9.77, 9.31, and 9.23 at the one-, five-, and fifteen-minute scales.

The #2073 integration with the candidate merged without conflicts and
focused race tests reported `ok` for VM, engine, and types. The selection
covered independent root drains, pooled frame initialization, pass command
variables, argument ownership across suspension, nested finally roots,
deferred GC and explicit GC across sibling suspension. The in-process
capture did not change the task's suspension, retry or publication path.
The exact candidate managed selection reported 157 passed with zero
failures, errors, and skips in `.tmp/275/gc-candidate.xml`.

## Raw evidence

Profiles and per-run logs stay under `.tmp/275`, with `profile_union.py`
summing integer nanoseconds once per matching sample. Clean master
`fixture-1` SHA-256 is
`33f68e201f0f4d5cef06dc4673898d491932283e9e7147f856f7b30e77836c6d`.
Clean candidate `candidate-1` SHA-256 is
`6eb97523e822ba9459a2dd1a616977befbfa2093dc8babaf0c27f13892d3e6ce`.
The Linux test binaries and both invalid and clean cohorts remain in
the same directory. The follow-up does not establish a throughput gain.

## Pull request draft

Avoid rewriting the nonlocal finalization proof for scalar values

Only candidate roots invalidate the frame's nonlocal proof. Keep the
proof invalidated through scalar updates and collect inherited roots on
pop. On the 16-player pinned Mongoose fixture, the clean candidate spent
2.05 of 224.16 CPU seconds in frame collection and its proof maintenance
(0.914525339%). The clean master sample spent 2.15 of 220.72 seconds.

Refs #275
