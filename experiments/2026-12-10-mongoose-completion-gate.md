# Historical Mongoose completion gate

[Barn #396](https://github.com/MongooseMoo/barn/issues/396) compares the pre-#345 runtime with the issue's reference runtime under the same terminal-completion harness. The archived September checkpoint is 106,067,660 bytes with SHA-256 `489ff8d14884392dcfba6cd88d407e53a2140c03d4f0cc4b1b19cf2afd8a031e`. The October 2 sound catalog has SHA-256 `15a72ae4b7b0d7cfd8f18ed0577c7065d3ddd46896a93ee8040e45e77752f162`.

## Historical replay

The reference tree is `800174d`. The detached control is `ab78a08` with the reference's byte-identical `engine/mongoose_real_bench_test.go`, the companion test files from the [archived measurement patch](2026-09-30-pr345/control-measurement.patch), and these two production changes. In `runServerVerbTask` and `ExecuteVerbTaskSyncWithStart`, call `t.CloseDone()` immediately after `s.flushTaskOutput(t)` if `t.GetState()` is `task.TaskCompleted` or `task.TaskKilled`. The archived patch has zero-context hunks for those changes. Anchoring them on the output flush in the checkout keeps both signals inside their functions.

Both historical executables used Windows/amd64, `GOMAXPROCS=32`, 2-second warm-up and 8-second submission windows with the original 10-second completion timeout. The command weights were 35 look, 30 say, 10 inventory, 10 @who and 15 home. Each process loaded the same immutable source. The catalog was refreshed from the same archive in each worktree's private file sandbox. The runs alternated revisions and never overlapped another issue-396 benchmark. Windows CPU load at process boundaries was recorded alongside raw results. Other host activity continued during the replay.

| Revision | Sample | Players | Submitted | Acknowledged | Failed and unsettled | Elapsed (s) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `ab78a08` | 1 | 1 | 3 | 2 | 1 | 11.992 |
| `ab78a08` | 1 | 16 | 38 | 22 | 16 | 10.050 |
| `800174d` | 1 | 1 | 17 | 17 | 0 | 8.618 |
| `800174d` | 1 | 16 | 39 | 32 | 7 | 17.514 |
| `800174d` | 2 | 1 | 3 | 2 | 1 | 14.028 |
| `800174d` | 2 | 16 | 79 | 69 | 10 | 16.296 |
| `ab78a08` | 2 | 1 | 19 | 19 | 0 | 8.391 |
| `ab78a08` | 2 | 16 | 38 | 25 | 13 | 10.117 |
| `ab78a08` | 3 | 1 | 3 | 2 | 1 | 12.100 |
| `ab78a08` | 3 | 16 | 38 | 22 | 16 | 10.050 |
| `800174d` | 3 | 1 | 3 | 2 | 1 | 11.629 |
| `800174d` | 3 | 16 | 54 | 44 | 10 | 16.341 |

All six historical invocations exited 1. All six 16-player windows and four
one-player windows had unsettled commands. Total Windows CPU use was 20–55%
at process start and 37–66% at finish. The runs establish that the unsettled
continuation failure existed on both revisions. With unsettled commands and
variable host load, their counts cannot establish a valid speed ratio. The
failure frames include queued `say` continuations in `length` and
`:execute` with a past ready time, a saved VM and no active lease. These
frames agree with the [original replay](2026-10-04-mongoose-completion-baseline.md).

The [completion gate](../docs/workload-diagnostics.md#in-process-command-harness)
uses reference floors of 48 acknowledged commands/s at one player and 51 at
16 players. They are the minima of the three previously completed
post-fix runs (48/50/50 and 53/51/53), rather than the partial cohorts above.

## Current Barn one-player say

The instrumented Windows run at `687f5c27` used the same checkpoint and
catalog, one player, only `say Hello there, this is a benchmark message!`,
GOMAXPROCS 32 and GOGC 400. The native loader reported
`queued restored=2/2 suspended restored=68/68`.
It completed all 63 measured commands in 8.012 s with zero failed, unsettled
or uncaught commands. Mean latency was 127.17 ms, p50 was 56.97 ms, and p99 was
4339.19 ms. The run log also contains warm-up and startup.

The breakdown below selects the 94 root `say` tasks on player #2. Each had
four VM attempts, three accepted external completions with generations 1–3,
and three corresponding resumption and admission records. Values are means in
milliseconds at each ordinal within the selected tasks.

| VM run | VM wall | Following threaded work | Readiness to admission | Readiness to VM entry | Resumed admission wait |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | 2.4128 | 0.1176 | 0.1176 | 0.6302 | 0.0164 |
| 2 | 0.1103 | 50.0891 | 0.1894 | 0.7540 | 0.0056 |
| 3 | 0.1262 | 0.0980 | 0.7288 | 1.0004 | 0.0058 |
| 4 | 0.9737 | | | | |

The second threaded operation dominated the mean measured root-task work.
Readiness-to-admission and admission wait overlap readiness-to-VM time.
The root-task means do not explain the p99 across completed commands. The
measured window reported 126 input admission events at zero total duration.

## Pinned Toast one-player say

The archived input includes interrupted tasks. The existing offline `quit`
provisioning flow writes some of them as time-zero suspended tasks. The
schedule validator rejects the rewritten checkpoint. This run instead loaded
the unmodified archived bytes using Toast's documented emergency mode on an
isolated loopback network. The existing temporary-account setup ran in memory
and the emergency `continue` command started the same process's normal
listener. There was no intermediate save or reload. The harness logged in as
player #2, applied the standard snapshot repairs, settled for 60 seconds,
warmed up for two seconds and then timed the same `say` command. The
PID-scoped observer on the pinned binary distinguishes a native normal return
from an uncaught abort or a suspension.

The first measured attempt acknowledged two commands in 9.737 seconds, but
the observer stalled before its completeness footer. Its raw outcomes and
sample IDs remain in the evidence directory. The next attempt used a 5 ms
delay between acknowledgement-probe checks and drained the observer after
stopping the owned producer. It verified the original input checksum after
measurement and recorded two committed commands in 12.102 seconds, with zero
aborts, unknown outcomes or transport failures. Both p50 and p99 were
6511.55 ms. WSL one-minute load was 42.17 during this window on a 16-CPU VM.
This valid outcome sample records a loaded-host observation. Two commands
from it cannot establish a stable Toast target.

A 30-second submission window then finished 7/7 with zero aborts, unknown
outcomes or transport failures and `incomplete 0`. It drained in 30.299 s
with p50 4336.82 ms and p99 5137.86 ms. One-minute load rose from 7.80 at
submission start to 16.51 at drain, above the existing runner's cutoff of 8.
The next attempt timed out before submission because load stayed above 8.
Both loaded results, the rejected setup and the incomplete capture were
retained separately.

The final run submitted for 60 seconds and drained in 60.487 seconds. It
acknowledged and committed all 18 commands, with zero aborts, unknown
outcomes or transport failures. The observer reported `incomplete 0`, and
the source checksum matched after measurement. One-minute WSL load was 7.95
at submission start and 6.56 at drain. The observed same-fixture Toast
reference is **0.30 committed say/s**, with p50 **3356.96 ms** and p99
**3622.48 ms**. Independent recomputation from the raw native task records
matched those values. With 18 observations, p99 is the observed maximum.
The Toast latency includes TCP and the acknowledgement probe. The Barn
diagnostic uses the in-process harness, so these figures describe each path
and should not be divided into a speed ratio.

## Evidence

The historical stdout and denominators, process results, the native Barn
diagnostic log, Toast input copies and native observer samples are retained
under `.tmp/issue-396` in the measurement worktree. The original archive
copies were kept outside each engine's working directory and were only read.
