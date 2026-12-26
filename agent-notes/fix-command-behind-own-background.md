# A player's command waits behind the player's own background work

## Goal

Goodput fails on node7 because one command by player #249 takes over ten seconds. Fix the cause in Barn's admission controller.

Plan: "let's trace down the goodput failure"

- [x] Reproduce it: `sbatch own.sh` on node2. Done when #249's command times out. | Evidence: "player=#249 say -> timeout", completed per player min=7 max=1230. Node7 failed the same way twice.
- [x] Write a failing test: `go test ./internal/admission -run TestAgedTurnRuns`. Done when it fails on master. | Evidence: "grant 5 went to the player's old background work, not to its waiting command".
- [x] Fix `dispatchLocked`: `go test ./internal/admission`. Done when all pass. | Evidence: ok.
- [ ] Compare old and new: `sbatch sched.sh 3` on the cluster. Done when the new one has no timed-out command and #249 completes far more commands.
- [ ] Open and merge the pull request: `gh pr create --repo MongooseMoo/barn`. Done when it is merged.

## Cause

- The admission controller shares service between principals. A player's commands (class Input) and background tasks charged to the same object number share one principal.
- In the 2026-12-24 world #249 owns `#53379:flow` and `#36934:run_queue` and had 14 queued tasks. That uses up the principal's service, so ordinary selection always prefers other players.
- Only the periodic "aged" turns are left. They chose the principal's oldest request of any class, so the command waited behind the whole backlog.

## Decisions and why

- On an aged turn, choose between Input and Background by the class ledgers, as ordinary selection does (Input weight 3, Background 1). Background keeps its part, so it does not starve.
- Within Background nothing changes. `TestBypassBoundedPeriodicTurnRotatesTiesAndPicksOldestRequest` requires the oldest first there, also before a newer suspended command.

## Next step

Read `/opt/cluster/goodput-place/sched-*.txt`.
