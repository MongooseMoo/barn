# Resume a retried slice's map loop at its own entry

Plan: "Make it so!"

## Goal

A slice that suspended inside `for value, key in (map)` and is rerun after a
write conflict visits the same entries as its first attempt.

- [x] The retry test fails on master and passes here | `go test ./vm -run Retry` | Done when: ok | Evidence: ok; without the change the 40-entry case fails
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

`copyRetryVM` copied `StackFrame.mapIterator`, whose `pending` slice the first
attempt went on overwriting. The rerun then walked the wrong entries or raised
`E_RANGE` at the loop header. The copy now starts with an empty iterator, which
finds its place from the cursor.

## Surprises

- Found by running the game's own test suites on Barn.

## Next step

Watch CI, merge.
