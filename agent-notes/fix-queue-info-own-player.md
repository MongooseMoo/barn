# queue_info reports the queues Toast has

Plan: "Make it so!"

## Goal

`queue_info(x)` is 0 when `x` has no queue, also when `x` is the calling
task's own player, and `queue_info()` lists objects without a connection that
have input. (2540 did the connections before login and the owners of
background tasks.)

- [x] Same tests on both engines | `moo-conformance --moo-suite-path=builtins/queue_info_observation.yaml` | Done when: passes on the live Toast build and on Barn | Evidence: 6 passed on each; the worker test fails on Barn without the change
- [x] Go tests | `go test ./builtins ./server ./engine` | Done when: ok | Evidence: ok
- [x] Forced input fix is on master, this branch has it merged | `git merge origin/master` | Done when: the diff holds only this change | Evidence: merged; the code diff is the two remaining pieces
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Surprises

- Found by the game's test suites: a computer-run character's own loop waits
  for its queue to end, and Barn went on answering with a record of zeros.

## Next step

Watch CI and merge.
