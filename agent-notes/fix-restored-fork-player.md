# Keep a restored fork's inherited player variable

Plan: "Make it so!"

## Goal

A fork whose verb set `player` first hands that player to the verbs its body
calls, before and after a checkpoint, as Toast does.

- [ ] Merged with master | `go test ./vm ./compiler ./db/format ./task` | Done when: ok
- [ ] The live world's tasks match | `scripts/compare_world_exports.py` on Toast's exports of the original and of Barn's save | Done when: no task differs
- [ ] CI is green | `gh pr checks 2400 --watch` | Done when: no failing check
- [ ] Merged | `gh pr view 2400 --json state` | Done when: MERGED

## State

Pull request 2400. Master changed `playerForVerbCall` (the wizard flag is now
read from the store when needed), which conflicted; the merge keeps both.

## Decisions and why

- The frame carries `PlayerVariable` only when its program has no player slot.

## Next step

Push the merge, watch CI, merge.
