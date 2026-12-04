<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Trace and correct production WebSocket Origin configuration | Evidence: listener parser, registration, and shared upgrader changes.
- [x] Verify configuration and legitimate client cases | Evidence: targeted listener and server tests passed.
- [ ] Monitor hosted CI.

# Barn issue 417

PR #1647 follow-up adds isolated recorder coverage of the intended refusal; no request leaves the process. The production handler returned HTTP 403 for an unlisted origin under a configured policy. The focused server test passed.

Restore dependency Origin policy and support explicit deployment exceptions.

Confirmed the shared production upgrader passes `InsecureSkipVerify: true`, overriding coder/websocket Origin validation. Issue #417 requires library defaults and per-listener repeatable exceptions, including warning fields on failed upgrades.

Read the pinned coder/websocket v1.8.14 source. Its default accepts clients without Origin and matches Origin host against request host. Its explicit patterns use case-insensitive path matching, optionally including the scheme. The Barn listener now validates and retains repeatable origin patterns and gives the shared upgrader its own copy. Invalid glob syntax, empty values and the bare wildcard are rejected. Native and MOO-created listeners with no configured origins inherit the default. CLI parses settings for ws/wss, and server registration still rejects unsupported WSS. The upgrade warning includes addr, origin and host. Open #1562 is in the TLS registration region and has a separate purpose.

Focused tests passed for listener configuration and legitimate absent-Origin, matching-host and explicitly configured clients on loopback. Rejection of an unlisted origin follows the pinned library's policy; no live or adverse client case was replayed.
