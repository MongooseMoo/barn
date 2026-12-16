<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Bound foreground replays while retaining per-key retries for background work. | Evidence: The four-worker command lost eight attempts without escalation before the fix. One and four workers now each escalate once, and the reservation path recorded two hits on Elle seed 412.
- [ ] Compare actual replies on the same checkpoint and deliver the follow-up if beneficial.

# Goal

Keep a slow command from stalling the next command on the same connection.

# State

In three 30-input play runs on the 12:25 copy, first reply p90 increased from 2541 to 5749 ms after the five changes. In the second run the first @go lost 13 attempts and spent 4113 ms in discarded attempts.

# Decisions and why

Keep the existing thresholds. Let commands reserve before reaching the cumulative budget. A successful reservation alone does not guarantee progress.

# Surprises

The single worker fixture never enters engine/task_attempt.go's reservation path. With multiple workers each successful reservation cleared wastedWork, even after the command had exceeded its cumulative budget.

# Next step

The two initial play runs returned all 30 replies at p90 3601 and 2105 ms. The earlier combined runs were 5940, 4348 and 6178 ms. The pinned checker in /tmp/elle-2286-command-budget accepted both models on 412, 395 and 396, and rejected skipped reservation validation and split prefix validation. Finish the third replay, check resident and TCP results and follow CI to merge.
