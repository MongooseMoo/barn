# `barn recover-checkpoint`

Plan: "Make it so!" (Q, on the plan to switch Mongoose to Barn, whose step 7 includes the service setup)

## Goal

A service that renames `game.db.new` to `game.db` before each start needs a save that a
crash interrupted to be repaired first. Barn repairs it only when it loads that exact file
name, so nothing could do it from a service's start-up step.

## State

- [x] The command repairs an interrupted pair and leaves a whole one alone. `go test ./cmd/barn -run TestRecoverCheckpointCommand` Done when: it passes, and fails without the command.
- [x] The recovery document names the command. `grep -c recover-checkpoint docs/checkpoint-recovery.md` Done when: it prints 1 or more.
- [ ] The change is merged. `gh pr view --repo MongooseMoo/barn recover-checkpoint-command --json state` Done when: MERGED.

## Decisions and why

The command only calls `format.RecoverCheckpoint`; there is no second recovery path.
