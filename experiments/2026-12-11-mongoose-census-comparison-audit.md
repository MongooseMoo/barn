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
submitted counts, equal completions, zero failed or unsettled submitted
commands at 1 and 16 players, and zero census overflow. Uncaught errors in
submitted commands count as command failures. The server-wide uncaught
counter also includes background tasks and is recorded separately. The paired
analysis verifies exact input, binary and roster identity before comparing
throughput, latency and abort percentages.

## Census observations outside the idle performance comparison

Three detail-off runs completed both player cohorts using the pinned archive
and catalog, identical 16-player roster and rooms, and one executable
(`8f9c1ffe2763cf91e197391fb6ca27fbd0c52d6d3389e6f860bba35da0bd2625`, built
at `c48895c3dd77d13277dfb056a6b376fa290d34bd`). All six cohorts reported zero
failed or unsettled commands and no census overflow. Unrelated Windows CPU
peaked at 28%, 27%, and 28%, respectively. These are census observations of
actual losses under load and are excluded from the idle goodput and abort
comparison. Background errors in the first two 16-player cohorts included
task-budget exhaustion in the checkpoint's material-processing callbacks.
The three runs also used one worktree file sandbox. The harness recopied its
pinned sound catalog, but it left other SQLite and object files between runs.
These observations therefore describe the recorded workload. The tracked
census uses a fresh file sandbox per arm to hold that starting state fixed.

| Run | Players | Completed | Lost commits | One mismatch | Share | Mismatches |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 1 | 2,263 | 56 | 17 | 30.36% | 325 |
| 1 | 16 | 2,269 | 11,830 | 9,324 | 78.82% | 14,730 |
| 2 | 1 | 2,231 | 32 | 10 | 31.25% | 251 |
| 2 | 16 | 2,150 | 11,178 | 8,850 | 79.17% | 13,875 |
| 3 | 1 | 2,258 | 30 | 9 | 30.00% | 256 |
| 3 | 16 | 2,183 | 11,201 | 8,856 | 79.06% | 13,875 |

These are all keys exceeding 5% of lost commits in any of the three
16-player runs. The shares overlap.

| Run | `#5959.deliveries` losses (sole) | `#5959.open_deliveries` losses (sole) |
| --- | ---: | ---: |
| 1 | 11,390 (8,966), 96.3% | 1,154 (0), 9.8% |
| 2 | 10,819 (8,579), 96.8% | 1,062 (0), 9.5% |
| 3 | 10,886 (8,599), 97.2% | 1,025 (0), 9.2% |

Both rows are property-value mismatches. Losing `_enqueue` tasks appear on
both rows, and `open_deliveries` never loses on its own. `deliveries` also
appears in command and background task losses. The original game fixture
rewrites shared delivery maps when publishing deliveries, and the existing
[#1682 fork-admission work](https://github.com/MongooseMoo/barn/pull/1682)
documents that path and its effect on the [goodput gate in #1678](https://github.com/MongooseMoo/barn/issues/1678).
The game-side rewrite and the engine's fork admission are separate changes.
The Mongoose change recorded in its December 5 programmer changelog entry
1432 removed `deliveries` and `open_deliveries`. Each announcing task now
keeps its own delivery batch in a WAIF referenced from its task-local state.
The game's `test_two_announcers_share_no_write` checked that announcements
from two different tasks do not write a shared `$events` property and each
listener receives its announcement once; the change record reports three
passing runs and a 41/41 event suite.
The detailed read-timing measurement requires the detail-on controls.

Across these 16-player runs, other recorded mismatch classes were children,
external, map key, property memo shape, relationship, task, verb shape and
WAIF. None of their individual keys reached 5%. The second 16-player run's
census captured one more loss than the 11,177 reported by the separately
sampled commit retry counter. The harness samples retry counters and then
the census while background tasks remain live, so the census's own losing
commit count is the denominator in these tables.

## Three tracking-enabled censuses

Three runs at 1 and 16 players used the same pinned checkpoint, catalog,
revision, Windows AMD64 Go 1.27.1 binary and roster as above. Each started in
its own clean file sandbox with `GOMAXPROCS=32`, `GOGC=400`, five seconds of
warmup and a 30-second measurement plus drain. Each cohort completed every
submitted command, with zero failed, unsettled and runtime uncaught outcomes.
There was no overflow in the printed census keys or loss paths. The Windows
CPU load was above the idle thresholds in all three arms, so the results
below describe conflict attribution only.

| Run | Players | Completed | Lost commits | One mismatch | Share | Mismatches |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 1 | 1,933 | 33 | 16 | 48.48% | 231 |
| 1 | 16 | 2,238 | 10,765 | 8,607 | 79.95% | 13,286 |
| 2 | 1 | 1,828 | 30 | 9 | 30.00% | 233 |
| 2 | 16 | 2,236 | 11,256 | 9,110 | 80.93% | 13,760 |
| 3 | 1 | 1,746 | 49 | 26 | 53.06% | 291 |
| 3 | 16 | 2,111 | 10,240 | 8,105 | 79.15% | 12,716 |

Each complete 16-player table contained 106, 112, and 109 keys, respectively.
Applying the strict threshold to every row produced the same three keys
each time. The shares of lost commits overlap. The two timing percentages
use only classified observations, and the unknown column accounts for the
remaining losses. The formatter rounds the timing percentages to one decimal.

| Run | Property | Losses | Share | Sole | Classified | Already stale | Later stale | Unknown |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | `#5959.deliveries` | 10,374 | 96.4% | 8,297 | 9,452 | 3.7% | 96.3% | 922 |
| 1 | `#5959.open_deliveries` | 887 | 8.2% | 0 | 887 | 0.0% | 100.0% | 0 |
| 1 | `#53591.air_seen` | 623 | 5.8% | 131 | 598 | 5.9% | 94.1% | 25 |
| 2 | `#5959.deliveries` | 10,731 | 95.3% | 8,669 | 9,691 | 3.8% | 96.2% | 1,040 |
| 2 | `#5959.open_deliveries` | 903 | 8.0% | 0 | 903 | 0.0% | 100.0% | 0 |
| 2 | `#53591.air_seen` | 670 | 6.0% | 296 | 646 | 6.7% | 93.3% | 24 |
| 3 | `#5959.deliveries` | 9,776 | 95.5% | 7,729 | 8,803 | 3.9% | 96.1% | 973 |
| 3 | `#5959.open_deliveries` | 929 | 9.1% | 0 | 929 | 0.0% | 100.0% | 0 |
| 3 | `#53591.air_seen` | 633 | 6.2% | 216 | 603 | 11.3% | 88.7% | 30 |

`deliveries` losses include `_enqueue` (894, 919, 946), player `say` and
background `wake`. All `open_deliveries` losses are `_enqueue`. The leading
`air_seen` labels are player `say` verbs, and the writer traces identify
`#53591:room_air` replacing a shared room-keyed map on a miss. Mongoose
changelog entry 1446 documents the December 6 change to store the cache on
each room and remove `#53591.air_seen`. The game-side tests
`test_air_kept_per_room` and `test_rooms_share_no_air_write` cover reuse and
independence across rooms. The change record reports a 6/6 sound-motion
suite. Together with the delivery change described above, these receipts
account for all three observed mechanisms. They call for no outstanding
mechanism change in Barn.

The original [#420 race receipt](https://github.com/MongooseMoo/barn/pull/420)
reports `go test -race ./db/store ./engine -count=1` passing locally on its
tested revision. Its [managed conformance job](https://github.com/MongooseMoo/barn/actions/runs/38026834645/job/114139355380)
passed, as did [the current PR's managed aggregate](https://github.com/MongooseMoo/barn/actions/runs/48743353135/job/149881332186)
with 14,762 testcases for 14,759 collected rows plus three repeated admission
checks. The [current hosted race step](https://github.com/MongooseMoo/barn/actions/runs/48743353135/job/149855927428)
recorded `go test -race ./db/store` passing in 8.766 seconds.

On the integrated #2108 source (`0a90c25411b758dee9a9186c99d5c125a4dce908`),
`go test -race ./db/store ./engine` exited 0 with Go 1.27.1 on Linux AMD64.
`db/store` passed in 11.755 seconds and `engine` in 42.854 seconds. The
[integrated head's managed conformance aggregate](https://github.com/MongooseMoo/barn/actions/runs/48932913787/job/150500955732)
also passed.

## Idle comparison before and after #420

The historical comparison ran the [#420 merge](https://github.com/MongooseMoo/barn/pull/420)
(`81b9c4880ceedcc1a8f90957e0b57bddbdaa823c`) against its actual first parent
(`30398e22ae981c76edb8d2f853a9a4f84877c880`). This comparison measures the
original typed census, including collecting every mismatch, labeling tasks
and updating bounded counters. Stale-read tracking was off. The historical
harness used the same command mix and runner in both arms. The only test
overlay printed the selected roster before measurement. This old harness
does not restore persisted queues, unlike the current census above.

The two builds used Go 1.27.1 on Windows AMD64, `GOMAXPROCS=32`, `GOGC=400`,
five seconds of warmup and 30 seconds of measurement at each player level,
plus terminal drain. Both used the same period checkpoint and archived sound
catalog, separate fresh file sandboxes, and exactly the same ordered roster.
Player 1 used object `#2`; the 16-player cohort used `#2`, `#36`, `#71`,
`#83`, `#100`, `#106`, `#116`, `#133`, `#180`, `#249`, `#261`, `#319`,
`#330`, `#527`, `#541` and `#693`.

| Input | SHA-256 |
| --- | --- |
| Period checkpoint | `489ff8d14884392dcfba6cd88d407e53a2140c03d4f0cc4b1b19cf2afd8a031e` |
| Archived sound catalog | `5ac3896689041e2ab4ef1c176e61941f83793444d8a2afb25df454e38ad91034` |
| First-parent executable | `78ac2607aaf64c4f077862f404c1cdf5927f7d6ef0b2bd737515c599bfea39f7` |
| Census executable | `6f47951ff7f9b6feede762dbdf97b795891bdf766dbe4be90d521f3c0b8f6c55` |

On December 12 UTC, the accepted first-parent arm admitted at 04:05:52 and
the census arm at 06:10:04. Both recorded `exit=0 loaded=0 valid=1`. Active
CI workers were zero in every sample of the accepted arms. Their peak
in-arm residual Windows CPU estimates were 13.34% and 10.92%. Before and
after the first-parent arm Windows CPU averaged 7.42% and 6.26%, with peaks
of 10.10% and 11.73%. Before and after the census arm it averaged 9.36% and
7.32%, with peaks of 19.80% and 12.67%. Nine otherwise valid loaded arms
were retained and excluded, two first-parent and seven census attempts.

| Players | First-parent commands / elapsed | Census commands / elapsed | Goodput before → after | Change | Abort rate before → after |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | 1,116 / 30.672749 s | 995 / 31.4706415 s | 36.384 → 31.617/s | −13.10% | 1.27% → 1.55% (+0.28 pp) |
| 16 | 1,259 / 30.6575868 s | 1,148 / 31.7952118 s | 41.067 → 36.106/s | −12.08% | 3.93% → 4.08% (+0.15 pp) |

All 4,518 submitted commands completed, with zero failed, unsettled or
uncaught outcomes. One eligible ordered pair, about 124 minutes apart,
showed lower goodput and slightly higher abort rates with the census.
These are observed differences for the historical fixture and sampling
window. A single pair does not isolate the size of a repeatable effect or
estimate the optional stale-read tracking cost on current master.
