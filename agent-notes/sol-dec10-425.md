<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Verify earlier functional evidence | Evidence: six focused recorder tests passed on current master and PR #1891's four managed conformance shards and suite succeeded.
- [ ] Measure or independently verify real recorder off/on at 1 and 16 players
- [x] Document overhead, limitations and defaults | Evidence: experiment records differential measurements, real-workload exclusions and opt-in recommendation.

## Goal

Complete flight recorder overhead evidence for #425.

## State

Empiricist's earlier controller finished all four ordered arms. All workloads passed with zero failed and unsettled commands. Load receipts and raw fingerprints must establish comparison eligibility.

## Decisions and why

Reuse valid captures where available. Preserve unstable or loaded cohorts in the record.

## Surprises

Earlier handoff noted pending results, but the host already has four full arm logs.

## Next step

Audit every in-arm load receipt, report order effects and verify recorder functionality.

Each existing real arm exited 0. Three had peak WSL loads of 26.25, 31.95 and 26.14 and eight active CI workers. The quiet off arm peaked at 3.00 with no CI workers. Its 1p and 16p denominators were 1697/1697 and 9989/9989. Two loaded on arms each reported two one-player uncaught exceptions. The new controller at `/root/.local/state/barn/issue-425-quiet.MBGtlAJz` validated the prior binary and fixture fingerprints, then began waiting for zero active workers and load below 8. It also checks Windows CPU means at both boundaries.

The earlier controller stopped without a complete pair. The recovered Empiricist Debian WSL controller is PID 2813166, visible as `bash .tmp/issue-425-run.sh`, with evidence at `/root/.local/state/barn/issue-425-quiet.WKSw6W1S`. At 17:04:07 MST, attempt 27-on was at `load=1.21 workers=1`. No accepted pair was present. The earlier 26 attempts remain available, including arms 1 and 17 whose otherwise quiet receipts each recorded a worker during the measurement. No unrelated process was stopped.

## Controller handoff

From this worktree in PowerShell:

```powershell
wsl -d Debian --exec bash /mnt/c/Users/Q/code/barn-sol-dec10-425/.tmp/quiet-chain-status.sh 425
```

The controller appends a line for each qualifying arm to `paired.txt` and
leaves each attempt's `raw.txt`, `load.txt` and `admission.txt` in its own
directory. The prior eligible off arm completed at 02:21:26 UTC on December
7, with the same binary and workload inputs. A qualifying on arm can be
matched to that baseline with the date separation shown. Record both arm
paths in `matched-pair.txt` for downstream controllers and verify #425
quiescence before admitting another workload. Check the controller
process and any owned `engine.test` child before recovery. If both are gone
and the pair is incomplete, retain the directory and start the same
`wsl -d Debian --exec bash .tmp/issue-425-run.sh` command from this worktree.
A restart writes to a fresh evidence directory. Use
`.tmp/issue-425-audit.py` with the two Linux arm paths to recheck denominators,
load, rates, latencies and allocation counts.

Attempt 27-on admitted at 18:36:34 MST, with `load=1.60 workers=0` and
mean Windows CPU 9.48%. CI began during the run. It recorded peak load
14.49 and four active workers, then exited `0` with `loaded=1`. At
18:49:38 MST, attempt 28 remained in admission at `load=2.52 workers=1`.

## PR draft

**Title** Record real Mongoose flight recorder acceptance evidence

**Body** Record the earlier Empiricist Mongoose cohorts and identify which
met the idle-host requirements using the original five-second load receipts.
Verify the recorder route, automatic snapshot policy and unchanged managed
conformance with recording off. Retain opt-in defaults while the matched
quiet-host real-workload comparison is pending. Refs #425.
