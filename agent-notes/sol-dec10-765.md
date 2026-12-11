<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Inventory the historical exit evidence and reporting path | Evidence: public UTC progress and machine records below.
- [x] Verify the reporting contract with inert diagnostics | Evidence: synthetic exit 2 and the runner/reporting unit suites.
- [x] Prepare the committed evidence and draft | Evidence: this tracked draft.

## Goal

Determine what the exit-status-2 records support for #765 and related infrastructure evidence in #761.

## State

[Run 43062378082](https://github.com/MongooseMoo/barn/actions/runs/43062378082) failed both FuzzCommandLine and FuzzReadDatabase on distinct self-hosted runner slots 3 and 4. The issue review treated the per-command elapsed counters as evidence of coincident throughput collapses. The public job timestamps put its cited second collapse at 18:06:45 UTC for command and 18:08:42 UTC for database. [Run 42993955078](https://github.com/MongooseMoo/barn/actions/runs/42993955078) failed FuzzReadDatabase on slot 2 during a separately reported multi-lane collapse. The later [run 43087028220](https://github.com/MongooseMoo/barn/actions/runs/43087028220) also failed both targets. Their shared exit symptom is established. The cited counters and slot labels do not identify a shared resource or a parser-level trigger.

Merged #856 provides native worker stderr capture for both packages. It landed after these receipts. Merged #858 moved fuzz temp files to tmpfs for a separately diagnosed checkpoint I/O stall. The current native workflow attaches bounded cgroup observations only to the checkpoint target. Extend that existing diagnostic to the two recorded lanes and retain CPU, memory and I/O pressure alongside observation gaps so future multi-lane stalls can be compared without speculative attribution.

## UTC job evidence

The public job setup logs identify machine `barn-compute` on both slots in each shared run.

| Observation | Command slot 3 | Database slot 4 |
| --- | --- | --- |
| November 11, first shared slowdown | 18:05:09.597 at 27 executions/sec | 18:05:09.846 at 12 executions/sec |
| November 11, worker exit in that run | 18:08:28.096 | 18:10:12.242 |
| Same run, next command attempt | 18:08:43.544 at 28 executions/sec | 18:08:42.853 at 25 executions/sec |
| Follow-up run, shared slowdown | 20:49:19.276 at 94 executions/sec | 20:49:19.627 at 56 executions/sec |
| Follow-up run, another shared slowdown | 20:55:07.387 at 41 executions/sec | 20:55:07.626 at 13 executions/sec |
| Follow-up run, worker exit | 21:07:17.423 | 20:56:28.144 |

Evidence: [original command job](https://github.com/MongooseMoo/barn/actions/runs/43062378082/job/130668189920), [original database job](https://github.com/MongooseMoo/barn/actions/runs/43062378082/job/130668189830), [follow-up command job](https://github.com/MongooseMoo/barn/actions/runs/43087028220/job/130754077005), [follow-up database job](https://github.com/MongooseMoo/barn/actions/runs/43087028220/job/130754076983). The first #761 database worker exited at 10:39:46.145 UTC after multiple low-throughput reports. [Earlier database job](https://github.com/MongooseMoo/barn/actions/runs/42993955078/job/130433345197)

The common host and repeated near-simultaneous slowdowns establish a shared infrastructure symptom. The earlier issue write-up aligns different attempts by elapsed counters and directly attributes exit 2 to the 60-second watchdog. Go 1.27.1's `internal/fuzz/worker.go` does have that watchdog, but its coordinator message also covers other unexpected worker terminations. The staggered exits and missing worker traceback leave the watchdog hypothesis and actual CPU, memory, storage or host cause unresolved.

## Verification and draft

The observer records before, highest-memory, and after samples plus the longest observation interval with UTC endpoints. The interval includes normal polling and observation delay. Shared cgroup counters describe the runner, with no per-process attribution. Samples use the existing retained log path. An inert subprocess printed `synthetic worker diagnostic` and the observer returned and recorded exit 2. All three pressure fields and a positive observation interval appeared in .tmp/765-observer-synthetic.log. Debian passed all 16 memory tests and 36 reporting tests using stub commands. The initial Windows reporting invocation failed to run the Bash fixtures correctly.

**Capture runner pressure when native test workers stall**

Use the bounded runner observer on the command-line and database-read lanes. Record CPU and I/O pressure alongside memory telemetry and the longest observation interval, and preserve the original command exit status. Keep both historical issues open while the parser and infrastructure causes remain unresolved.

Refs #765 and #761
