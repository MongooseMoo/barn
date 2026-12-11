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
retained bundle sizes, latency and load for each arm. The quiet matched
arms have not yet been measured.
