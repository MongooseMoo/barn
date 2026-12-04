<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Remove the unreachable switched-player connection history and exercise production disconnect behavior. | Evidence: The real disconnect regression passed before and after the deletion, and no history references remain.
- [ ] Publish the independent PR and verify exact-head CI.
- [ ] Verify a two-parent queue merge and issue closure.

# Barn #1496 switched-player connection history

## Goal

Remove the unused history state and restoration paths while preserving the actual switch, reconnect, and disconnect behavior.

## State

`ConnectionManager.SwitchPlayer` replaces the mapping, closes the displaced connection, and emits `user_reconnected` itself. The purported connection history is populated only by helper tests. `InputProcessor.loginPlayer` reads the empty history and `processDisconnect` calls map cleanup/restoration routines that have no entries in production. The pinned Mongoose Toast `player_switched` implementation retires the displaced handle immediately or marks it for disconnect if still referenced. It does not restore it.

## Decisions and why

Remove the unused history from ConnectionManager and preserve the check that distinguishes a stale transport close from the active player's final disconnect. Route the existing contract test through the actual processDisconnect path.

## Next step

The actual `HandleConnection` producer enqueues a disconnect event and waits for processing. The regression passes that event to the real handler for both displaced and active connections. It passed before and after the deletion, with `ok github.com/MongooseMoo/barn/server 0.211s` after. Tests solely for the unreachable history helpers were removed, and both ordinary boot tests moved to `connection_boot_test.go`. Publish independently and watch CI.
