<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Inventory the historical exit evidence and reporting path | Evidence: public UTC progress and machine records below.
- [x] Verify the reporting contract with inert diagnostics | Evidence: synthetic exit 2 and the runner/reporting unit suites.
- [x] Prepare the committed evidence and draft | Evidence: this tracked draft.
- [x] Correlate the two November 11 windows with retained guest and hypervisor records | Evidence: guest and serial-console OOM records agree on the slot 4 victim at 21:07:17 UTC, and the guest listener and GitHub agree on that job's outcome. The first window has no matching guest kernel event.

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

The common host and repeated near-simultaneous slowdowns establish a shared infrastructure symptom. The earlier issue write-up aligns different attempts by elapsed counters and directly attributes exit 2 to the 60-second watchdog. Go 1.27.1's `internal/fuzz/worker.go` has that watchdog, and its coordinator message covers other unexpected worker terminations. The host telemetry below identifies a later slot 4 memory kill. The earlier exits and the slot 3 command exit retain their original attribution uncertainty.

## Verification and draft

The observer records before, highest-memory, and after samples plus the longest observation interval with UTC endpoints. The interval includes normal polling and observation delay. Shared cgroup counters describe the runner, with no per-process attribution. Samples use the existing retained log path. An inert subprocess printed `synthetic worker diagnostic` and the observer returned and recorded exit 2. All three pressure fields and a positive observation interval appeared in .tmp/765-observer-synthetic.log. Debian passed all 16 memory tests and 36 reporting tests using stub commands. The initial Windows reporting invocation failed to run the Bash fixtures correctly.

**Capture runner pressure when native test workers stall**

Use the bounded runner observer on the command-line and database-read lanes. Record CPU and I/O pressure alongside memory telemetry and the longest observation interval, and preserve the original command exit status. Keep both historical issues open while the parser and infrastructure causes remain unresolved.

Refs #765 and #761

## Historical host telemetry

The compute guest retains the November 11 boot and the hypervisor retains the guest's serial console from November 7. The hypervisor's ordinary journal begins on November 12 at 22:23:50 UTC. At November 11 21:07:17.125904 UTC the guest kernel reported `CONSTRAINT_MEMCG` on the shared `barn-fuzz.slice` and selected a slot 4 `format.test` process. The hypervisor's guest console recorded the same victim. That event falls within 0.30 seconds of the command lane's public exit receipt, but the kernel identified a different process.

The guest boot spans 09:17:06 UTC on November 11 through 03:06:47 UTC on November 12. The serial console places its boot at 09:17:03 and the next guest boot at 03:07:48. The two incident windows are on that same guest boot. The hypervisor's normal journal lacks November 11 and its oldest retained CPU and disk archive is December 3. The guest has no retained sysstat or atop samples for the date. Read-only queries across the full job windows (17:53–18:25 and 20:37–21:12 UTC) found no relevant recorded guest I/O error, stall, balloon event, or listener restart. The immediate incident windows had no matching guest cron, apt, trim, or sysstat service event. The host records cannot resolve its CPU, disk, scheduled activity or balloon conditions on November 11.

In the first window the listener saw the two jobs start and report failure at 18:23:45.580843 and 18:23:48.930374 UTC. No guest kernel OOM matches 17:53–18:25 UTC. The earlier #761 job on slot 2 failed at 10:50:11.085591, and the paired command job succeeded at 10:51:30.360552. The guest kernel yielded no matching event from 10:19–10:52 UTC either.

In the follow-up window `builtins.test` invoked the OOM killer at 21:07:16.240620 UTC. The guest recorded usage and limit both at 14,680,064 KiB, then killed slot 4 PID 662179 (`format.test`, 1,772,676 KiB anonymous RSS) at 21:07:17.125933. The serial console repeated that victim at 21:07:17.671488. The slot 4 database job's native step ended at 21:07:17, and its listener reported the job failed at 21:07:31.268046. That matches the final database failure, which follows the earlier 20:56:28 exit already in the public record. The slot 3 command test was a separate process and its job ended at 21:11:32.307457. The shared cap was exhausted during that command failure, but the kernel did not kill a command process. These records establish memory exhaustion and the database kill, with no attribution for the initial 20:49 or 20:55 slowdowns or the earlier worker exits. [Database job](https://github.com/MongooseMoo/barn/actions/runs/43087028220/job/130754076983) · [Command job](https://github.com/MongooseMoo/barn/actions/runs/43087028220/job/130754077005)

The slot 4 listener resumed taking work at 21:08:32 and completed its next job at 21:08:42. The slot 3 listener took another job at 21:11:33. The guest subsequently logged two more `format.test` kills under the shared cap before its overnight reboot. The boot log verifies the guest grew from 16 to 32 GiB at 03:07 UTC on November 12. #776 also reduced workers per lane from six to four. Two shared-slice `vm.test` OOMs at 11:33 and 15:28 UTC after the resize show that the capacity increase alone did not prevent recurrence. #807 merged at 18:16 UTC and installed a per-listener limit in the repo alongside the shared cap. #810 addressed a separate November 12–14 host-reboot recovery failure, and the active host service is enabled. #858 moved the temporary files to tmpfs, and #1659 enabled free-page reporting for host pressure. The current machine reports one active listener, a 30 GiB shared guest slice cap, and an active host service with a 6-CPU quota and 10 GiB memory limit. These later changes and recovery records do not identify the cause of the unresolved attempts. [Capacity change](https://github.com/MongooseMoo/barn/pull/776) · [Per-listener limit](https://github.com/MongooseMoo/barn/pull/807) · [Boot recovery](https://github.com/MongooseMoo/barn/pull/810) · [Tmpfs](https://github.com/MongooseMoo/barn/pull/858) · [Free-page reporting](https://github.com/MongooseMoo/barn/pull/1659)

For the PR update, record the confirmed slot 4 shared-slice OOM and distinguish it from the still-unattributed failures in #765 and #761. The existing pressure capture remains applicable to those unresolved cases.
