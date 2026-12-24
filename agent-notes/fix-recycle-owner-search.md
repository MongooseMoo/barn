# Recycling an object that once owned something is slow

Plan: "Make it so!"

## Goal

`recycle(x)` must clear everything `x` owns, as on Toast, without costing a
task its seconds. On a large world the search took 1.0 to 1.3 s whenever the
number had ever been an owner; numbers are reused, so that is common.

- [x] The search looks at each shared property base once | `go test ./db/store -run Owner` | Done when: ok | Evidence: ok; 0.15 s on the world that took 1.0 to 1.3 s (Toast: 0.16 s when something is owned)
- [ ] The game's suites #6038 and #2469 finish on Barn | `suites.sh` in the Mongoose switch work | Done when: no test is cut off in recycle
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- Only the walk changed. `ownerIDs` still holds every number that ever owned
  something, because about 40 places install an owner and a missed one would
  leave something controlled by whoever gets the number next.
- Known gap: a number that owned something before and owns nothing now still
  costs the 0.15 s walk. Toast counts what each object owns and skips it
  (0.0025 s). Decide after the suites run whether that needs a holder index.

## Surprises

- Almost all the time went into building a `Property` for every slot of every
  object, though nearly all slots live in bases shared by many objects.

## Next step

Run the suites, then open the PR.
