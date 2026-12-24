# A resumed task runs before the forks of its resumer

Plan: "Make it so!"

## Goal

A task resumed out of an indefinite suspend() runs before the tasks its resumer
forked, as in Toast, whenever the scheduler happens to read the clock.

- [x] The new test passes | `go test ./engine -run TestScanThatPredatesResume` | Done when: ok
- [x] Task and scheduler tests pass | `go test ./task` | Done when: ok
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

Fix in `task/task.go` `ResumeAtRow`, test in `engine/scheduler_test.go`.

## Decisions and why

- Seen in CI: `TestTasksReadiedTogetherRunInQueueOrder/resumed_before_forked`
  failed with a fork ahead of all five resumed tasks.
- `applyTaskRows` passes a readiness time just before the resumer's slice
  began, but `resumeLocked` stamped StartTime with the current time, and a task
  is due only when both have passed. A scan whose clock reading fell between
  the two selected the fork and left the resumed task for the next scan.
- The start time is brought down to the readiness time, not removed: other
  resume paths use the current time for both.

## Next step

Merge once CI is green.
