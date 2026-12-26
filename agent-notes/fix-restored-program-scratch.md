# A task restored from a save compiled its code again for every `queued_tasks()`

Plan: "Make it so!" (Q, on the plan to switch Mongoose to Barn, whose step 7 covers speed under load)

## Goal

`queued_tasks()` leaves out variables Toast holds unbound at the call a task waits in. Finding
them compiles the task's code, and the program keeps the answer. `RestoreVMSnapshot` gave a
restored frame a copy of its program with nowhere to keep it, nor its extracted fork bodies, so
every restored task was compiled again on every call for as long as it lived. In a profile of
Mongoose's in-game tests this took 7.5% of all processor time.

## State

- [x] A restored frame keeps both. `go test ./vm -run TestRestoredProgramKeeps` Done when: it passes, and fails without the change.
- [ ] The change is merged. `gh pr view --repo MongooseMoo/barn fix/restored-program-scratch --json state` Done when: MERGED.
