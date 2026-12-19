Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"
- [x] Check `git diff --stat dcc15779 origin/master -- internal/wasmbuiltins go.mod` for changes since the findings. Done when the diff is read | Evidence: empty diff against origin/master 9b7b687e

# Release issue 1436: WASM Manager.Call hang in g.ready.Wait

## Goal

Fix MongooseMoo/barn#1436 ("WASM Manager.Call can hang indefinitely in g.ready.Wait() (ignores ctx.Done())") before v1.0.0, or show from current origin/master that nothing of it remains and that a regression test covers it.

## State

Nothing of the bug remains on origin/master (dcc15779). No Barn source change is needed; the regression tests already exist. This note is the only change on the branch.

## Findings

Each part of the issue, checked against origin/master code:

1. Caller wait ignores ctx (the issue's title). Fixed by #1606. `internal/wasmbuiltins/runtime.go:500` registers `context.AfterFunc(ctx, ...)` that broadcasts `g.ready` under `m.mu`; the loop at `runtime.go:505-507` stops when `ctx.Err() != nil`; `runtime.go:510-513` returns E_QUOTA via `guestError`. The deferred cleanup releases the principal quota, the `m.calls` slot, the generation reference and `m.active`.
2. Reset with no timeout (`inst.Reset(context.Background())`). Fixed by #1606 and #2091. `runtime.go:570` resets under `context.WithTimeout(m.resetCtx, CallTimeout)`, and `runtime.go:572` refuses a guest whose reset finished after the deadline, so it is closed, not reused.
3. Close blocked behind a stuck reset. `runtime.go:640` cancels the manager's reset context before `m.active.Wait()` at `runtime.go:653` (#2091).
4. Can a reset itself be "stuck"? No. The pinned Wazy (`go.mod:47`, MongooseMoo/wazy b3b0e893902e) `Instance.Reset` -> `resetRefusal` (`internal/component/instance/reset.go`) checks `ctx.Err()` on entry, then takes the instance's own resource-table lock and calls `wasm.Snapshot.Restore` (`internal/wasm/snapshot.go:181`). Restore runs no guest code and takes no other lock: it checks module and memory state, zeroes and copies the guest's memories (bounded by the memory size), globals, tables and segments, and returns. The guest being reset is out of the pool and held only by the reset goroutine, so nothing else holds that lock. Its duration is bounded by guest memory size, so it cannot hang indefinitely. The ctx is not observed during the copy; that is the unpublished companion idea recorded in agent-notes/sol-dec10-1436.md (MongooseMoo/wazy `instance-reset` is still at b3b0e893902e, no PR exists on the fork). It is a latency refinement for Close, not part of this bug.
5. ToastStunt has no WASM builtins (`git grep -i wasm origin/master -- src` in the toaststunt checkout returns nothing), so no Toast oracle run or conformance test applies.

## Regression coverage already on master

`internal/wasmbuiltins/pool_test.go`: `TestPoolWaitCancellationReleasesCaller` (synctest; reset never finishes, cancellation alone wakes the caller, which returns E_QUOTA and releases its quotas), `TestWaitForResetContextEnds`, `TestCanceledPoolWaiterLeavesOtherCallerWaiting`, `TestCloseCancelsBackgroundResetBeforeDisposal`, `TestCloseWaitsForBackgroundReset`, `TestWaitForRefusedReset`, `TestWaitForResetAcrossUnload`.

`go test -race ./internal/wasmbuiltins -run '<those seven>' -count=3 -v` in this worktree: all 21 runs PASS, `ok github.com/MongooseMoo/barn/internal/wasmbuiltins 41.344s`.

Rechecked 2026-12-18 after a session restart: origin/master advanced to 9b7b687e, and `git diff --stat dcc15779 origin/master -- internal/wasmbuiltins go.mod` is empty, so the file:line citations above still hold.

## Decisions and why

- No source change: every mechanism the issue asks for is on master at the lines above, and a test exercises each.
- No new test: `TestPoolWaitCancellationReleasesCaller` is the issue's exact trigger (reset outstanding, pool empty, caller ctx ends).

## Surprises

- `gh issue view 1436 --comments` and `gh pr view` printed nothing in this shell; `gh api` returned the issue and PRs.

## PR draft

**Record that WASM pool waiters no longer hang (#1436)**

Records, with file:line evidence from master, that `Manager.Call` wakes from the pool wait when its context ends (`internal/wasmbuiltins/runtime.go:500-513`, #1606), that background reset runs under a deadline derived from a manager context (`runtime.go:570-572`) which `Close` cancels (`runtime.go:640`, #2091), and that the pinned Wazy restore runs no guest code and does bounded work, so a reset cannot block indefinitely. Checked: seven pool and cancellation tests in `internal/wasmbuiltins` passed three race-enabled repetitions each.

Fixes #1436

## Next step

Team lead: push this note's branch and open the PR, or close #1436 citing the evidence above.
