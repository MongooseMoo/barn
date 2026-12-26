# queued_tasks(1) shows a suspending task without its variables

Plan: "Make it so!" (Q, to the plan for switching Mongoose to Barn, which has the in-game test suites run on both servers and their differences fixed)

## Goal

`suspend()` marks a task suspended at once; the VM saves the locals of its activations only after the
builtin returns. Another task that calls `queued_tasks(1)` in between gets a row with an empty
variable map. Toast runs one task at a time, so every row there has its variables, `player` among
them. A Mongoose verb reads `row[11]["player"]` and raised E_RANGE in one of three rounds.

Until the locals are saved the task is listed as a running one: as it stood when its slice
started, and not at all when it is a command, eval or hook in its first slice.

## State

- [x] A suspending task is listed as a running one. `go test ./task -run TestSuspendingTaskIsListedAsRunning` Done when: it passes, and fails without the change. | Evidence: ok with it; without it the row's variables are empty and a command is listed early.
- [x] Nothing else in the packages changes. `go test ./task ./vm ./engine ./builtins` Done when: ok for all four. | Evidence: ok for all four and for server.
- [ ] The change is merged. `gh pr view --repo MongooseMoo/barn fix/queued-row-variables --json state` Done when: MERGED.
