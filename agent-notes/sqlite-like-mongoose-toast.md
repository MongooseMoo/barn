# Keep 64-bit integers in SQLite and refuse ATTACH at the limit as Toast does

Plan: "Run in-game test suites on both servers from the same save; fix differences"

## Goal

An integer bound to an SQLite statement keeps all 64 bits, and ATTACH past
LIMIT_ATTACHED says so, as on the ToastStunt build Mongoose runs.

## State

- [x] Both behaviors have a test with values read from Toast | `go test ./builtins -run SQLite -count=1` | Done when: the tests fail without the change and pass with it | Evidence: 32-bit values and "unable to open database file" without; builtins, config, profile and app tests pass with
- [ ] The change is merged | `gh pr view --repo MongooseMoo/barn sqlite-like-mongoose-toast` | Done when: it shows MERGED

## Decisions

- Stock ToastStunt 2.8.1 binds with `sqlite3_bind_int` and keeps the low 32
  bits, and the conformance suite pins that. Mongoose's fork merged "Preserve
  64-bit integers in SQLite bindings" on 2026-12-22. So the full width is the
  option `SQLITE_INT64`, off by default and on in the Mongoose profiles, like
  `VALID_INCARNATION`.
- Barn resolves an ATTACH filename in a function SQLite calls before its own
  limit check, so the limit is checked there first.

## Next step

Open the pull request and queue it when CI is green.
