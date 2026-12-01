<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Fix both cancellation paths and preserve cleanup and publication behavior. | Evidence: focused engine tests ran five times after the fix and passed.
- [ ] Publish and verify exact-head PR CI including pinned Elle.
- [ ] Verify the two-parent queue merge and issue closure.

# Barn #1494 cancellation at the commit gate

## Goal

Keep task cancellation out of retry accounting and interrupt standalone hooks waiting on the irreversible-effect gate when the runtime stops.

## State

The admitted task marks a failed context-aware acquire `ConflictRetryRequested` and accounts it as a failed optimistic attempt. Its rerun exits at `retryAttempt` because its context has already been canceled. The standalone hook acquires with `context.Background()`, so the same wait cannot be interrupted by `Runtime.Stop`.

## Decisions and why

Preserve task-attempt discard on cancellation, without retry accounting. For hooks use the runtime context, abort immediately after the VM unwinds from the canceled gate call, and discard staged effects rather than attempting to publish them.

## Surprises

The first attempt to register this G: worktree through the C: repository was rolled back by Git after the admin index lock could not be written. The new worktree uses the shared GitHub clone on G: for its Git administration files.

## Next step

Focused tests with a deliberate held gate reproduced `canceled boundary counted 1 retries` and `canceled hook still waited on another owner's gate`. Both tests passed five runs after the change (`ok github.com/MongooseMoo/barn/engine 0.205s`), including that the canceled hook discarded its staged fork and neither path published the staged write or performed the irreversible builtin. Publish and watch the pinned Elle workflow on the pull request.
