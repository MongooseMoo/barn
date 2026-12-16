<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Measure committed commands without scheduling an acknowledgement task. | Evidence: Debian dec16/base-native-a, 32 players, 806 completions, 789 committed, 17 aborted, zero unknown, two home timeouts. Cohort invalid. The test file passed all 29 cases.
- [ ] Trace ready task delays and test scheduler changes for #2297.
- [ ] Measure the suspension and call-site changes for #2299.
- [ ] Verify parallel publication and resolution cache behavior for #2298.
- [ ] Verify property projection and conflict behavior for #2301.
- [ ] Verify the read-only and snapshot lifetime work for #2300.
- [ ] Publish separate PRs, verify checks and merge beneficial changes.
- [ ] Compare matched gameplay, command outcomes and delays against baseline and Toast.

# Goal
Measure and improve normal Mongoose command throughput under background load. Preserve command ordering, isolation and conformance. Keep production on its current executable.

## State
The December 16 status1859 Barn 32-player control recorded 182 commits, 4 aborts and 0 unknown in 186 terminal samples. Command 671 ran two root tasks and finished at 31.517 ms. Its scheduled acknowledgement took seconds.

## Decisions and why
Keep the paired terminal protocol unchanged. For Barn alone, drive the next request from completion of the physical command including its root tasks. Use the same mix, distinct players and both outbound restrictions on disposable copies. Compare in individual worktrees against the same engine control. Use the independent integrated gameplay run for verification. Reject speedups from missing outcomes.

## Surprises
The local 18:59 copy was deleted as an archived duplicate. The 18:35 checkpoint and catalog are retained in Debian.

## Next step
Measure the five independent issue changes. Verify the CI run for each head and a normal merge for changes that help.
