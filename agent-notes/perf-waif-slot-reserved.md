# Answer whether a number belongs to a live WAIF without walking them all

Plan: "can we profile this and see what's causing lag?" (Q, 2026-12-25)

## Goal

`next_recycled_object()` and its commit check ask, for each free number,
whether a live WAIF still has it as class or owner. For an owner the answer
walked the WAIFs of a registry shard. In a local Mongoose world with test runs
going, that was 20% of the CPU time over 40 seconds.

- [x] The answer comes from one remembered WAIF, and a walk only follows its death | `go test ./db/store -run Waif` | Done when: ok | Evidence: ok; also with -race; `go test ./db/...` ok
- [x] It is faster and creation is not slower | `go test ./db/store -run '^$' -bench 'WaifOwnerSlotReserved|WaifCreation'` | Done when: measured before and after | Evidence: 32,123 to 85 ns; registered creation 1,269 to 1,156 ns
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- An owner's first WAIF stays the remembered one, because the newest are the
  likeliest to be temporary, and each death costs one walk.
- The walk after a death takes the shard's write lock, to remember what it
  found. Otherwise every later question would walk again.

## Next step

Watch CI, merge.
