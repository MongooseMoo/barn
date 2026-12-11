# Mongoose conflict census comparison audit

## Available cohorts

The historical census and the timing comparison answer different questions.
The 06:46 tracked arm completed 1,355/1,355 commands at one player and
2,199/2,199 at 16 players, with zero failed or unsettled commands. Its
16-player census recorded 10,908 losing commits. The same archive's
untracked arm failed before measurement with `E_INVIND` during home repair.
The previous quiet comparison produced 40 rejected preflight windows and
no measured arm. The final sample was 41.10% mean Windows CPU and 49.81%
peak. There is no eligible tracked/untracked pair in those records.

The 08:35 archive completed 1,671/1,671 and 12,968/12,968 with 5,736 losing
commits at 16 players. It contains later world changes. #1682's comparison
used the 06:46 archive and changed fork admission, and its three 16-player
baseline arms had 8, 13 and 11 failures. #1904's 06:46 result was a focused
read-heavy eval. Its alternating mixed workload used the December 6 archive
and changed slice reuse, validation and error handling. Those results
document mechanisms and do not supply a recording-overhead comparison.

## Census interpretation and existing checks

`StoreTxn.lostValidation` counts one losing transaction across repeat
validation boundaries. Each typed mismatch increments its row, and `Sole`
increments when the validation contains exactly one typed record. A property
and its containing scan can both be stale due to one publication, so the
statistic measures records rather than independent causes. Per-key shares use
total losing transactions as the denominator and can add to more than 100%.
Stale-at-read has its own classified-observation denominator. The prior
06:46 figures of 95.2% and 13.0% for delivery rows overlap.

The current source contains tests for typed conflicts across validation
kinds, every mismatch in a losing validation, error-code precedence,
clean-path allocation, one count across repeat validation, bounded keys and
labels, and known versus unknown read timing. `escalateAfterAttempts` remains
63. The original #420 build/unit and managed records and #1657's managed
and serializable/negative-control records each report `SUCCESS`. This
experiment uses production validation unchanged.

## Matched comparison setup

The comparison uses one current Windows AMD64 Go 1.27.1 executable and the
same worktree, archive, catalog and roster in both arms. The historical
source pins are the December 5 06:46 checkpoint
`800ccbb07e786f8e1d286f1b3b22207d1da28990b7f7153cf5c5c3f7c8b3d6bf`
and November 9 catalog
`0fcdc8d7f909d3e57a801ec1089b69c86fb390b4dc1d85331e25e68e00639318`.
The driver retains the same command mix, empty-room placement, five-second
warmup, 30-second measurement, GOGC 400 and GOMAXPROCS 32. A test-only overlay
prints exact census totals and starting roster/room assignments outside the
measured window. Both modes retain typed conflict collection. Switching the
optional recording isolates its incremental cost on current master.

The approved workstation controller waits for the earlier matching window
to finish, then stages private fixture copies. Each arm requires WSL load
below 8 and no active CI worker plus Windows average at most 12.5% and peak
at most 20% across six boundary samples. It preserves loaded and failed arms.
Three pairs alternate off/on, on/off and off/on. Accepted arms require positive
submitted counts, equal completions, zero failed, unsettled and uncaught
command outcomes at 1 and 16 players, and zero censused overflow. The paired
analysis verifies exact input, binary and roster identity before comparing
throughput, latency and abort percentages.

The last observed admission receipt still had six active CI workers and
zero completed priority arms. No new performance number follows from this
audit. Exact raw workload, stage and controller data remain private.
