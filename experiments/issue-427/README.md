# Failed-command replay overhead

## Quiet VM comparison

The Mac mini ran six sequential native Darwin/arm64 arms on eight logical
CPUs with Go 1.27.1. The control was the feature's parent, `84849e5e`. The
candidate used the replay implementation, the map insertion-order fix and
the benchmark's opt-in capture switch. The arm order was baseline off,
candidate off, candidate on, candidate on, candidate off, baseline off.
Every arm exited 0 and reported all 22 workloads. Peak sampled one-minute
load ranged from 1.90 to 2.55 against a cutoff of 4. There was no other
campaign measurement on the Mac during these arms.

Build the two VM test binaries once per revision. Run each from the same
host with `-test.run '^$' -test.bench '^BenchmarkVM$' -test.benchmem
-test.benchtime 400ms`, `GOMAXPROCS=8`, and set
`BARN_VM_BENCH_REPLAY_CAPTURE=1` in the candidate-on arms only. This mode
attaches the real read collector and ambient tape to each fresh VM
transaction. The VM expressions return normally, so no bundle is encoded
or written.

| Binary | SHA-256 |
| --- | --- |
| Baseline | `3557a836767e657374025ad89d33d7ab685c8568ce89814cc5299894911eddb2` |
| Candidate | `9ce5e4ab4f2c374b43f39bd0492dd43cdddab9ba6b1cee34e94d72834bbcb62f` |

The [22 workload medians](vm-quiet-macos-arm64.csv) report time, bytes and
allocations. The capture-off candidate ranged from −3.23% to +5.26% in
time versus baseline across the workloads. Two arms per state establish
the observed range, with limited power to distinguish small effects from
run-to-run noise.

Capture-on `tostr_200k` took 52.27 ms versus 29.69 ms off (+76.03%).
It allocated 92.46 MB and 799,968 allocations per operation, compared
with 14.14 MB and 399,932 allocations off. The catalog describes
`tostr` as ambient because formatting can depend on runtime state.
This synthetic workload calls it 200,000 times in one slice and therefore
measures repeated tape entries. Capture-on `builtin_abs_200k` took
15.00 ms versus 14.89 ms off. These are VM-path costs and do not measure
real command overhead or bundle sizes.

Raw output and load receipts remain in `/Users/q/barn427-vm.lyntuyxo` on the
Mac mini and in the private measurement worktree under
`.tmp/issue-427-vm-results`.

## Real Mongoose workload

The Mac mini does not have a matching sound catalog for its staged
checkpoint. The private Empiricist pair uses the Goodput workflow's
December 6 checkpoint and November 9 sound catalog. It retains submitted,
acknowledged, failed and unsettled counts, replay eligibility reasons,
retained bundle sizes, latency and load for each arm.

Six qualifying arms ran in baseline, off, on, on, off, baseline order.
One earlier off attempt finished but was excluded after CI became active.
The accepted arms had zero active CI workers, peak Linux load at or below
6.77, and Windows CPU means from 5.39% to 18.32% at the start and end
checks. They used the same 515 valid player candidates, the same 16
room placements, and the same command weights and configuration
(GOMAXPROCS 16, warmup 5 seconds, measurement 30 seconds per cohort).
The test followed the production command task entry point.

| Players | Mode | Completed by arm | Commands/s | p50 ms | p99 ms | Allocations/command | Bytes/command |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | Baseline | 1,645 / 1,850 | 58.23 | 12.545 | 81.015 | 30,500.5 | 5,256,459.5 |
| 1 | Off | 1,683 / 1,826 | 58.46 | 12.500 | 71.850 | 28,871.5 | 4,873,690.5 |
| 1 | On | 1,441 / 1,640 | 51.35 | 14.225 | 109.515 | 42,753 | 7,497,535 |
| 16 | Baseline | 6,875 / 6,119 | 214.39 | 23.420 | 565.385 | 16,732 | 2,677,350.5 |
| 16 | Off | 6,564 / 7,133 | 226.66 | 23.800 | 540.450 | 16,458 | 2,634,184 |
| 16 | On | 6,118 / 6,162 | 203.04 | 24.790 | 635.015 | 18,684 | 2,914,438 |

Each pair of completion counts is shown in run order. All submitted
commands completed. Failed and unsettled counts were zero in every accepted
cohort. The other columns are medians across the two arms per state.
Capture-off median goodput was +0.40% at one player and +5.72% at 16 players,
within the control arm spreads of 54.82–61.63/s and 201.73–227.05/s.
Capture-off median p50 changed by −0.36% and +1.62%. Median p99 improved
11.31% and 4.41%. The two arms per state limit the precision of those
estimates, especially with background exceptions varying across runs.

Capture-on versus capture-off median goodput fell 12.16% and 10.42%.
Median p50 rose 13.80% and 4.16%, and p99 rose 52.42% and 17.50%.
Allocations per command rose 48.08% and 13.53%, and bytes per command rose
53.84% and 10.64%. Those are observed whole-process costs of the two
capture-enabled arms, with naturally occurring errors.

The recorder observed 8,021 reportable exception outcomes across both
capture-on processes. It recorded 8,007 outside foreground commands, nine
with failed commits, and five native exceptions. None qualified (0/8,021),
so the workload produced no bundle sizes. The denominator spans the two
capture-on processes, including setup and background work. The cohort
metrics sample a shorter window. A separate ordinary foreground fixture
produced a 3,323-byte eligible bundle after reading an inherited property,
calling `time()` and `random()`, and raising `E_INVARG`. The standalone CLI
reported `replay matched` from an empty directory. The real cohort and its
quiet-host receipts are retained privately.

The measured candidate and control predate the later master integration.
The integration retains replay's eligibility and ambient-call handling.
Master's pure native `typeof` fast path adds no tape entries, and the WAIF
class memo still requires an opened WAIF image, which makes the slice
ineligible. The later scalar loop and property lookup optimizations can
change execution costs. The throughput and allocation figures above
describe the executable pair that actually ran.
