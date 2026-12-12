<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace the historical SIGKILL and compare it with post-instrumentation runner evidence. | Evidence: November 29 cgroup OOM delta and matching previous-boot kernel PID, plus two later finding receipts and two successes with zero OOM deltas.
- [x] Verify current collection and record the supported infrastructure result. | Evidence: old-versus-new journal selectors on the runner, 11 focused Python tests and the ordinary Go heap collector test.
- [x] Verify the post-change operating record and disposition. | Evidence: 13 successful checkpoint jobs, four failed then clean retries with no OOM deltas, and no demonstrated repair of the original per-listener limit or allocation path.

## Goal

Determine which runner evidence explains the historical SIGKILL and whether the current instrumentation can distinguish its cause in a later incident. Use existing off-workstation outputs only.

## Historical cause

The November 29 checkpoint job ran off-workstation on `mongoose-barn-fuzz-2`. Its retained second-attempt diagnostics reported `memory.current=12884873216` against `memory.max=12884901888`, with `anon=12763369472`; `oom_kill` moved from 0 to 1 and `oom` from 0 to 6. The guest's retained kernel journal at 19:38:30 UTC independently reported `CONSTRAINT_MEMCG`, matching the runner service cgroup, and identified killed `vm.test` PID 362415 with `anon-rss:11101012kB`. The immediate SIGKILL cause was the listener cgroup reaching its limit, with almost all sampled memory anonymous. Those records identify the process and memory class but contain no heap attribution.

## Current evidence

The Dec 5 and Dec 6 checkpoint jobs had native-finding receipts and no `oom_kill` change across either attempt; each second attempt exited 0. The Dec 9 and Dec 11 checkpoint jobs completed successfully on `mongoose-barn-fuzz-1` with no OOM change. Their cgroup peaks were 6,625,202,176 and 6,982,725,632 bytes, of which 1,875,062,784 and 1,848,320,000 bytes were anonymous at those samples. The inspected post-#1767 archives have runner-memory logs with absolute timestamps and no per-worker threshold dump. Absence of a dump does not establish that any particular worker stayed below the threshold. Archive reads used HTTP byte ranges to extract only runner diagnostic members.

The guest journal had no OOM records after #1767 merged on December 5 through the read at 08:03 UTC on December 11. The active listener still reports a configured 12 GiB cap; the guest currently reports 7,952 MiB total RAM and zero swap with only one listener active. Distinguish that current configuration from the historical cgroup-limited event. No requirement to resize or reprovision follows from the records.

## Confirmed collection defect

The 24-hour runner status used `journalctl -k`, which implies current boot. A retained OOM before a guest reboot disappears from that query even if it is still in the requested interval. The November 29 journal query with the old selector returned no matching event on the current boot; replacing it with `_TRANSPORT=kernel` found PID 362415 in the retained boot. The status command now uses that explicit transport field and continues to filter kernel `oom-kill:` lines.

The existing test had required `-k`; it now checks the explicit kernel transport, 24-hour interval, and absence of a boot restriction. All nine runner-ops tests and both runner-memory observer tests passed. `TestCheckpointWorkerHeapCollector` passed as an ordinary Go test (`ok github.com/MongooseMoo/barn/vm 0.016s`). An initial broad Python memory-test selection reached the unrelated public-input replay test. I interrupted it when that case appeared, verified no matching process remained, and reran only the two runner-memory observer cases. No target input content was inspected or retained. No fuzz job or crash reproduction was started.

## Next diagnostic path

The issue body and all 13 comments are automated infrastructure receipts. The initial report and all repeats give the same SIGKILL signature, with no recorded input. The latest receipt is November 29. Historical heap allocation attribution is a useful diagnostic but the issue text gives no separate requirement for it. The merged #1767 investigation set a higher bar for closing: establish the cause and its resolution.

GitHub checkpoint job records since #1767 merged through the last completed report at 06:07 UTC December 11 show 13 successes and four failures, all on `mongoose-barn-fuzz-1`. The last 12 completed checkpoint jobs were consecutive successes, from [December 7](https://github.com/MongooseMoo/barn/actions/runs/47731198425) through [December 11](https://github.com/MongooseMoo/barn/actions/runs/48653650165). All four failures had a subsequent attempt that exited zero, including the two additional [midday](https://github.com/MongooseMoo/barn/actions/runs/47635594655) and [evening](https://github.com/MongooseMoo/barn/actions/runs/47680043210) December 6 runs (each recorded exit codes 1, 0). The workflow-wide conclusion includes unrelated lanes and is unsuitable for this comparison.

The operator moved to one active runner and set `FUZZ_MAX_PARALLEL=1` on December 2. #1671 restored controller compatibility with that setting, which governs matrix concurrency. It does not lower the checkpoint job's per-target worker count or cap its heap. #1659 stages guest free-page reporting for host pressure and explicitly preserves guest cgroup limits. #1994 handles separate Python comparator exhaustion on CI guests. #1767 adds telemetry. None of those patches directly changes the listener cgroup constraint or the killed worker's allocation path.

The additional December 6 archives had four attempts and no worker profile members. All four attempts show `oom_kill=0->0` and sampled peaks between 4,655,808,512 and 5,033,570,304 bytes. The strongest same-era contrary job record is an earlier [failed job on runner 4](https://github.com/MongooseMoo/barn/actions/runs/46797569442), which still used the 12 GiB limit, but contained exits 1, 1, 0 with `oom_kill=0->0` on every attempt. No November 29 attribution beyond PID and anonymous RSS is recoverable from the checked records.

Proposed issue disposition: keep #799 open because the one-runner configuration and sustained successes demonstrate mitigation, while the original cause was a single listener reaching its own active cap and no verified change addresses that mechanism. Heap attribution would establish what to fix if the mechanism recurs; it is not a standalone requirement if a protective change can be demonstrated independently. At the next naturally occurring high-RSS capture or SIGKILL, pair the kernel event and PID with the existing worker-heap and runner-memory timestamps. A missing dump on a recurrent OOM would justify checking sampler and dump-slot health first.

Evidence: [November 29 run](https://github.com/MongooseMoo/barn/actions/runs/46293037214) · [December 5 run](https://github.com/MongooseMoo/barn/actions/runs/47549990953) · [December 6 run](https://github.com/MongooseMoo/barn/actions/runs/47595006659) · [December 9 run](https://github.com/MongooseMoo/barn/actions/runs/48139131973) · [December 11 run](https://github.com/MongooseMoo/barn/actions/runs/48653650165) · [cgroup v2 memory counter definitions](https://docs.kernel.org/admin-guide/cgroup-v2.html#memory-interface-files)

## Pull request draft

**Keep retained kernel OOM events visible after a runner reboot**

Read kernel transport records across the existing 24-hour window, including events from a previous boot. Keep the filter restricted to kernel OOM-kill records. On the compute guest, the original selector returned zero matches for the November 29 incident window, and the corrected selector returned the retained listener-cgroup OOM event. The runner-ops tests passed. Refs #799.
