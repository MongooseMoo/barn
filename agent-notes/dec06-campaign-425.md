<!-- codex-stop: 01a24e13-70de-7ef1-a35b-0150fd9c38d5 -->
- [ ] Record valid idle-host recorder comparisons for 1 and 16 players
- [x] Record bench_differ output and cohort validity | Evidence: four `exit 0` arms, `50/50` probes per engine per arm, successful and matching values, peak sampled WSL load `0.46`, and `workers=0` across all sixteen load receipts
- [ ] Commit measured evidence and draft PR text
- [ ] Watch PR checks if published by the parent

# Barn issue 425 benchmark evidence

## Goal

Measure recorder overhead on authorized benchmark hardware.

## State

Issue #425 asks for quiet-host off/on runs of `TestMongooseRealWorkload` at
1 and 16 players and `bench_differ.py`. GitHub reports #1891 as `MERGED`.
Its experiment recorded WSL load at least 18.48 across the differential
pair and two recorder-on 16-player failures in the prior real workload.
The branch base contains the recorder merge (`merge-base --is-ancestor`
exited zero). The workstation has both files named by Goodput and Debian
WSL has the stock Toast executable. The initial WSL reading was 3.75 at
one minute while Windows reported 66% CPU and two workstation runners
reported `busy=true`. These readings precede benchmark admission.

Built `engine.test` and `barn-linux` with Go 1.27.1 on Empiricist's Debian
WSL. Both Goodput input hashes matched. The raw evidence directory on that
host is `/root/.local/state/barn/issue-425-c7YL4lvm`. The Windows host reached
87.9% CPU over short samples during setup. The real-workload controller
reported `load=5.68 8.40 6.80 workers=8` at its first corrected check.

## Decisions and why

Run off/on/on/off sequentially to expose order effects. Use the existing
Goodput WSL load limit of 8, zero active WSL CI workers and a five-sample
Windows CPU mean of at most 20% at admission. Log load and active CI workers
every five seconds while running. Keep the private Mongoose inputs and raw
transcripts on Empiricist. The transfer to Hylozoist contained three listed
public inputs only (`barn-linux`, `Test.db`, `moo`).

## Surprises

Hylozoist has the pinned checkpoint but has no paired sound catalog at its
fixture path. The Mac runner VM reported no `/var/lib/barn-fixtures` and
3.3 GiB of memory. Empiricist is the candidate for the paired real workload.
The CPU sampler failed with `Invalid argument` when Hylozoist tried to run
PowerShell from a Linux-native directory. A probe from the mounted Windows
profile printed `42`. Both controllers now run the sampler from that profile.

## Differential result

The first quiet pair on Hylozoist exited `0` in both arms and each engine
parsed `50/50` probes in each arm. Off recorded load `0.25 → 0.33` and mean
Windows CPU `1.4% → 2.4%`. On recorded load `0.28 → 0.37` and mean Windows
CPU `3.1% → 1.7%`. Both arms recorded `workers=0` at the boundaries. Raw
results and in-arm observations remain under
`/root/.local/state/barn/issue-425-vHEcxBTh` on Hylozoist.
The reversed pair also exited `0` in both arms with `50/50` probes in
each lane. Its load readings were `0.34 → 0.42` and `0.39 → 0.46`.
The report comparison verified all timed evals succeeded and all result
values and workload definitions matched across runs. Recorded the four
sets of arm medians, WSL load and Windows CPU readings in the experiment.

## Next step

Wait for real-workload admission on Empiricist. Preserve all admitted
attempts and publish in-tree only the fixed-format measurements and verdicts.

## Draft PR

**Title** Record quiet-host flight recorder benchmark results

Four `bench_differ.py` arms on Hylozoist compared the same Barn binary with
recording off/on/on/off. Each arm exited `0` with `50/50` probes per engine
and matching values. Peak sampled WSL load was `0.46`, with zero active CI
workers at each observation. Five of the six workloads whose recorder-off
medians exceeded 30 ms took 0.4–3.1% longer with recording. Integer formatting
took 7.4% less time in this comparison.

The 1-player and 16-player real Mongoose cohorts are awaiting a quiet window
on Empiricist. The comparison will record completed, failed and unsettled
commands, goodput, latency, allocations and host load for each arm.

Refs #425
