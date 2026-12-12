<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Confirm both language behaviors through managed Toast | Evidence: Toast 5 passed, baseline Barn 2 failed and 3 passed.
- [x] Fix and verify the behavior in Barn with pinned lifecycle evidence | Evidence: managed Barn 5 passed, focused engine/VM/server/CLI tests passed, Elle healthy accepted and lifecycle fault rejected.
- [x] Prepare the verified changes and PR handoff | Evidence: the change includes the managed candidate and direct abort output regressions.

## Goal

Complete Barn #1882 and #1883.

## State

Baseline Barn wrote `[1, 3, 4, 5]` after self-termination and returned
`[0, 1]` for the fork permissions tests. Toast returned `[1]` and `[1, 1]`.
Fixed Barn matched both in the same managed session. The direct eval
and emergency CLI result paths report `*Aborted*`; normal exceptions and
the saved finally continuation regressions pass.

## Decisions and why

Use the VM's unreported abort and retain the ordinary publication path.
An explicit abort skips all MOO handlers. A pending abort after a previous
uncaught error still has its prior finally behavior. At a background root
the fork marker disambiguates it from an intrinsic eval, and nested calls
still read the previous actual activation.

## Surprises

Toast's `FIN_ABORT` also skips `finally`: it is stronger than an exception
which simply fails to match any catch handler.

## Next step

Coordinator publishes. The managed XML and admission records are in
`.tmp/conformance/`. The pinned checker archive
`.tmp/elle-task-semantics.tar.gz` contains both seed-412 histories and
manifests, three successful checks and the lifecycle fault log, which
reports that the parent observed `{194, 0}` while the handler was held.
Seed 412 recorded 481 suspend, 14 fork and 494 verb memo paths.

## CI follow-up

PR #2036 CI reported `TestKillAndResumeRefusals: result = flow E_NONE`. The refusal fixture performed a self-kill before it could return its other observations. Managed Toast's `self_kill_preserves_prior_writes_and_skips_handlers_and_continuation` case and the server's `TestIntrinsicEvalFramesSelfTerminationAsAborted` independently cover self-kill. All five independent kill and resume refusal calls remain in the task-row test.

The focused rerun reported `ok github.com/MongooseMoo/barn/engine 0.220s` and `ok github.com/MongooseMoo/barn/server 0.164s`.
