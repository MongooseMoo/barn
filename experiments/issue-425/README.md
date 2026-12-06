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
can be attributed to the recorder. The real-workload and differential
idle comparisons remain open.
