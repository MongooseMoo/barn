# Stop a server task from rerunning a huge slice many times

Plan: "Make it so!"

## Goal

A task that the server started itself takes priority after one expensive lost
commit, as a forked task already does.

- [x] The new test fails on master and passes here | `go test ./engine -run ServerTaskEscalates` | Done when: ok | Evidence: ok; without the change 64 attempts instead of 2
- [ ] The saved world's startup task loses at most a few attempts | the startup run on the saved world | Done when: its log shows them
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

The rule was `t.IsForked && lostAttemptTicks >= escalateAfterWastedTicks`, and
commands have their own cumulative budget. `#0:server_started` resuming after
a suspend is neither, so on the saved world it reran a slice of 10 million
ticks 11 times, about 38 seconds of discarded work, before it published.
Player commands and input keep their rule.

## Decisions and why

- "Not from a player" replaces "forked": the forked-only limit was chosen to
  keep heavy player commands from serializing the server.

## Next step

Run the saved world, open the PR.
