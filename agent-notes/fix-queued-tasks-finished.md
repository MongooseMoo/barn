# `queued_tasks()` listed tasks that had just finished

Plan: "Make it so!" (Q, on the plan to switch Mongoose to Barn, whose step 6 fixes what differs from Toast in the in-game tests)

## Goal

`queued_tasks()` collects the waiting tasks and then reads each one. A task that finished
in between was listed as a row with line 1 and, with variables asked for, an empty map.
Toast has no such task in any queue. Found by a Mongoose test that reads every row's
`player` variable (E_RANGE), and reproduced with a program that calls `queued_tasks(1)`
while other tasks run.

## State

- [x] A finished task gives no row. `go test ./task -run TestFinishedTaskHasNoQueuedRow` Done when: it passes, and fails without the change.
- [x] The reproduction shows no row without `player`. Done when: the same program prints none.
- [ ] The change is merged. `gh pr view --repo MongooseMoo/barn fix/queued-tasks-finished --json state` Done when: MERGED.
