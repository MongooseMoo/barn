# Git provenance tests that do not depend on machine speed

Plan: "Make it so!"

## Goal

The tests of `gitImplementationRef` pass on a busy runner. Two of them threw
2515 out of the merge queue: the pretend git, a copy of the test program, was
not up within the fractions of a second they allowed.

- [x] The tests pass while every thread is busy | `go test ./internal/app -run TestGit` | Done when: ok under load | Evidence: 64 copies at once on 32 threads, 64 passed; the old tests passed in 40 of 64
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- `gitImplementationRef` keeps its 2 second budget and hands the context to
  `gitRef`, which the tests call with their own.
- The pretend git signals with files that it has started, and waits for a file
  or for being killed, so no test compares elapsed times.

## Next step

Open the PR, watch CI, merge.
