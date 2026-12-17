# Goal

Q, 2026-12-17: "Fully execute!" on all of [the scheduler plan](../plans/scheduler.md), with "pr your work as you go". Claude took this over from the Codex Astra session. Build first: the ready-index redesign together with the fork lock fix. The rest of the plan follows (Q: "THE AGREEMENT IS NOT TO DO THIS ONE THING!").

Astra's notes are leads, read and checked, neither ignored nor believed (Q).

## Outcomes

- [ ] Ready index: readiness updated on task transitions, with no scan of every unfinished task. The old scan stays in tests as the judge of winners and order.
- [x] Fork lock: the queue insertion leaves the world-wide quota lock, with the quota still exact. | Evidence: TestForkReleasesQueueLimitBeforeWaitingForScheduler failed on the old code (quota lock held while a fork waits for the scheduler) and passed three runs with the fix, alongside the fork and queue limit tests. No throughput measured yet.
- [ ] Both together at 64 players hold the higher rate in the long run with no failed commands and no growing delivery backlog.
- [ ] Workers and admission agree, so a granted turn runs.
- [ ] Bounded bypass for commands, physics and deliveries.
- [ ] Avoidable conflicts removed, then per-key prediction, selective admission and recovery.
- [ ] 32-player slowdown, first @go tick exhaustion and @who failures.
- [ ] Proof: gameplay, isolation, five paired trials at 8 and 32, current Mongoose Toast, capacity from 64 to 1000, report.

## State

Branch perf/ready-index from master after #2332 merged. The fork lock half is committed (engine/task_factory.go registerForkedTask and publishQueuedTask, engine/task_runtime.go drainForks). The sleeping half of the ready index is in engine/parked_index.go: Awake and NextParkedWake replace Unfinished in every scheduling entry point. It matched a full scan over 40 seeds of 600 random steps, and a pass over 5000 sleeping tasks went from 494420 to 161 ns (BenchmarkSchedulingWithSleepingWorld, one run). The ready backlog is still visited and re-sorted every pass. Astra's nine PRs (#2320, #2321, #2322, #2325, #2327 to #2331) are merged on GitHub. Their measurements are unverified.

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

## Surprises

engine/task_manager.go withBackgroundQueueSlot runs enqueue while holding queueAdmission, and scheduler Enqueue needs s.mu, which the scans hold.

## Next step

Replace the re-sort of the ready backlog with one FIFO per admission key, judged against the old ordering on identical randomized event streams. Then measure the fork fix and the index together.
