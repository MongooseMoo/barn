Plan: "find the commit that raised the peak memory of the Compare step's `barn eval` (or whatever Barn process exits 137), by measuring it, not by reading diffs alone"

- [x] Bisect the merges between 5baa4bfd and 64b29ca1 by peak RSS of the Compare step's Barn walk: `/usr/bin/time -v ./barn eval --db in.db --log-dir= --file small_in.txt` (first 200,000 walk inputs over Barn's offline-checkpoint of the pinned fixture). Done when one merge separates low from high peak RSS. | Evidence: 5baa4bfd 7,917,220 kB; c015e989..b8804810 (#2331, #2332) 7.85-7.87 GB; 0c311ebb (#2333 perf/ready-index) 18,710,148 kB; 21eefc92 25,415,756 kB; 64b29ca1 25,412,672 kB.
- [x] Write a failing engine test: `go test ./engine -run 'TestEvalReclaimsSettledTasks$' -count=1`. Done when it fails on master. | Evidence: master fails "settled list holds 100 finished tasks after 100 evals, want 0".
- [x] Fix: Runtime.Eval reclaims finished tasks (`defer s.CleanupFinishedTasks()`). Done when the test passes. | Evidence: PASS.
- [ ] Measure the full walk (885,221 inputs) on master and on the fix: `/usr/bin/time -v ./barn eval --db in.db --log-dir= --file barn_in.txt`. Done when the fix's peak RSS is at or below 5baa4bfd's 9,205,756 kB and its wall time is no worse than master's.
- [ ] Local gates for the touched package: `gofmt -l engine`, `go vet ./engine`, `go test ./engine`. Done when all pass.
- [ ] Publish: `git push -u origin fix/eval-settled-task-retention`, `gh pr create --repo MongooseMoo/barn --base master`, `gh pr merge <n> --repo MongooseMoo/barn --auto`, `gh pr checks <n> --repo MongooseMoo/barn --watch`. Done when checks are green.

# Eval keeps every finished task (checkpoint comparison OOM)

## Goal
The merge-queue check "Toast loads Barn's Mongoose checkpoint and sees the same world" fails on the mongoose-barn-ci guests since 2026-12-18 21:59 UTC: `barn eval exited 137`. Find the commit that raised the walk's peak memory and fix it.

## State
Cause found and fixed; measuring.

## Findings
- Guests: barn-ci-03 `free -m` total 11973 MiB, swap 0, 4 CPUs. Its kernel log at 23:18:47 UTC: `Out of memory: Killed process ... (barn) total-vm:13202208kB, anon-rss:11291840kB`.
- Full walk on the workstation WSL (load average 10-12 of 16 CPUs): 5baa4bfd peak 9,205,756 kB in 3:34; 64b29ca1 peak 30,673,336 kB in 8:15.
- Cause: #2333 (perf/ready-index) added TaskManager.settled, the list of tasks finished since the last cleanup, drained only by CleanupFinishedTasks. The server's input processor calls that on a ticker; Runtime.Eval, the scheduler for barn eval --file and bin/moo, never did. RemoveTask takes an eval's task out of the catalog but not out of settled, so every input's task, VM and values stayed reachable.

## Decisions and why
- The cleanup belongs in Runtime.Eval: it is the scheduler when there is no server loop, the same role the input processor's ticker plays.

## Next step
Measure, gate, publish.
