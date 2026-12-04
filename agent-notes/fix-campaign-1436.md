<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify caller cancellation and reset timeout boundaries | Evidence: traced `builtinWASMCall`, pool wait, and Wazy reset/restore through pinned source
- [x] Implement and verify bounded caller cancellation | Evidence: synthetic waiter and accounting regression passed 30 race-enabled repeats
- [x] Draft the checked fix for publication | Evidence: `G:/barn-sol-campaign/evidence/issue-1436/pr-body.md`
- [ ] Verify hosted CI and merge

# Issue 1436

## Goal

Allow a WASM builtin caller waiting for a clean guest to leave when its context expires.

## State

`builtinWASMCall` derives `Task.CPUContext` and passes it to `Manager.Call`, which applies a 250 ms cap. In `internal/wasmbuiltins/runtime.go:490–498` the pool wait sleeps on `g.ready` despite context cancellation and checks the context only after a wake. A caller should leave the wait and release its quota when cancellation arrives. The reset runs separately and retains the generation reference until the instance is safe to reuse or close.

## Decisions and why

Keep the reset's active generation reference until it completes. Register a condition broadcast only on the pool wait path, then cancel its registration when the wait ends. A synthetic pool state in `testing/synctest` verifies the waiter returns `E_QUOTA` and releases the semaphore and principal quota while reset remains pending. The test runs no guest code and passed 30 race-enabled repeats (`ok .../internal/wasmbuiltins 2.487s`).

## Surprises

The current test cancels and immediately completes the synthetic reset, so reset completion broadcasts regardless of whether cancellation wakes a sleeping waiter. In the pinned Wazy implementation, `internal/component/instance/reset.go:236–262` checks the context on entry, then calls the synchronous `internal/wasm/snapshot.go:181` restore without it. This wrapper can reject a late reset result, while physical cleanup still waits for restore to return.

## Next step

Publish and verify exact-head CI. Keep the issue's in-progress snapshot limitation visible if the pull request is used as evidence for shutdown behavior.
