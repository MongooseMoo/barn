<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair the background test lifecycle. | Evidence: focused registry tests exercised commit, discard, kill and shutdown.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1440

## Goal

Make background_test respect commit and cancellation lifetimes.

## State

`builtinBackgroundTest` starts a sleep goroutine and acquires a session
background handle before the engine can validate the attempt. On validation
failure the engine discards pending effects, but the bare goroutine is already
live and its unqualified `CompleteExec` is independent of suspension
generation. The sleep also ignores task kill and runtime shutdown.

#1531 merged session-scoped handle accounting. It did not change when this
builtin starts work. Reuse the commit-deferred start, keep the external wait
with generation-checked completion, use a cancellable timer, and reject delays
that cannot be represented by the timer. The stock Toast oracle excludes the
capability, as recorded in `docs/builtin-descriptors.md`; this is Barn's
extension.

## Verification

The focused test observed handle `[1]` before commit on the old code, then
passed on the new path. Its successful path waits one second and returns the
input. Both cancellation cases release the session handle while a five-second
timer is pending. A killed task stays killed and runtime shutdown queues
`E_INTRPT`.

The owner and wizard still cannot use `resume()` to replace the outstanding
result, as verified through the engine's published task row. The external
wait carries `background_test` as its label, which gives the interrupted
checkpoint writer its required status string. The reader handles that
record as an interrupted wait returning `E_INTRPT`. While it is live,
`queued_tasks()` presents that label in place of the prior numeric start
time and omits variables, as it does for other named external waits.

## Next step

PR #1583 opened. Publish the named-wait revision, verify its checks, and
preserve pinned Elle histories.
