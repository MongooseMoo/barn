# Go flight recorder overhead

Compare the same Barn executable with recording off and on. The recording arm
keeps the default Go trace window in memory, with no snapshot directory. The
comparison isolates recording overhead from writing diagnostics to disk.

## Real player workload

Build the engine test binary once with `go test -c ./engine`. Run it from
`engine/` in a disposable checkout with a real `files/` directory and set
`BARN_MONGOOSE_BENCH=1`, `BARN_MONGOOSE_PLAYERS=1,16`,
`BARN_MONGOOSE_WARMUP=5s`, `BARN_MONGOOSE_MEASURE=30s`, and
`BARN_MONGOOSE_GOGC=400`. Supply the same pinned checkpoint and sound catalog
to all arms. Set `BARN_MONGOOSE_FLIGHT_RECORDER=1` only for the on arm.

Keep each run's command completion counts, failed and unsettled counts,
goodput, latency, allocation metrics, binary and fixture fingerprints, and
host load before and after. The Goodput workflow starts under a WSL load of
8 and verifies the pinned workload inputs before measuring. A busy host can
provide correctness evidence and exploratory measurements.

The first Windows arm on Empiricist failed snapshot preparation before
measuring either cohort. A junction redirected the sound catalog outside
the checkout's SQLite sandbox. The harness reported a closed sound
database and exited 1. The corresponding on arm was stopped before
measurement. Both logs were kept. The retest uses a real checkout on E:
and the official Goodput fixture pair, with matching fingerprints.

### Workstation observations

All arms used the same Windows Go 1.27.1 test binary, 32 logical CPUs,
GOGC 400, the same command mix, pinned inputs and normal sandbox layout.

| Arm | 1p complete / submitted | 1p commands/s | 16p complete / submitted | 16p failed / unsettled | 16p commands/s | WSL load at start / end |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Off | 1,030 / 1,030 | 34 | 2,436 / 2,436 | 0 / 0 | 78 | 57.36 / 36.33 |
| On | 1,377 / 1,377 | 46 | 3,649 / 3,650 | 1 / 0 | 117 | 35.10 / 52.20 |
| On retry | 693 / 693 | 23 | 3,961 / 3,968 | 7 / 6 | 130 | 49.48 / 47.92 |

Both recorder-on 16-player cohorts failed the workflow's completion
criteria. The single timed-out command in the first arm was `say`; the
retry logged `say` timeouts with queued and running saved frames. The
ratios across these arms do not establish flight recorder overhead. Keep
recording off by default pending a complete comparison on a quiet host.

### Earlier Linux arms on Empiricist

The original controller's raw records show four completed Linux/amd64 arms
on Empiricist. Every arm restored 40/40 queued and 37/37 suspended tasks,
exited zero, and reported zero failed and unsettled commands at both player
counts. Two recorder-on one-player arms each logged two uncaught exceptions.
Acknowledgement measurements below retain those arms as observed.

| Recorder | Completed at 1p | Completed at 16p | Peak sampled one-minute load | Most active CI workers | Idle-host comparison |
| --- | ---: | ---: | ---: | ---: | --- |
| Off 1 | 555 | 3990 | 26.25 | 8 | Excluded |
| On 1 | 615 | 5105 | 31.95 | 8 | Excluded |
| On 2 | 1003 | 6724 | 26.14 | 8 | Excluded |
| Off 2 | 1697 | 9989 | 3.00 | 0 | Eligible |

The fourth arm's Windows CPU mean was 5.8% at admission and 5.2% after
drain. The first three crossed the load cutoff with CI activity during the
run. The quiet off arm alone does not establish overhead. Raw results,
fingerprints and five-second load records remain in
`/root/.local/state/barn/issue-425-c7YL4lvm` on Empiricist.

The eligible off arm recorded 56.54 acknowledged commands/s at one player
and 331.22 at 16, using elapsed time through drain. The respective p50/p99
were 11.57/183.18 ms and 26.00/331.04 ms. The allocation baselines were
36,628 and 14,648 allocations per command. The quiet on/off rerun uses
the exact same test binary and inputs. The controller keeps five-second
load and CI worker samples and checks Windows CPU at each boundary.

### Recovered quiet-host comparison

The resumed controller verified the earlier SHA-256 digests for the engine
test binary, Mongoose checkpoint and sound catalog. At 17:09 MST on
December 11, all 26 completed recorder-on attempts had exited zero and
none qualified for the quiet comparison. The exclusion reasons overlap:
25 saw an active CI worker, 22 reached one-minute WSL load of at least 8,
and 24 ended above the 20% mean Windows CPU threshold. Two runs with quiet
final samples separately recorded one worker during measurement. Raw logs,
fingerprints and admission and load samples remain in
`/root/.local/state/barn/issue-425-quiet.WKSw6W1S` on Empiricist.

Attempt 27-on started at 18:36:34 MST at WSL load 1.60, with no active CI
workers and mean Windows CPU 9.48%. CI arrived 31 seconds after admission.
The run finished at peak WSL load 14.49, peak four CI workers, and boundary
Windows CPU 41.86%. It completed 1,176/1,176 and 5,233/5,233 measured
commands with zero failures and zero unsettled commands. Its runtime-wide
uncaught-exception deltas were 420 and 470 respectively. Those deltas
include background tasks and exceptions handled by the database error
handler. The harness counts submitted command failures separately, and the
arm remains excluded from overhead estimates by its load receipts.

### Matched quiet real workload

The recovered controller completed sequential on/off arms on Empiricist on
December 11 MST, using the same Go 1.27.1 Linux binary, checkpoint and sound
catalog digests as the earlier Linux measurements. Both arms used the
same five-second warmup, 30-second measurement at each player count, and
GOGC 400. Both restored 40/40 queued and 37/37 suspended tasks. The controller
sampled WSL load and CI worker count every five seconds, and measured Windows
CPU before and after the test process. Both arms exited zero and no sample
saw a CI worker.

| Recorder | MST start → final load sample | Peak one-minute WSL load | Windows mean CPU before → after |
| --- | --- | ---: | ---: |
| On | 19:04:46 → 19:06:52 | 5.75 | 15.43% → 9.88% |
| Off | 19:07:04 → 19:09:14 | 5.58 | 7.93% → 13.82% |

| Players | Recorder | Completed / submitted | Commands/s through drain | p50 / p99, ms | Allocations/command | Bytes/command | Runtime exception delta |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | On | 1,743 / 1,743 | 58.06 | 12.11 / 77.63 | 33,252 | 5,842,135 | 0 |
| 1 | Off | 1,835 / 1,835 | 61.14 | 11.89 / 72.25 | 34,614 | 6,049,017 | 523 |
| 16 | On | 9,808 / 9,808 | 321.46 | 23.61 / 375.03 | 17,085 | 2,650,428 | 543 |
| 16 | Off | 12,993 / 12,993 | 431.21 | 18.25 / 240.11 | 15,223 | 2,341,287 | 621 |

All four cohorts reported zero failed and unsettled commands. In this pair
recording coincided with 5.04% and 25.45% lower acknowledged commands/s at
one and 16 players, respectively. The respective p50 changes were +1.85%
and +29.37%, p99 changes +7.45% and +56.19%, and allocation-count changes
−3.93% and +12.23% per command. Bytes per command changed −3.42% and +13.20%.

Both arms logged repeated `E_FLOAT` from `#2478:count_flood` in Mongoose's
background error handling. The off arm had 1,594 traceback lines with the
same fingerprint and the on arm had 679. Those whole-run log counts and
the runtime-wide exception deltas in the table measure different things.
Both include background activity outside submitted commands. The same
traceback appeared once in each earlier off/on/on/off arm, so the fresh off
arm supplies a closer control for this workload than the historical off
baseline. The arms still differ in background task activity, and one ordered
pair does not isolate causal recorder cost. The benchmark measured only the
in-memory recorder. The earlier zero-worker `18-on` arm was excluded because
Windows CPU reached 21.14% after the test exited and available telemetry
could not identify the ambient activity.

Keep the recorder opt-in. The observed difference at 16 players, background
variation, and single ordered real-workload pair give no basis for enabling
it by default. Raw real-workload logs, input fingerprints, load samples and
the matched arm receipt are in `/root/.local/state/barn/issue-425-quiet.WKSw6W1S`
on Empiricist.

## Functional checks

The on-demand route returned a trace accepted by `go tool trace`. The actual
slow checkpoint emitted a 67,049-byte trace accepted by `go tool trace` and
logged the second trigger as skipped within the cooldown. The recovered-task
panic produced a 15,613-byte `panic` trace while preserving the expected task
error. Focused tests covered disabled HTTP `404` and no file, and retaining
the newest five traces after six snapshots. The four managed MOO conformance
shards and their aggregate passed with the default recorder setting off in
[the implementation PR's CI run](https://github.com/MongooseMoo/barn/actions/runs/47556096675).

## Differential microbenchmarks

Use the same Linux Barn binary and stock Toast with
`uv run --frozen python scripts/bench_differ.py --db <copied Test.db> --barn-linux <binary> --out <run dir>`.
Add `--barn-flight-recorder` for the on arm. Compare the Barn in-MOO durations
across arms after checking that all timed values match. Record host load
beside each run and retain the raw reports.

Both Debian WSL arms passed all ten workloads, with five timed samples
per workload and identical Barn and Toast values. The Barn binary and
Test.db fingerprints matched between arms. These are the Barn medians:

| Workload | Recorder off, ms | Recorder on, ms |
| --- | ---: | ---: |
| Integer arithmetic | 257.550 | 265.558 |
| Nested loops | 307.048 | 322.685 |
| Float arithmetic | 265.120 | 274.122 |
| Absolute value | 30.528 | 30.720 |
| Property reads | 206.746 | 210.214 |
| List indexing | 84.715 | 88.914 |
| Integer formatting | 297.944 | 305.891 |
| String concatenation | 5.911 | 6.441 |
| List append | 5.552 | 4.919 |
| No-op | 0.010 | 0.012 |

WSL one-minute load was 35.40 → 21.80 off and 20.85 → 18.48 on.
Seven workloads lasting at least 30 ms in the control had raw median
increases of 0.6–5.1%. The different host loads and one pair limit what
can be attributed to the recorder.

### Quiet differential comparison

On 2026-12-07 UTC, Hylozoist ran four arms in off/on/on/off order in
Debian WSL on an AMD Ryzen 7 7840U with 16 logical CPUs. Both lanes ran
sequentially in each arm. The driver used five interleaved samples per
workload and timed each evaluation in MOO. It exited `0` in all four arms.
Each engine parsed `50/50` probes in every arm. All evals succeeded and
the result values matched across engines and arms.

| Arm | UTC start → end | One-minute WSL load start → end | Mean Windows CPU before → after |
| --- | --- | ---: | ---: |
| Off 1 | 01:31:23 → 01:31:43 | 0.25 → 0.33 | 1.4% → 2.4% |
| On 1 | 01:31:49 → 01:32:05 | 0.28 → 0.37 | 3.1% → 1.7% |
| On 2 | 01:32:10 → 01:32:26 | 0.34 → 0.42 | 2.8% → 2.1% |
| Off 2 | 01:32:32 → 01:32:47 | 0.39 → 0.46 | 1.9% → 2.6% |

Windows CPU values are means of five one-second samples on either side
of each arm. The five-second WSL observations recorded zero active CI
workers throughout. The maximum observed one-minute load was 0.46.

Barn used Go 1.27.1 at source revision
`e74aebf2d74ec3d7271e5047c23e3a278aefbe71`. The driver was passed the
stock Debian WSL Toast executable at its copied path. The three inputs
had these SHA-256 digests in each arm.

| Input | SHA-256 |
| --- | --- |
| Linux Barn executable | `c2a54a8c66995dbbb486af5319a8312d4431ef45941362ce7515557eaa3d71da` |
| Stock Toast executable | `61dd1799d82f75e33cb9c42fe48bd1966199ad83fda2f6298e3a7f872cc613dd` |
| `Test.db` from moo-conformance-tests | `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e` |

Each cell is an arm's median in-MOO duration in milliseconds. The
percentage uses the mean of the two arm medians for each recorder state.

| Workload | Off 1 | On 1 | On 2 | Off 2 | On vs. off |
| --- | ---: | ---: | ---: | ---: | ---: |
| Integer arithmetic | 114.727 | 118.729 | 119.098 | 122.226 | +0.4% |
| Nested loops | 140.283 | 144.451 | 147.199 | 145.013 | +2.2% |
| Float arithmetic | 119.739 | 124.370 | 124.983 | 122.668 | +2.9% |
| Absolute value | 16.424 | 15.642 | 15.387 | 16.621 | −6.1% |
| Property reads | 99.738 | 106.038 | 102.136 | 103.852 | +2.3% |
| List indexing | 37.486 | 39.145 | 39.369 | 38.653 | +3.1% |
| Integer formatting | 172.831 | 160.141 | 161.466 | 174.507 | −7.4% |
| String concatenation | 2.971 | 2.931 | 3.337 | 2.902 | +6.7% |
| List append | 2.520 | 2.196 | 2.199 | 2.114 | −5.1% |
| No-op | 0.008 | 0.008 | 0.008 | 0.007 | +11.4% |

Of the six workloads with recorder-off medians above 30 ms, five had
observed increases of 0.4–3.1% and integer formatting was 7.4% lower.
The integer arithmetic control moved from 114.727 ms to 122.226 ms from
the first to the last arm. The no-op median was about 8 microseconds.
These results describe the ten expressions on this machine. The real
player workload measures a separate effect on command completion and
end-to-end harness latency.
