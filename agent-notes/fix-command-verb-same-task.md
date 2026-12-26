# A command verb is the same task as the do_command that declined it

Plan: "Make it so!" (Q, to the plan for switching Mongoose to Barn, which has the in-game test suites run on both servers and their differences fixed)

## Goal

Toast runs a listener's `do_command` and, when it returns false, the command verb as one task
(`tasks.cc` `do_command_task`; the comment above `run_ready_tasks` says "The same task is used for
both"). `task_id()` is equal in both and `task_local()` carries over. Barn gave the verb a new
number and an empty `task_local()`. Mongoose's `do_command` keeps the number of the last typed
line to hold the next line until that command is done; on Barn that number was already over, so a
line typed behind a walking command ran first.

## State

- [x] The verb takes the hook's number and task-local value. `go test ./engine -run TestCommandVerbContinuesDoCommand` Done when: it passes, and fails without the change. | Evidence: ok with it; without it `task_local()` is empty in the verb and the test fails.
- [x] Nothing else in the packages changes. `go test ./engine ./server ./task` Done when: ok for all three. | Evidence: ok for engine, server, task and command.
- [ ] The change is merged. `gh pr view --repo MongooseMoo/barn fix/command-verb-same-task --json state` Done when: MERGED.

## Decisions and why

- The command worker keeps the declined hook's number and value. One worker handles one line at a
  time, and starting the next hook drops what is left.
- The value is pinned for the collector until the verb's first slice ends: between the two
  no VM holds it. Without the pin, `run_gc()` there recycles an anonymous object the value holds.
- A hook that does not exist or does not compile leaves nothing behind, and the verb gets a new number.
