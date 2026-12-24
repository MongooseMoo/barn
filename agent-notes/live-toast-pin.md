# CI checks Barn against the Toast build the live game runs

## Goal

The Mongoose Toast profiles name the build the live game runs, 1a5957f, so
Barn is checked against the server it would go back to.

Plan: "Make it so!"

- [x] Pin 1a5957f in place of 0ff6fd7 and 99a114d: `go test ./profile`. Done when it passes and only history in the docs names the old builds. Evidence: both seen.
- [x] Fork-only conformance files on that build and on Barn: `moo-conformance` with the eight files, as in `docs/mongoose-conformance.md`. Done when both pass. Evidence: 119 passed, 1 skipped on each.
- [ ] Pull request checks: `gh pr checks --watch`. Done when every required check passes.
- [ ] Merge: `gh pr merge`. Done when GitHub shows it merged.

## Decisions and why

- The fork saves a string holding a newline in a form of its own (type 127).
  Barn does not copy it: Q, 2026-12-23, "I don't think this is something we
  should replicate". Barn keeps refusing to save such a string.

## Next step

The first open step of the plan.
