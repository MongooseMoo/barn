# Command forks wait behind sibling forks (goodput on the 2026-12 Mongoose fixtures)

## Goal
Make TestMongooseRealWorkload pass at 1 and 16 players on the new Mongoose fixture (PR #1678 re-pins it),
with no regression on the old fixture mongoose.db.new.2026-11-12T0055. The PR targets master and does not stack on #1678.
Not included: #1678 itself, live-world changes, and the harness (the weather fault was fixed in the live game instead).

## State
- Branch perf/goodput-1204-fixture holds the forkFirstRunLane change and its tests. Pairs were measured; see Results.

## Cause
- On the 2026-12-04 fixtures every `say` announces through $events (#5959:_enqueue), which runs `fork f (0) this:_deliver_queued(t)`.
- A command's next slice waits for the first slice of a fork it made (task.State.PendingReadier). That matches Toast, which runs a task forked with no delay before the slice that forked it resumes.
- forkFirstRunLane (added in #399) put every fork's first run in one lane per {this, verb}. That made every say's delivery fork one lane {#5959, "_enqueue"}. At 16 players the lane holder reads #5959.deliveries whole and loses to every concurrent say's commit, and it was rebuilt 41-52 times (2.7-3.4 s). Every other say waited behind it in the lane and then hit the harness's 10 s timeout.
- Toast (src/tasks.cc, enqueue_forked and run_ready_tasks) runs each forked task when its time comes. No sibling fork of the same verb can hold it back.

## Decisions and why
- v1 gave every fork its own lane, and it was rejected. On the old fixture, background #9655:arm timer forks (`fork tid (secs) this:fire_transition(...)`) fired side by side. That raised 1-player aborts from about 1% to 8-10%, and in one run they filled all 16 admission slots (28-30 s of wasted work, 13 command timeouts). That is the contention #399's lane exists to prevent.
- v2 (merged change): a fork gets its own lane only while its readier is an unfinished player command (readier.FromCommand, state not Completed/Killed), which is the case where a command waits on it. Every other fork keeps forkLane{this, verb}.
- The harness weather change was dropped. On the 2026-12-04T0627 fixture, $area:climate fetched weather inline through executables/curl, which the harness lacks, so every say retried the fetch. The live game was changed on 2026-12-05 to refresh weather in the background, and #1678 pins a checkpoint taken after that (2026-12-05T0646).

## Results (CI settings: 5 s warmup, 30 s measure, GOGC 400, sound db 2026-11-09T2239; master and branch interleaved, 3 each; each run started at 1-min loadavg < 4)
- New fixture 2026-12-05T0646 (sha256 800ccbb07e786f8e1d286f1b3b22207d1da28990b7f7153cf5c5c3f7c8b3d6bf):
  - master: 1p 26/41/45 per second, 16p 107/67/69 per second with 8/13/11 failed commands, so it fails the gate every run.
  - branch: 1p 52/56/42 per second, 16p 83/80/75 per second with 0 failed.
  - Medians: master 41/s and 69/s; branch 52/s and 80/s.
- Old fixture 2026-11-12T0055 (sha256 626bd284a498ce862b97eaad73edabdc8c057e2ac68b698aacee386f938f25e7):
  - master: 1p 68/68/67 per second, 16p 655/788/755 per second.
  - branch: 1p 77/62/68 per second, 16p 752/730/706 per second.
  - Medians: master 1p 68/s, 16p 755/s; branch 1p 68/s, 16p 730/s.
  - Aborts: 1p about 1.0% and 16p 3.26-3.33% for both builds. All runs had 0 failed commands.

## Surprises
- At 16 players on the new fixture, 93.7% of lost commits are on #5959.deliveries, the shared $events map that every announcing task rewrites. This is a MOO-side serial point and is being fixed in the game.
- G: was not mounted after the workstation reboot of 2026-12-04, so scratch went to WSL /root/barn-scratch.

## Next step
- Merge, then re-run #1678's goodput job on the new pin.
