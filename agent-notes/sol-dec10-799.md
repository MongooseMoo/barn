<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Trace the historical SIGKILL and compare it with post-instrumentation runner evidence. | Evidence: November 29 cgroup OOM delta and matching previous-boot kernel PID, plus two later finding receipts and two successes with zero OOM deltas.
- [x] Verify current collection and record the supported infrastructure result. | Evidence: old-versus-new journal selectors on the runner, 11 focused Python tests and the ordinary Go heap collector test.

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

Keep #799 open for what drove the worker's anonymous growth. At the next organically occurring SIGKILL or high-RSS capture, pair the scoped kernel OOM record and its PID with that attempt's `runner-memory-NNN.log` counters and any `checkpoint-worker-heap-N.log` showing the same PID and timestamp. Distinguish sampled live heap allocations from anonymous RSS and from shared file cache. If a future OOM has no corresponding dump, preserve the job and kernel records; then check sampler/slot health before changing a threshold or resource limit. Existing samples and direct kernel evidence suffice to classify the November 29 incident, but there is no post-instrumentation OOM with worker allocation evidence in the inspected records.

Evidence: [November 29 run](https://github.com/MongooseMoo/barn/actions/runs/46293037214) · [December 5 run](https://github.com/MongooseMoo/barn/actions/runs/47549990953) · [December 6 run](https://github.com/MongooseMoo/barn/actions/runs/47595006659) · [December 9 run](https://github.com/MongooseMoo/barn/actions/runs/48139131973) · [December 11 run](https://github.com/MongooseMoo/barn/actions/runs/48653650165) · [cgroup v2 memory counter definitions](https://docs.kernel.org/admin-guide/cgroup-v2.html#memory-interface-files)

## Pull request draft

**Keep retained kernel OOM events visible after a runner reboot**

Read kernel transport records across the existing 24-hour window, including events from a previous boot. Keep the filter restricted to kernel OOM-kill records. On the compute guest, the original selector returned zero matches for the November 29 incident window, and the corrected selector returned the retained listener-cgroup OOM event. The runner-ops tests passed. Refs #799.
