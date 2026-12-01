<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the three defects in #1510. | Evidence: the new retry and endpoint regressions failed before the fix and passed afterward. The repeated zone benchmark went from 3858 B/op and 13 allocs/op to 69 B/op and 2 allocs/op over 100 iterations.
- [ ] Open an independent PR and verify green checks.
- [ ] Verify a two-parent queue merge and issue closure.

# Barn #1510 timezone, cache effects and connection metadata

## Goal

Prevent repeated time zone loading, guard the cache-stat effects at the existing runtime boundary, and report the accepted connection's actual local address.

## State

`builtins/tz_offset.go:14` runs `time.LoadLocation` for every call. `builtins/system.go:721` consumes the statistics via `Store.ConsumeVerbCacheStats`, whose `Swap(0)` at `db/store/store_metrics.go:159` resets the process-level interval. At `builtins/system.go:809`, `log_cache_stats` writes to the task logger. Both descriptors currently use the transactional default. `builtins/network.go:1401` reports IPv4 loopback regardless of the accepted connection's local endpoint. The TCP accept path owns a `net.Conn`; the WebSocket upgrade path owns the HTTP request with `http.LocalAddrContextKey` metadata.

## Decisions and why

Keep up to 1024 successful named time zone loads, excluding the cheap Go aliases for UTC and dynamic local time. Mark the cache-stat descriptors `ImplementationOwned` and cross the irreversible boundary immediately after the permission checks, so an unauthorized call cannot trigger transaction validation or become non-retryable. The native contract snapshot reflects precisely those two descriptor policy changes. Use the accepted local endpoint for inbound host fields while preserving the existing listener/proxy-port contract and empty outbound source fields. TCP uses the accepted socket and WebSocket uses the HTTP connection context.

## Surprises

The actual Toast implementation exposes the source interface name and numeric address separately. This issue asks Barn to carry the actual local socket IP through both existing numeric fields; it does not add reverse lookup.

## Next step

Publish the independent PR and verify its checks.
