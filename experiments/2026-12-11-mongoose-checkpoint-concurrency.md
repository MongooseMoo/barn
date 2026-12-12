# Checkpoint and writer overlap on the landed Mongoose implementation

## Fixture and measurements

The experiment repeats the writer workload from #479 on the same read-only
196,847,159-byte October 11 Mongoose fixture. Its SHA-256 is
`885a55c4bc28151760f648977b090cc73c8b7cff9ac4228f4b38355dc5e3d1c7`.
The baseline is the original #477 comparison source (`f688c38a`). The
landed candidate is master `352bf09f`, with #478, #1656 and #2041. Open
#2075 is outside this revision. The measured Linux environment is the
same 3-CPU aarch64 guest for both binaries, with Go 1.27.1 and
`GOMAXPROCS=3`. A private tmpfs holds the inputs and disposable outputs.

The historical harness loads the real object graph and calls
`dump_database()` from MOO through the runtime and the ordinary server
checkpoint path. It persists three future forks and a rooted anonymous
probe. One admitted writer repeatedly increments a property, on a numbered
object in the ordinary arm or on the anonymous object in the coarse arm.
Each process measures a first checkpoint and two replacements, then reloads
the saved world after each one. The measured time per writer operation is
end-to-end `Runtime.Eval`, including admission and execution. Successful,
contiguous returned increments establish writer progress. Each saved probe
must be inside the observed committed prefix at the checkpoint boundary.

The workload keeps the original fixture's live simulation and saved tasks
inactive. It runs the two synthetic writers against real Mongoose data.
Live-player socket latency and a matched sound-catalog workload remain open.
The historical benchmark had no sound-catalog input.

## Comparison and controls

Both corrected arms configure the real `Server.databaseDiskSize` host
callback. One uninstrumented run per writer and revision produces three
observations per arm. The separate instrumented series keeps the current
revision fixed and compares ordinary admission reopening with the terminal
mode's fully held admission barrier around identical checkpoint work. This
control uses the terminal hold without shutting down the server. It is
excluded from the paired performance budget.

The original #479 thresholds are retained for the corrected comparison:
at least ten enclosed writes per candidate checkpoint, candidate maximum
delay at most half the paired baseline, live heap at most 120% of baseline,
peak process RSS at most 150%, and successful writer actions, publication
and reload with no leaked read registrations. The historical revision
only invoked a locally defined checkpoint hook; the current server invokes
the inherited Mongoose hook. Both arm outcomes and hook behavior are
reported. Their total wall time is an across-revision comparison.

## Corrected Linux results

| Writer and output | Baseline / landed checkpoint ms | Baseline / landed worst writer ms | Enclosed writes, baseline / landed | Landed enclosed p99 ms |
| --- | ---: | ---: | ---: | ---: |
| Ordinary, first | 6,156.43 / 1,360.29 | 6,160.19 / 0.68 | 0 / 898 | 0.08 |
| Ordinary, replace 1 | 4,900.41 / 1,976.72 | 4,900.23 / 4.16 | 0 / 1,121 | 0.44 |
| Ordinary, replace 2 | 5,067.55 / 1,874.23 | 5,066.95 / 3.72 | 0 / 1,059 | 0.20 |
| Coarse, first | 5,166.22 / 1,671.57 | 5,166.26 / 41.94 | 0 / 98 | 41.94 |
| Coarse, replace 1 | 5,434.93 / 2,036.93 | 5,434.32 / 124.18 | 0 / 1,051 | 2.74 |
| Coarse, replace 2 | 5,285.66 / 1,730.11 | 5,284.93 / 53.84 | 0 / 1,012 | 0.14 |

The p99 uses nearest rank on enclosed writes only. The first coarse p99
is therefore its maximum, with 98 observations. Worst writer latency
includes samples before and after the checkpoint. The coarse arm's 124.18
ms worst sample is visible even though the older multi-second stall is gone.
All six pairs met the declared budgets. Linux one-minute load was 1.13–1.45
over 86 samples across the corrected primary and diagnostic runs with zero
observed CI workers. The guest's swap usage rose from 45 to 122 MiB across
the series. Memory results include load and reload:

| Writer | Highest post-GC heap bytes, baseline / landed | Peak RSS bytes, baseline / landed |
| --- | ---: | ---: |
| Ordinary | 601,556,896 / 575,814,088 | 2,882,920,448 / 1,798,537,216 |
| Coarse | 601,567,080 / 579,014,808 | 2,735,693,824 / 1,820,889,088 |

All 24 corrected primary and diagnostic checkpoints reloaded the observed
prefix. Each writer stream returned consecutive increments with zero
errors. No uncaught exceptions or checkpoint hook failures were logged.
Each post-checkpoint history sample showed zero registered readers. The
two historical canonical dumps shared one SHA-256 and all six landed dumps
shared a different SHA-256. The landed running and held variants therefore
agree byte-for-byte within the same revision. The experiment establishes
reloaded probe consistency across both revisions and does not attribute
their portable byte difference to capture. Sidecar identity has separate
persistence coverage.

## Current phase measurements

The diagnostic barrier timing begins before the pause request and ends
after admission resumes. It includes drain, capture, logging and lock
release. The capture callback interval and the narrower store capture
interval are reported separately in the raw logs. Times are wall durations.

| Running writer | Full barrier wall ms | Materialize and detach ms / writes | Encode ms / writes | Filesystem ms / writes |
| --- | ---: | ---: | ---: | ---: |
| Ordinary | 0.83–7.71 | 237–490 / 151–176 | 1,012–1,169 / 657–760 | 104–266 / 69–173 |
| Coarse | 0.41–2.05 | 235–306 / 14–16 | 1,107–1,315 / 64–68 | 113–315 / 6–16 |

The narrower store capture was 0.36–3.41 ms across the six running controls.
No writer completed wholly inside the capture barrier. The fully held
controls spent 1,356–1,931 ms in the barrier and had zero complete writer
operations inside the materialize, encode or filesystem phase. One to five
operations per held control completed inside the broader dump operation
outside those protected phases. Timestamp windows use the onset and ending
from the same process clock as the writer samples.

Current focused held-stage race tests returned `ok` for materialization,
serialization, publication, terminal exclusion and the failure hook.
The earlier #1656 hosted healthy and fault shards, stage controls and the
Toast-read Mongoose checkpoint job each reported `SUCCESS`.

## Exploratory runs

Eight matched Darwin arms produced 24 checkpoint reloads. Baseline dumps
took 3,619–4,704 ms with 0–1 enclosed writes. Landed dumps took 1,325–1,729
ms with 107–1,254 enclosed writes. Current Darwin arms also raised
`E_FILE` from `memory_usage()` in the inherited completion hook. Linux
runs using the original fixture callback setup exposed a second harness
failure: the inherited completion hook's `db_disk_size()` raised `E_QUOTA`
because the size callback was absent. Publication and reload succeeded in
those runs. Neither cohort supplies the comparison above.

The initial Darwin launch failed before testing because the transferred
files had no execute bits. The initial Linux guest launch failed before
testing because GNU Time was missing. The former was fixed by setting the
file modes, and Linux RSS is now read from the process's `wait4` result.
Failed launches, callback failures, load, checkpoint receipts and the
unrounded writer observations are retained with the experiment.

## Reproduction and evidence

Use `server/checkpoint_measure_test.go` from the historical
`feat/269-checkpoint-capture` branch. In its test host setup, bind both
`host.Checkpoint = s.requestCheckpoint` and
`host.DatabaseDiskSize = s.databaseDiskSize`. Cross-build the same test
source against both revisions. Run `TestMeasureMongooseCheckpoint` with
`BARN_CHECKPOINT_FIXTURE` set to the read-only input, a fresh
`BARN_CHECKPOINT_EVIDENCE` path, and `BARN_CHECKPOINT_WRITER` set to
`ordinary` or `coarse`. Change the test checkpoint mode to
`checkpointTerminal` for the held diagnostic control. The barrier and
checkpoint phase probes used in that control were local build overlays.

Local evidence under `.tmp/269` holds the phase overlay, matched launchers,
summary scripts, load and memory logs, namespace-separated failed attempts,
and raw writer receipts. Archive SHA-256 values are:

- `linux-evidence.tgz` `b9ee2432d5c0089f1c33009455c8195daf8cf993400a4593c04f47dc2fb71c4f`
- `native-evidence.tgz` `5ef445ade5a005da05c0a44cc99cbcf000c4113301a059724762929c5c45ec52`

## Player-socket pilot on the October 13 archive

The #265 TCP driver ran on the older October 13 T0505 source
(`8893bfcd765736f0b5ae8198ddd950b15cd659d5c15d0481b9482c165f5cc4e8`)
with its matching October 11 T0348 catalog
(`ba15182e25c60e9795c10f8f9479095ff4d22ea9bf2a03d7d061446cfca241e4`).
The same offline account bootstrap preserved all 54 task schedule rows.
The driver logged in the real `#2` roster player and repaired the running
world's sound handle. Its read/write probe is a wizard-controlled numbered
object whose two properties advance together in one MOO transaction.

The 3.5 GiB Mac Linux guest pilot is ineligible for matched player latency.
It sampled only 30,912 KiB of available RAM and roughly 1.9 GiB of occupied
swap, with zero observed CI workers. During 12 seconds of submissions it
acknowledged one committed `say` in 13,063.87 ms with zero transport failures
and zero unknown native outcomes. The first requested checkpoint completed
in 18,136 ms, so the short submission window could not request a replacement
before drain. The barrier measurement was 4,673.03 ms, of which 2,349.91 ms
was measured before the admission drain returned and 30.64 ms in the
store capture call. These values include shared-host memory pressure.

The one published generation reloaded both probe properties as `30`, within
the capture bounds from the last pre-capture writer receipt and first
post-capture write (`[30, 31)`). The pilot recorded 90 monotone consecutive
writes and 89 matching reads, including 60 writes and 59 reads entirely
inside materialization. The server also logged background `s_run` `E_FLOAT`
and `handle_uncaught_error` `E_PROPNF`; none belonged to the one measured
foreground task. Phase receipts, structured exceptions and the failed
second-publication criterion are retained. A prior launch refused a partial
catalog copy at SHA-256 admission and ran no commands.

## Matched Windows player commands during dumps

The terminal controller accepted eight arms, in this order: one player
running, one held, 16 held, 16 running, 16 running, 16 held, one held,
one running. All eight ended `exit=0 loaded=0`, after the #425 and
#427 series released the workstation. One earlier running arm was
excluded because CI workers arrived during measurement. It remains
in the controller log with its command outcomes and two coherent
reloads. The Mac pilot remains excluded.

The eight arms started from the same 249,648,936-byte prepared copy
of the October 13 archive (SHA-256
`c20d495e6900da0c691385f4e7f81ab0c78038475b0054cfce69000fbbd8affb`),
the same October 11 sound catalog documented above, and the same
Windows diagnostic binary (SHA-256
`89b9140892d9c6d42b4c0f06f270d6a6ed87563bbebf766bbe40387896556956`).
The runner used the same seed, roster per player count, mix, 60-second
settle, two-second warmup, 30-second submission window and 20-second
command timeout. Automatic checkpoints were disabled. A control
connection requested both actual MOO dumps, and separately alternated
atomic probe writes with reads. The held control changes the duration
of the admission barrier in the same instrumented executable.

Latency spans socket send to terminal acknowledgement, measured with a
monotonic clock. Native task outcomes determine which replies represent
commits. The dump columns include commands whose intervals intersect
the corresponding first or replacement dump. A command can overlap two
successive dumps. Whole-window p99 uses committed commands. Held dump
counts are too small for an independent p99 estimate.

| Arm | Committed / aborted | Whole-window p99, ms | First / replacing dump, ms | Overlap commits, first / replacing | Overlap max, first / replacing, ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 running | 1,382 / 0 | 379 | 4,074 / 4,732 | 200 / 208 | 443 / 447 |
| 1 held | 1,045 / 0 | 422 | 4,181 / 4,464 | 3 / 2 | 4,095 / 4,471 |
| 16 held | 2,284 / 7 | 4,164 | 4,128 / 4,802 | 44 / 36 | 5,191 / 5,191 |
| 16 running | 3,322 / 7 | 1,634 | 4,840 / 5,340 | 489 / 448 | 2,390 / 2,657 |
| 16 running | 3,031 / 7 | 1,864 | 4,811 / 5,609 | 515 / 605 | 1,960 / 2,459 |
| 16 held | 2,555 / 5 | 3,978 | 4,064 / 4,403 | 52 / 31 | 4,909 / 4,909 |
| 1 held | 1,037 / 0 | 401 | 3,980 / 5,113 | 5 / 2 | 3,951 / 5,127 |
| 1 running | 1,291 / 0 | 429 | 4,030 / 4,725 | 178 / 185 | 444 / 469 |

The running one-player dump-window p99 ranged from 138 to 429 ms
over 178–208 commits per dump. At 16 players it ranged from 1,787 to
2,355 ms over 448–605 commits per dump. Whole-window p99 improved
in both 16-player pairs. The one-player whole-window measurements
overlap. In all four pairs, the worst delay for commands overlapping
a dump was lower when admission reopened before materialization.

| Running phase, ms | Wall duration range | Wholly enclosed committed player commands per dump | Wholly enclosed probe writes per dump |
| --- | ---: | ---: | ---: |
| Admission drain | 113–753 | | |
| Full admission barrier | 118–917 | | |
| Materialization and detach | 807–1,100 | 29–179 | 12–25 |
| Encoding | 2,536–2,770 | 102–313 | 28–69 |
| Filesystem publication | 324–952 | 8–63 | 3–18 |

All three long phases of every held dump had zero wholly enclosed
committed player commands and zero wholly enclosed probe writes.
The eight accepted arms recorded 15,947 commits, 26 aborted
foreground commands, no unknown native outcomes and no transport
failures. All sixteen captures had coherent reloads and contiguous
probe writes with monotone reads. No checkpoint hook failure was
recorded. Background exceptions remain visible in the private logs.

This completes the outstanding end-to-end player measurement.
The original writer-delay, enclosed-commit, peak RSS and live-heap
budgets apply to the earlier paired writer experiment, where all six
pairs passed. The player series measures the additional socket outcome
and phase behavior. Its results do not change those budgets or imply
that the capture pause is zero.

The serialized controller ledger, excluded arm and phase summaries
are preserved under `.tmp/269/players`. The per-arm raw inputs,
server logs, native task receipts, and preserved database generations
remain private in their original Windows arm directories.
