# Goodput's placement step hits the task limit

## Goal

Stop Goodput from failing when it places players. Scheduled run 51868572932 on master, which has the home repair fix (PR 2602), passed four samples and failed the fifth: "separate rooms: placing #2: {2, {E_MAXREC, "Too many verb calls", 0}}". One failed sample discards the point.

Plan: "let's trace down the goodput failure"

- [x] Find the cause: `grep -n setupEval engine/mongoose_real_bench_test.go`. Done when the failing step is named. | Evidence: the placement eval tries up to 50 rooms in one task; E_MAXREC is Barn's code for a task that ran out of ticks or seconds.
- [x] Compare old and new: `sbatch job.sh` in `/opt/cluster/goodput-place` (node2, node3). Done when the old one fails at least once and the new one never does. | Evidence: `order.sh`, two worlds each way: without the pause 3 of 52 players ran out of ticks (#249 twice, #2032 once), with it 0 of 52.
- [ ] Open and merge the pull request: `gh pr create --repo MongooseMoo/barn`. Done when it is merged.

## State

- 12 old and 14 new placements on the cluster all passed, so that comparison proved nothing.
- Measured: placing #2 tries 3 to 6 rooms, not 50. Room 1 (#3003) refuses at once and costs about 8,000 ticks. Room 2 (#1148) starts a long chain that pauses by itself; after its last pause one run used over 4 million ticks. The chain starts with about 492,000 ticks of the foreground allowance; after a pause it has 10 million. The seconds allowance is 3.
- The old failure text does not say whether ticks or seconds ran out. The branch now prints the native error and the stack, as the home repair does.
- 47 old and 52 new placements passed in all, so repetition does not reproduce the failure. `burn.sh` (head1) now starts the placement with less ticks or seconds on purpose, to see which limit gives the same failure and whether the pause cures it.
- Result: the unchanged placement failed once by itself with native error "Task ran out of ticks", so ticks are the limit. Starting with 200k, 60k or 20k ticks, or 1 second, did not cause the failure: the chain pauses itself early and the ticks go later.
- Room costs (`cost.sh`, head1, 3 runs each way). Without the pause, room 2 (#1148) starts with 483,725 ticks, what is left of the foreground 500,000; the move code pauses by itself, after which the task has the background 10 million. With the pause every room starts with 9,999,998. The most any room had used since its last pause was 4,695,541 (#2511). So the likely failure is a long stretch without a pause that begins in room 2 on the foreground allowance.
- `repeat.sh` (node3) proved nothing: about 12,000 tries each way, none failed, because after its first try a player's refusal costs only some 30 ticks. The next test must use a new player for each try.
- Correction: `players.sh` did not test this branch. It paused after the first room, and #249 and #2032 ran out in the first room, before any pause. They failed that way in all three worlds that began without a pause (`players.txt` twice, `where2.txt`), within 0.3 s, so on the foreground 500,000 ticks.
- With a pause before each room, as in this branch, both players succeeded in the one world tried (`where.txt`), using up to 4.2 million ticks for one room.
- Where the ticks go (`where2.txt`): the move settles the condition of what the player wears and carries (`settle_simulation`, `settle`, `receive_wear_material`, `merge_records`). Counting worn items costs about 11,000 ticks for #249 (78 items) and #2032 (38 items), against 28 for a player with nothing.
- `order.sh`, the exact comparison, proves the fix: 3 of 52 failed without the pause, 0 of 52 with it.

## A third failure, fixed in branch `fix/command-behind-own-background`: player #249 is starved

- On node7 two series failed on one command by player #249 that passed the test's deadline: "say" in run 51859063733 attempt 2, "inventory" in run 51874368641 sample 5. Archives: `/opt/cluster/goodput-evidence`.
- #249 completed 2 and 4 commands in 30 s; the busiest player completed 1,950 and 1,099.
- The command's task had state "completed" when the detail was taken. Admission counters: MaxBypass 5744 and 5904, 42,185 and 43,812 preemptions, 16 active.
- Lead, not proven: admission charges #249's background work to the same principal as its commands.
- Timing on node7: 251 to 329 s per sample, so five take about 24 minutes.

## Decisions and why

- Suspend before each room. The task then gets a fresh allowance per room, and each room is its own transaction.
- The other setup evals are a few statements each and stay as they are.

## Next step

Read the two cluster logs, then delete `/opt/cluster/goodput-place`.
