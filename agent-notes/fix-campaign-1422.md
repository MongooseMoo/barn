<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1422 | Evidence: TestIPv6ListenerCLI reproduced both the malformed descriptions and the tcp4 bind error before the fix. Both subtests passed afterward.
- [ ] Verify PR checks, merge and closure if fixed in this campaign

# Barn #1422

## Goal

Confirm and disposition Barn #1422.

## State

`internal/app/app.go:91` passes CLI listener URLs to `ParseSpec`. Its initializer at `internal/listener/listener.go:138` drops the IPv6 family and sends a literal like `::1` down the IPv4 socket path in `server/connection_manager.go:777–782`. Startup diagnostics at `internal/app/app.go:104–107` print the same host without brackets. An explicit IPv6 literal should bind via TCP6 and retain brackets, the optional zone, and the escaped path when logged.

This is Barn CLI behavior and does not require a Toast oracle. No open IPv6 PR was found.

## Decisions

Choose TCP6 for native IPv6 literals using netip, including scoped literals. Use JoinHostPort for bracketed authority and URL formatting for correct zone escaping, then append the path that parsing already escaped.

## Next step

Publish, verify CI, and submit the verified head to the queue.
