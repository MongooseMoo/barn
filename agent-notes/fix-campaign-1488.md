<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Enforce result list quota and bound repeated PCRE work. | Evidence: both ordinary quota cases failed before the fix and the quota and deterministic deadline tests passed afterward.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1488 PCRE result quota and repeated matching limits

## Goal

Apply the configured result-list limit during matching and add a shared elapsed-time budget across repeated matching and replacement calls.

## State

`pcreMatch` builds every captured map and appends it to the returned list without checking the list limit. Its regexp2 fallback and `pcre_replace` each have per-match timeouts, which reset across successive library calls. The pinned regexp2 v1.12.0 exposes no per-invocation timeout or cancellation context and the cached compiled regex is shared across callers.

## Decisions and why

Track remaining list bytes without rescanning results and enforce the same result bound for first-match mode. Keep the existing shared per-match guard and refuse additional matching or results after the common elapsed budget expires. An in-flight library call remains bounded by its existing approximate timeout.

## Next step

With a two-match literal, first-match and all-match behavior both returned E_NONE one byte below their exact list size before the fix. Both now raise E_QUOTA at that boundary and preserve the exact-size result. Literal match/replace helpers return E_INVARG when given an expired deadline and replacement still returns the expected first/all output with time available. The focused tests passed ten repetitions (`ok github.com/MongooseMoo/barn/builtins 0.254s`). Publish and monitor CI. No stress inputs were run.
