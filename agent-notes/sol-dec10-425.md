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

The active Empiricist Debian WSL controller was PID 1184019, visible as `bash .tmp/issue-425-run.sh`. At handoff `paired.txt` did not exist, `1-on/admission.txt` was still growing, and its last sample was `2026-12-11T00:15:00-07:00 load=10.69 workers=7`. The coordinator is taking over monitoring while the controller waits. No unrelated process was stopped.

## Controller handoff

From this worktree in PowerShell:

```powershell
wsl -d Debian --exec bash -lc 'set -euo pipefail; root=/root/.local/state/barn/issue-425-quiet.MBGtlAJz; if test -f "$root/paired.txt"; then sed -n "1,12p" "$root/paired.txt"; else echo pending; fi; for arm in "$root"/[0-9]*; do tail -3 "$arm/admission.txt"; if test -f "$arm/load.txt"; then tail -3 "$arm/load.txt"; fi; done; ps -eo pid,ppid,stat,args | sed -n "/bash [.]tmp\/issue-425-run[.]sh/p"'
```

The controller appends a line for each qualifying arm to `paired.txt` and
leaves each attempt's `raw.txt`, `load.txt` and `admission.txt` in its own
directory. Two valid lines indicate a complete pair. Check the controller
process and any owned `engine.test` child before recovery. If both are gone
and the pair is incomplete, retain the directory and start the same
`wsl -d Debian --exec bash .tmp/issue-425-run.sh` command from this worktree.
A restart writes to a fresh evidence directory. Use
`.tmp/issue-425-audit.py` with the two Linux arm paths to recheck denominators,
load, rates, latencies and allocation counts.

## PR draft

**Title** Record real Mongoose flight recorder acceptance evidence

**Body** Record the earlier Empiricist Mongoose cohorts and identify which
met the idle-host requirements using the original five-second load receipts.
Verify the recorder route, automatic snapshot policy and unchanged managed
conformance with recording off. Retain opt-in defaults while the matched
quiet-host real-workload comparison is pending. Refs #425.
