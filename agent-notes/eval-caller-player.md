# Give eval() the player of the verb that calls it

Plan: "Run in-game test suites on both servers from the same save; fix differences"

## Goal

`eval()` runs with the player of the calling activation, as Toast's
`setup_activ_for_eval` does (execute.cc:3595), not the task's player.

## State

- [x] A test shows the calling verb's player inside eval() | `go test ./engine -run EvalUsesCallersPlayer -count=1` | Done when: it fails without the change and passes with it | Evidence: {#1, #0, #0, #0} without, {#1, #1, #1, #0} with; vm, engine and builtins pass
- [ ] The change is merged | `gh pr view --repo MongooseMoo/barn eval-caller-player` | Done when: it shows MERGED

## Next step

Open the pull request and queue it when CI is green.
