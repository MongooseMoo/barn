# Goal

Q, 2026-12-17: "Fully execute!" on all of [the scheduler plan](../plans/scheduler.md), with "pr your work as you go". Claude took this over from the Codex Astra session. Build first: the ready-index redesign together with the fork lock fix. The rest of the plan follows (Q: "THE AGREEMENT IS NOT TO DO THIS ONE THING!").

Astra's notes are leads, read and checked, neither ignored nor believed (Q).

## Outcomes

- [x] Ready index: readiness updated on task transitions, with no scan of every unfinished task. The old scan stays in tests as the judge of winners and order. | Evidence: TestBacklogDispatchMatchesFullScan matched 162121 starts over 3000 random workloads, 150 of which run by default. go test -race on engine, task and internal/admission and go test ./... passed. BenchmarkDispatchBacklog with 5000 waiting went from 1200256 and 3299750 ns to 5596 and 6456 ns in two runs. Gameplay not yet measured.
- [x] Fork lock: the queue insertion leaves the world-wide quota lock, with the quota still exact. | Evidence: TestForkReleasesQueueLimitBeforeWaitingForScheduler failed on the old code (quota lock held while a fork waits for the scheduler) and passed three runs with the fix, alongside the fork and queue limit tests. No throughput measured yet.
- [ ] Both together at 64 players hold the higher rate in the long run with no failed commands and no growing delivery backlog.
- [ ] Order. Next after this branch is measured (Q, 2026-12-17: "isn't 90% of the problem... the order at which the scheduler picks up the tasks?"). Choose what runs beside what by observed collisions, and finish paused work before starting new work, with a limit on skips.
- [ ] Workers and admission agree, so a granted turn runs.
- [ ] Bounded bypass for commands, physics and deliveries.
- [ ] Avoidable conflicts removed, then per-key prediction, selective admission and recovery.
- [ ] 32-player slowdown, first @go tick exhaustion and @who failures.
- [ ] Proof: gameplay, isolation, five paired trials at 8 and 32, current Mongoose Toast, capacity from 64 to 1000, report.

## State

Branch perf/ready-index from master after #2332 merged. The fork lock half is committed (engine/task_factory.go registerForkedTask and publishQueuedTask, engine/task_runtime.go drainForks). The sleeping half of the ready index is in engine/parked_index.go: Awake and NextParkedWake replace Unfinished in every scheduling entry point. It matched a full scan over 40 seeds of 600 random steps, and a pass over 5000 sleeping tasks went from 494420 to 161 ns (BenchmarkSchedulingWithSleepingWorld, one run). engine/backlog.go keeps ready tasks in one lane per admission key and Runtime.DispatchReady uses it. Astra's nine PRs (#2320, #2321, #2322, #2325, #2327 to #2331) are merged on GitHub. Their measurements are unverified.

Read in this tree: every scheduling entry point (Dispatch, Ready, ReadyBatch, NextWake) takes taskManager.Unfinished(), a fresh copy of the whole unfinished map, then loops over it under s.mu.

## Hypotheses

1. Scans under s.mu hold up worker release and forks, so a backlog feeds itself. Wrong if waits on s.mu stay small.
2. A paused VM's permit goes to a task with no free worker. Wrong if returned grants are as common with no paused VM.
3. Pauses hold transactions open and cause retries. Wrong if loss rate does not rise with pause time at equal ticks.
4. Physics under one programmer gets a shrinking share as players are added. Wrong if its share holds.
5. Astra's fork lock trial (its figures: 96 to 151/s, then 1023 failed commands) exposed slow delivery as the next bottleneck. Wrong if deliveries still pile up once the scans are gone.

## Decisions and why

Build the two halves together, because faster forks need faster delivery.

Ready index design:

- Task transitions mark the task dirty under a leaf lock. Each selection reclassifies only dirty tasks. The sources are notifyScheduleLocked, setReadierLocked, SetVM, and a readier's execution lease, which changes its children.
- Sleeping tasks sit in a timer heap keyed by wake time. Indefinite waits are in no queue.
- Ready tasks sit in one FIFO per admission key. Selection merges the FIFO heads by command first, then service ledger, then admission sequence. This is the order Order's stable sort gives over the whole ready list now.
- A task's admission key can change while it waits, because holdsCommand follows its readier. A readier change must re-key it without losing its sequence.

Backlog result: with 32 busy workers and 5000 ready tasks one Dispatch takes 1124819 ns, starts nothing and holds s.mu throughout (BenchmarkDispatchFullPoolOrdered, one run). readyLocked is 60% of the profile and the ordering 14%, so caching the order alone is not enough. A backlog task must be rechecked only after a transition.

Backlog design:

- A ready task leaves the awake set for the backlog: a FIFO per admission key with its admission sequence.
- Any transition (notifyScheduleLocked, readier change, kill, claim, SetVM) returns it to the awake set for one recheck, keeping its sequence.
- A readier's lease change or settlement marks the tasks it readied, since blocking and the command flag both follow the readier.
- With no free worker, Dispatch files newly awake tasks and stops.

Order kept on purpose, for the fairness stage to reconsider (Q approved keeping fairness changes separate in plans/scheduler.md):

- A task held while it waited goes ahead of its programmer's other tasks once it is ready again.
- A task that stops holding up a command keeps its place at the front.
- A refunded grant sends its task to the back.

One order differs: principals with exactly equal service now go by the age of their oldest task (TestBacklogTieOrder). The scan followed the leftovers of its earlier sorts.

Order design, not built. Hypothesis: the larger cost is running tasks together that collide, not who goes first. In the first master run at 8 players retry_waste was 2m21s of 6m52s of VM attempt time, and nearly all the top conflict keys were lost by physics set_wakeup and _after tasks.

- At each lane front, skip a task whose recently lost keys overlap the keys of a task now running, and take the next one that fits. Retry it when that task ends. Bound the skips.
- Wrong if the physics tasks all share a few keys, because then they are serial in any order. Check the overlap between pairs, not only the totals, before building.

Earlier attempts differ in when the task waits. experiments/2026-10-05-loser-property-reservation.md made a task already running wait for a property (459.6 to 428.1 commands/s, shorter tail), and the September hot lock did the same (421 to 132/s per the memory note). Neither chose a different task to start. The first record also warns that where every task writes the same property, ordering only decides who waits. ReserveConflicts in db/store/store_retry_keys.go already keeps the lost keys of a retrying slice, so the data exists.

## Surprises

A waiting task can become blocked without changing: a delayed fork it started comes due. The comparison test found this. holdBlockedBacklogLocked takes such a task back.


engine/task_manager.go withBackgroundQueueSlot runs enqueue while holding queueAdmission, and scheduler Enqueue needs s.mu, which the scans hold.

## Next step

The paired runs of master and this branch at 8, 32 and 64 players are writing to /tmp/barn-capacity-1216/ready-index/logs in Debian (run.sh there). Compare them, open the PR with the result, then measure key overlap between colliding physics tasks. Do not push while they run: CI shares the host.
