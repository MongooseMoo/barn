<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair outbound dial shutdown | Evidence: the controlled loopback TLS test failed before the fix and passed ten runs after it.
- [ ] Publish, verify CI, merge and confirm issue closure.

# Issue 1460

## Goal

Ensure shutdown cancels or settles pending outbound dials without changing ordinary MOO call behavior.

## State

`Server.stopInput` stops listeners and calls `CloseConnections`. Its locked transition sets `closing` and collects setup sockets, but does not detach or cancel the separately registered outbound dial contexts. `OpenNetworkConnection` registers the dial even after the closing transition, and only turns away a completed socket afterward. This can leave a pending TLS handshake or dial blocking over shutdown.

The loopback TLS regression reproduced the pending operation: `outbound dial remained pending after connection shutdown`.

## Decisions and why

Detach the pending dial map in the same locked transition that marks the manager closing, then cancel each context after releasing the lock. Gate dial registration under that lock so no late caller can escape the snapshot. The existing post-dial closed-state check still owns a TCP socket that completed concurrently. Ordinary dial execution, timeout policy, and login behavior retain their current paths.

## Next step

Publish the PR and verify checks, merge, and issue closure.
