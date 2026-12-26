# A player's command waits behind the player's own background work

## Goal

Goodput fails on node7 because one command by player #249 takes over ten seconds. Fix the cause in Barn's admission controller.

Plan: "let's trace down the goodput failure"

- [x] Reproduce it: `sbatch own.sh` on node2. Done when #249's command times out. | Evidence: "player=#249 say -> timeout", completed per player min=7 max=1230. Node7 failed the same way twice.
- [x] Write a failing test: `go test ./internal/admission -run TestAgedTurnRuns`. Done when it fails on master. | Evidence: "grant 5 went to the player's old background work, not to its waiting command".
- [x] Fix `dispatchLocked`: `go test ./internal/admission`. Done when all pass. | Evidence: ok.
- [x] Compare old and new: `sbatch sched.sh 3` on the cluster. Done when the new one has no timed-out command and #249 completes far more commands. | Evidence: 6 samples of the fix on head1, node2 and node3, none with a timed-out command, 283 to 439 commands/s, slowest player 29 to 170 commands; master 4 samples, 2 with a timeout, 153 to 201/s, slowest player 2 to 25.
- [ ] Open and merge the pull request: `gh pr create --repo MongooseMoo/barn`. Done when it is merged.

## Cause

- The admission controller shares service between principals. A player's commands (class Input) and background tasks charged to the same object number share one principal.
- In the 2026-12-24 world #249 owns `#53379:flow` and `#36934:run_queue` and had 14 queued tasks. That uses up the principal's service, so ordinary selection always prefers other players.
- Only the periodic "aged" turns are left. They chose the principal's oldest request of any class, so the command waited behind the whole backlog.

## Decisions and why

- On an aged turn, choose between Input and Background by the class ledgers, as ordinary selection does (Input weight 3, Background 1). Background keeps its part, so it does not starve.
- Within Background nothing changes. `TestBypassBoundedPeriodicTurnRotatesTiesAndPicksOldestRequest` requires the oldest first there, also before a newer suspended command.

## State

- Version 1 (class ledgers on aged turns only): one run, no timeout, but the slowest player still completed only 9 commands in 30 s.
- Version 2 also ranks a principal's Input against other principals by Input service alone (`rankOf`), and `shareWithBackgroundLocked` keeps Background its part of the principal's turns.
- Old against version 2, one pair each on node2 and node3: 163 to 250 and 155 to 237 commands/s. #249 no longer timed out, but both version 2 samples failed on two `say` commands of another player (#330, #527). Not solved.
- The small test `TestPlayerWithBusyBackgroundGetsAsManyCommandTurns` fails on master (72 turns against 428) and passes on both versions, so it does not separate them.
- `detail.sh new2` (Slurm 893, 894) records the timeline of a command that times out.

- Cause of the other players' timeouts, from the timelines (`detail-head1.txt`): once a command suspends, `backgroundAdmissionKey` charged the rest of it to the programmer of the verb it stopped in, often #249, #13505 or #14322. #319's `say` waited 2.9 s for admission, 5.0 s for readmission after its quanta, and 9.7 s in the backlog before that.
- Version "simple": version 2, and a suspended command goes on as its player (`t.Owner`). All admission and scheduler tests pass.
- Version "full" (not committed, kept in the session scratchpad): also ranks continuations by a ledger of awaited work and alternates the aged turns. It breaks the 3:1 sharing test and the bypass test, so it cannot be merged as it is. It runs only to show whether #249's own continuations need more.

- node2, two samples each, none with a timed-out command: simple 283 and 351 commands/s, slowest player 94 and 157 commands; full 307 and 323, slowest 60 and 65. Master's four samples: 153 to 201 commands/s, slowest player 2 to 25, two of four with a timeout. "Full" adds nothing, so it is dropped.

## Next step

Open the pull request, fix whatever its checks find, merge it, then rerun Goodput on node7 for PR 2611.
