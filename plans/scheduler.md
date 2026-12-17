# Finish ready commands and keep the simulation moving

A player can wait almost 15 seconds for a command while other players keep talking. First make a turn at execution mean the task can actually run. Then reduce the amount of work Barn repeats.

This is a proposal against Barn master after #2318. Extend the [existing scheduler design](barn-transaction-scheduling-design.md#shared-admission-and-commit-grants-2026-09-18) and keep its service accounting, commit and lifecycle contracts. All thresholds below are proposed experiments. No speedup has been measured for them.

## What happened on Mongoose

Saved Debian captures in `/tmp/barn-capacity-1216/dec16/cp-<tag>-16` use `../WakeParallel.db` relative to the dec16 directory, SHA-256 `1c799f2b7cf409ad4ed40b81388d23806d4f26bf93f3a44c4591bbb14963a6e7`. These are in-process diagnostics, 16 workers, GC percent 400, no warmup, 15 s measurement and 15 s completion timeout. The mix by weight was look 35, say 30, inventory 10, who 10 and home 15. Keep boot and steady state separate.

| Tag | Players | Completed / submitted | Failed | Reported per second | p99 | Retry ticks / VM ticks |
|---|---:|---:|---:|---:|---:|---:|
| split8 | 8 | 3709 / 3709 | 0 | 245 | 213 ms | 61.16% |
| split28 | 8 | 3298 / 3298 | 0 | 219 | 256 ms | 47.59% |
| split | 32 | 4629 / 4635 | 6 | 304 | 434 ms | 27.77% |
| splitlarge | 1000 | 2061 / 2966 | 905 | 92 | 14.79 s | 43.49% |

The failed rows diagnose overload. They cannot establish capacity. At 32 players the reported p99.9 was 12,840.76 ms. All six failures were `say`, four timed out queued and two had unsettled execution at return. The 32-player tick profile attributes 45.69% cumulative ticks to `#410:say`. This profile measures MOO ticks. The separate process sample reports `cpu_utilization=29.72%` over 15.517 seconds, which cannot tell us which workers were idle at any particular instant.

### Reproduce the timeline from the saved data

Use `cp-split-16/sessions32.txt`, `sessions32-logs/latest.jsonl` and `contention.json` in that directory. Follow [workload diagnostics](../docs/workload-diagnostics.md). Filter the JSON lines by task ID 2141245360, preserve event order and match dispatch grants to background admission by duration and slice. Times below are local to the log.

1. At timeout the timeline read `elapsed=14.99712s retries=0 slices=3 in_slices=22.01ms vm=15.4ms`. It was still running. The last slice was subsequently logged and the task ended killed. The snapshot excludes the final accounting.
2. The external operation took `async_work=519105` ns. Its first resume waited `resume_queue=347910265` ns. The worst gap came **after** that resume. Slice two ended at 21:18:37.816718616.
3. A background admission of 18,531,300 ns was logged at 21:18:38.969917175 without a matching dispatch. The next dispatch at 21:18:52.342120556 reports `capacity_ns=10648955155 admission_ns=3565749721 lane_ns=0 held_ns=0 grant_ns=305452080`. Sampled reasons carry forward between scans. Keep the final grant separate and avoid counting it twice. A refund is plausible. The existing event does not identify its cause.
4. Strictly between those last two timestamps, count distinct task IDs with `msg=runtime phase`, `phase=slice`, `verb=say`. There are 1,161. This measures other tasks reaching a slice boundary, without asserting their arrival order or successful completion.
5. Two other tasks, 1178504193 and 1905976109, logged `set_wakeup` readmissions of 14,057,371,285 and 14,057,051,709 ns. A different `say` waited 9,290,738,283 ns inside readmission. These waits overlap. The affected command itself reported `readmission=0s max_gap=14.53967s` at timeout. A fix for either wait alone can miss the other.

### Where the scheduling decisions diverge

- **Toast.** The inspected [Mongoose branch source](https://github.com/MongooseMoo/toaststunt/blob/033824ec6e8c1b39972fb2ad7925410d01f74cae/src/tasks.cc#L1631-L1815) moves due work to programmer queues, tries eligible input before background work within the selected queue, services one task, charges whole elapsed seconds and [reinserts behind equal usage](https://github.com/MongooseMoo/toaststunt/blob/033824ec6e8c1b39972fb2ad7925410d01f74cae/src/tasks.cc#L395-L412). [External resumption](https://github.com/MongooseMoo/toaststunt/blob/033824ec6e8c1b39972fb2ad7925410d01f74cae/src/tasks.cc#L1326-L1340) enters the waiting list with time zero. The lesson is to make the selected turn usable. Keep Barn's parallel execution of independent work. This source comparison establishes no measured Toast lead.
- **Barn already prioritizes commands.** [Admission keys](../engine/admission.go#L18-L26) charge a continuation to its current programmer and mark command dependencies. [Ready ordering](../internal/admission/controller.go#L541-L573) leads with that mark. [Grant selection](../internal/admission/controller.go#L367-L405) compares service across principals and favors commands within a principal's background work. The default 3 to 1 class weights operate within a principal. A heavily used shared programmer can still wait. Check actual ledger values before attributing a delay to this.
- **A grant can miss the worker.** [Dispatch](../engine/scheduler.go#L486-L569) limits occupied workers and parked requests separately. A parked grant that finds the pool full or its preferred room busy is returned and queued work can rejoin the tail. [Admitted input](../engine/affinity.go#L213-L282) can execute on its caller when full. Removing that escape can deadlock progress. [NextWake](../engine/scheduler.go#L870-L879) relies on notifications at capacity. Check every return of capacity, including an unsuccessful handoff.
- **A worker can wait for a grant.** [VM preemption](../engine/task_slice_hooks.go#L61-L81) calls [Scope.Yield](../internal/admission/scope.go#L61-L93) after a 10 ms service quantum if there is a waiter. The VM keeps its transaction and physical lease. A pooled slice remains [counted in flight](../engine/affinity.go#L122-L163) until release. Lending admission can leave no place to run the beneficiary. The traces lack simultaneous worker states and the per-request ledger needed to quantify this.

## Implementation order

Use separate, independently reversible changes. Re-run the failing workloads after each change. Drop a proposed mechanism if the preceding measurement rules it out.

### 1. Prove where a runnable turn is lost

Start with a deterministic reproduction using the production assignment and admission paths. Fill a small pool with long slices, have them lend permits, complete an external command, then keep sending short input on other connections. Separately make a parked grant race the last worker and a busy room. Vary one shared programmer versus independent programmers, one versus multiple rooms, and principal limit one versus the default. Include a quiet case with no further arrivals to expose a missed wake.

Use existing runtime phases, task timelines, the conflict census, Go CPU profile and a short execution trace first. Fill only the missing joins in opt-in diagnostics. Carry one ready sequence across unsuccessful grants. Record selection, grant, start, reason for return, cancellation, readmission and release against that sequence. At the decision record occupied workers, workers waiting for readmission, active permits, eligible competitors and the winner's service relative to the waiter's. Count usable opportunities missed and oldest eligible age per class. Keep fields bounded and omit command text. Reconcile starts, cancellations, outstanding claims and returns at drain. Compare tracking off and on separately.

Decide which path to fix from the first divergent decision. A lost notification calls for a wake on the eligibility transition. A grant repeatedly returned for capacity calls for step 2. A queued request repeatedly losing selection calls for step 3. If the VM is executing uninterrupted, investigate that slice and its safe points first.

### 2. Make worker assignment and admission agree

First prototype a handoff in the existing scheduler. When an eligible scheduled command or its required dependency misses a worker, retain its original ready sequence and give it the next compatible opening before a new optional rollover or room preference. Consume the turn only on actual start. Recheck state, hard lane, readier, room, cancellation and admission under their current owners. If no grant is available, let another runnable task use the worker immediately. Reconsider on both permit and worker availability. Never hold a permit waiting for a worker, or a worker waiting for initial admission. Avoid a repeated immediate wake when every candidate is blocked.

If traces show workers stuck in readmission, first test promptly readmitting an existing VM when its return frees capacity for waiting work. Compare that with avoiding a voluntary lend when the only beneficiary requires the same unavailable worker. The latter must still allow input that can run on its caller, checkpoint drain and independent progress. Prove this without introducing a scheduler/controller lock cycle. Keep the existing VM, CPU clock, lease and transaction on their owning path. No new MOO suspension, publication, extra pool or unbounded goroutines.

**Deciding evidence** — lost grants per started slice, worker time waiting for admission, ready-to-start p99.9 and max, actual delivered replies. Reject if any quiet case requires another input to wake, a lane is violated or physics falls behind.

### 3. Put a limit on repeated bypass

Separate service owed to a principal from latency within its turn. [Linux EEVDF](https://docs.kernel.org/scheduler/sched-eevdf.html) illustrates that distinction. Barn can test it with existing accounting. Preserve player attribution for input and programmer attribution for scheduled work. Preserve service debt across short sleeps and refunds. Give a command dependency the same urgency only while it blocks the command.

Compare ordinary weighted selection with a bounded periodic turn for the oldest continuously eligible principal, rotating ties and choosing its oldest eligible request. Start by testing one such turn per pool width of successful grants under sustained contention. Apply the rule at both candidate selection and admission so one cannot undo the other. Include waiting VM readmissions and ordinary background work. Charge the full service used. Skip cancelled and blocked work, grant no extra credit for creating forks and keep the path work-conserving. Report maximum bypass in compatible starts for a fixed population. A bound on turns is conditional on available workers and safe points. It gives no wall-clock guarantee for blocking native work.

### 4. Remove avoidable conflicts before limiting concurrency

Run `barn_logs --contention <capture>/contention.json --reader say -n 3`. The 32-player report shows `#410:say <- #410:say attempts=172 only_pair_ticks=5176943`. At 1,000 it shows `attempts=1365 only_pair_ticks=28408058`. Both show a WAIF structure change from `#2585:ensure_room_chain@24` invalidating `#3815:session_for@9`. These are example sites. The pair totals span keys. Inspect actual identities and observed structure, membership, values and iteration order in the matching checkpoint. Replay same and distinct sessions. Fix false dependencies in Barn's validation or publication code at their source, with full observation preserved. Retain genuine dependencies.

Only for repeated, expensive, real collisions, compare these complementary experiments against the corrected baseline.

- [Yoo and Lee, sections 2.1–2.3](https://doi.org/10.1145/1378533.1378564) use recent abort history to adjust concurrency. Track wasted ticks alongside frequency. The 8-player samples lost 48–61% of ticks despite few aborted attempts. Use a bounded recent history per observed conflict group in this runtime.
- [Dragojević et al., Shrink, figure 4 and algorithm 1](https://doi.org/10.1145/1582716.1582725) use predicted overlap to narrow intervention. Start with the last actual conflicting key on a retry and an active writer. Shadow-score predictions on the next attempt first. Check false positives, memory and single-player cost. Figure 7 shows why this overhead matters.
- [Mönkeberg and Weikum, sections 2.1–2.2](https://www.vldb.org/conf/1992/P432.PDF) reconsider load at transaction boundaries. Reopen concurrency as conflicts subside, probe for recovery and allow overdue work through. Their lock ratio and cancellation policy do not transfer to Barn's optimistic transactions.

Prefer independent work while the colliding writer runs. Clear stale hints on completion or cancellation. Scope all hints to the store and runtime. Keep MVCC authoritative. Never serialize all speech, physics, users of a programmer, or independent databases. Reject any policy that improves retry percentage by doing less useful work.

### 5. Scale only the measured bottleneck

At 1,000 players the log reports `input=40m18.75947s` of overlapping waits over 22.659 s. Profile [controller selection and settlement](../internal/admission/controller.go#L367-L405), [ready scans](../engine/scheduler.go#L747-L823) and worker handoff against VM, GC and commit time. If queue scans dominate, compare selecting from eligible principal heads with the existing full scan, checking winner order against the old policy on identical event streams. If CPU is in MOO execution or allocation, address the owning path instead. Keep this separate from fairness changes.

## Proof before adoption

1. **Behavior first.** Replay typed-ahead login, movement and room descriptions, synchronous budget-sufficient `yin()`, true low-budget yields, `read()`, `suspend(0)`, command delivery forks, held tasks, external completion, cancellation, checkpoint/reload and shutdown. Check actual ordered replies, final locations, single delivery and persistent state. Preserve [input order](../builtins/tasks.go#L580-L598) and [real suspension ordering](../engine/scheduler.go#L637-L642). Test single-worker, principal-limit-one, saturated single-room and disjoint-room cases. Verify no double claim, leaked scope, duplicate effect, hidden failure or lost task. Run focused races, [managed conformance](../docs/mongoose-conformance.md) with capability admission and the documented WSL oracle first for uncertain behavior, plus [pinned Elle](../docs/elle-isolation.md) for isolation and lifecycle changes. Keep raw histories, manifests, nonzero coverage, verdicts and negative-control witnesses.
2. **Reproduce and compare.** Reproduce the original cold 8 and 32 player runs. Then alternate baseline and candidate in both orders for at least five paired steady-state runs per level, with 30 s warmup and 120 s measurement. Use fresh copies of the same checkpoint and sound catalog, identical command scripts, placement, seeds, distinct player identities, CPU budget and GC. Keep physics enabled. Separate diagnostic captures from timing. Record completed, aborted, unknown, late and unsettled outcomes through drain, service per player, p50/p95/p99/p99.9/max, CPU, memory, retries, overdue physics and simulated progress. Include every failed run.
3. **Check actual play against Toast.** Use the [paired TCP harness](../docs/workload-diagnostics.md#tcp-player-command-harness) on the same Linux host, localhost only, outbound disabled in both configuration and invocation. Pin the then-current Mongoose Toast branch and both executable hashes. Check sound, room delivery and command-specific results alongside first output and terminal acknowledgement. Compare committed goodput only with validated task outcomes on both engines. If the pinned observer cannot verify that Toast binary, label the result acknowledgement-only. Keep the branch comparison separate from conformance.
4. **Proposed first win.** Require zero incorrect, lost, timed-out or unsettled commands at 8 and 32 players. Aim for 32-player p99 below 250 ms and p99.9 below 1 s, with no player repeatedly skipped. At matched offered load, reject a repeatable regression above 5% in low-load goodput, physics completions or physics p99 lateness. Confirm the world reaches the same expected state. Target at least double the highest sustainable commands per second meeting these latency and correctness goals versus a fresh baseline. Report paired ranges and uncertainty.
5. **Establish capacity.** Sweep 64, 128, 256, 512 and 1,000 identities. Run both one-outstanding-command saturation and paced arrivals at fixed rates, measuring latency from intended send time and counting missed sends. Separate connected players from active command rate. Report the highest stable rate per level with bounded backlog, no incorrect or missing replies, healthy physics and stated resource limits. Preserve overload and recovery traces. Revert each unsuccessful experimental change independently and repeat the prior control. A peak from a failing cohort never qualifies.
