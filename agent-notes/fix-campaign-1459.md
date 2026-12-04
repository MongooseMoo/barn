<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair redundant TCP deadline updates | Evidence: the input loop made five socket clears before and one after for both connection types. The two focused tests passed ten runs.
- [ ] Publish, verify CI, merge and confirm issue closure.

# Issue 1459

## Goal

Avoid redundant TCP read deadline calls and preserve the login deadline transition.

## State

`InputProcessor.HandleConnection` calls a zero TCP deadline each iteration for logged-in and outbound connections. `Connection.WakeInputReader` also uses the same TCP transport setter to install an immediate deadline during a binary-mode change. A loop-local flag would miss that second writer. The socket owner can track both paths and serialize them independently of the output lock.

## Decisions and why

Use a TCP transport-owned clear operation from the input loop. It keeps an initial clear for a wrapped connection that may have inherited a deadline. Login and binary-wake setters share the same lock and make the next successful clear necessary. A failed clear stays eligible for retry. Other transports keep their existing deadline calls.

## Next step

Publish and verify PR checks, merge, and issue closure.
