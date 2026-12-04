<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Verify typed caller retention and frame-pop finalization | Evidence: fork and restored WAIF/anonymous cases failed root and pop checks on master and all passed 20 race repetitions with PR 1621.
- [ ] Verify combined PR checks and archive pinned isolation evidence.

# Issue 1393

## Goal

Keep typed callers live while held on a forked or restored frame, and consider them for finalization when that frame is popped.

## State

NewForkVM imports the typed caller with InheritForkEnvironment even when the program has no caller local. PersistenceVMSnapshot preserves the value and RestoreVMSnapshot reinstalls it. The live root collectors share StackFrame.visitValues, while Return calls popFrame and the finalization candidate visitor. Both visitors omit CallerValue on the issue branch.

## Decisions

PR 1621 already adds CallerValue to both visitors and tests checkpoint serialization and restore. Add only a focused VM regression for the missing live and popped-frame assertions, on the existing PR. The fixture will use the real fork entry and in-memory restoration and keep the typed caller out of the locals, operand stack and other frame values.

## Surprises

The checkpoint driver's ordinary return does pop the sole root frame. The test verifies that the caller appears among live roots before return, becomes a finalization candidate only after the frame pops, and reaches the deferred WAIF queue when applicable.

## Next step

Publish the follow-up to PR 1621 and verify combined hosted CI.
