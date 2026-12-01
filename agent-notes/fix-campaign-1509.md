<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1509 | Evidence: Three focused regressions reproduced cross-session threads and PCRE statistics and a blocked SQLite waiter before the fix. All three passed afterward.
- [ ] Verify PR checks, merge and closure if fixed in this campaign

# Barn #1509

## Goal

Confirm and disposition Barn #1509.

## State

`runInBackground` and `background_test` allocate from the package-level active table in `builtins/threaded.go:29`. The wizard-only `threads()` builtin consumes the same table in `builtins/tasks.go:675`. Each session should report only its own active work. The wizard-only `pcre_cache_stats()` reports the statistics ledger at `builtins/pcre.go:568`. Both `pcre_match` and the SQLite REGEXP callback at `builtins/sqlite_raw.go:528` write that ledger. Both producers and the reader should use the owning session's ledger, with the compiled pattern cache remaining independent of that statistics state.

`Session.Close` at `builtins/session_runtime.go:135` sets the condition predicate `closed` without broadcasting. Operations queued on the handle at `builtins/sqlite.go:96–100` should wake and reject the closed handle while shutdown separately waits for the active operation to drain.

## Decisions

Move the active-handle table and PCRE lookup statistics into the session runtime. SQLite's callback resolves its session ledger through its registered connection identity. SQLite destroys that binding when the function registration goes away, and the regression checks cleanup at connection close. Broadcast the closed state before waiting for active SQLite work. Preserve task scheduling and the single-session introspection contract.

## Next step

Publish and watch all PR checks, including Elle and conformance, then submit the verified head to the queue.
