<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1473 | Evidence: The focused tests reproduced E_INVARG and missing wasm_answer, plus a nil error on invalid configuration. After the fix both passed with the expected saved result or startup error.
- [ ] Verify PR checks and merge if fixed

# Barn #1473

## Goal

Confirm the reported behavior and deliver any repair through the merge queue.

## State

`cmd/barn/main.go:239–244` accepts the offline runner and the shared WASM option flags. `internal/app/app.go:244–260` forwards the selected WASM directory to `WriteOfflineCheckpoint`. The offline runtime in `internal/dbtool/offline_checkpoint.go:52–59` does not call ConfigureWASM, so an executed builtin reaches a session without its configured component manager. `NewEvalSession` already initializes WASM and propagates operator configuration errors.

## Decisions

Configure WASM on the offline runtime when a program will run, before loading or executing its tasks. Keep checkpoint-only conversion independent of WASM modules. Verify the successful component result in the output checkpoint and require an invalid component to report a setup error before creating the output.

## Next step

Publish and verify all PR checks, then queue the verified head.
