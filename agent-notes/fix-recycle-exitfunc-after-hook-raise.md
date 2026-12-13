# fix/recycle-exitfunc-after-hook-raise

## Goal
recycle() must match Toast when the object's :recycle hook raises: move contents
and the object to #-1, destroy it, run no :exitfunc, and raise the hook's error.
Conformance: typed_callback_caller.yaml::create_and_recycle_callbacks_see_typed_caller
expects `{caught, args[1].callback_caller}` == `[1, []]`.

## State
- Fixed in vm/recycle_lifecycle.go (finishRecycleAfterRaise) and
  builtins/objects.go FinishRecycleLifecycle (no exitfunc after a failed hook on
  the synchronous path).
- Tests: engine TestRecycleAfterRaiseSkipsExitfuncsAndStillDestroys (hook raises;
  exitfunc raises), vm TestExceptionReasonRecycleHookRaiseKeepsHookError
  (replaces TestExceptionReasonRecycleReplacementKeepsOutwardCode, whose premise
  that exitfunc runs after a raising hook was wrong).
- Gates: gofmt clean on changed files, go vet ./..., go build ./..., go test
  ./vm ./builtins ./engine pass.
- Managed conformance on Barn (WSL Debian, CGO_ENABLED=0 linux/amd64 build,
  suite worktree C:/Users/Q/code/moo-conformance-recycle-exitfunc at origin/main
  "Merge pull request #339", `-k "typed_callback_caller or capability_admission"`,
  canonical CLAUDE.md flags): `2 passed, 14909 deselected in 337.76s`.
  The failing-before run on unpatched Barn was not repeated here; the engine test
  reproduced the defect before the fix.

## Decisions and why
- Toast source (origin/master): objects.cc bf_recycle case 2 reads current
  contents/location each pass; move_to_nothing changes location then call_verb
  exitfunc. execute.cc unwind_stack FIN_RAISE re-enters the builtin with zero,
  frees each pushed activation unrun, discards the builtin's own errors, and the
  original error keeps unwinding. So the raise path walks NextRecycleExit without
  starting exitfuncs, then FinishRecycleLifecycle, and returns the raised error;
  cleanup errors are discarded (abort-attempt flow still propagates, it is Barn's
  retry machinery, not a MOO error).
- The same unwind applies when an :exitfunc raises during recycle: Barn used to
  stop there, leaving the object valid with contents still inside. Now handled by
  the same function.
- No-hook resumption passes recycleHookAbsent (Ok) instead of Err(E_VERBNF), so a
  hook that runs and raises E_VERBNF takes the raise path like Toast instead of
  being mistaken for "no hook".

## Surprises
- The old exception-reason test pinned an exitfunc error replacing the hook
  error's value (E_MAXREC tuple under code E_DIV); Toast never runs that exitfunc.

## Next step
- The exitfunc-raises case is verified from Toast source only, not by a
  Toast-green conformance test; a suite test for it would make it durable.
