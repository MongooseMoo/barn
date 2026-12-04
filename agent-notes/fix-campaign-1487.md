<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Preserve surviving HTTP readers, incrementally parse held input, and validate declared lengths defensively. | Evidence: the ordinary cancellation regression failed before the patch, then six focused tests passed five repetitions with the fix.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1487 held HTTP input and length metadata

## Goal

Preserve the held byte stream for surviving waiters, carry framing progress across input fragments, and reject invalid or conflicting length metadata.

## State

The server's InputProcessor passes ordinary input into Session.HandleHeldInput. Both queued and immediate reads parse the whole unread buffer on each append, and CancelHTTPReadTask clears the entire buffer when it removes any waiter. The header reader ignores invalid length values and uses the last valid duplicate. The actual caller resumes the MOO reader with the error map and retains transport-close ownership.

## Decisions and why

Keep completed start lines, header lines and chunks under the existing held-input lock. A fixed-length body checks remaining bytes after headers are complete. Discard parser state when the unread prefix is replaced, consumed or canceled with no surviving waiter, and restart when the parser kind changes. Validate decimal length values and repeat agreement defensively. Invalid length metadata reports the existing error map through `InputProcessor` to the MOO waiter and discards the currently buffered fragment, whose boundary cannot be known. Connection lifetime is controlled by the calling MOO code. [RFC 9112 section 6.3](https://www.rfc-editor.org/rfc/rfc9112.html#section-6.3)

## Next step

The small ordinary cancellation fixture first reported `surviving reader state = suspended, want queued`. With the change it receives the completed body. The other focused cases cover saved header positions for fixed request and response bodies, saved chunk state for one ordinary request, numeric length input, and the existing waiter lifecycle. Result after five repetitions: `ok github.com/MongooseMoo/barn/builtins 0.229s`. Publish independently and watch CI. PR #1539 touches later connection-name code and does not duplicate these changes.
