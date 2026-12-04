<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Measure and repair TCP output churn | Evidence: ten alternating real loopback runs measured 16-line flushes from 234.82 to 18.52 microseconds and 16 to one write. Focused wire and error tests passed ten runs.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1457

## Goal

Reduce avoidable TCP output allocation and socket work while preserving wire and deadline semantics.

## State

`Connection.SendNotification` and `Flush` both reach the TCP writer. The writer allocates a CRLF-appended copy and arms, flushes, and clears separately for each notification. On the real loopback transport, a flush of 16 lines makes 16 socket writes, 32 write deadline calls, and 16 allocations. A single wrapped line makes one write, two deadline calls, and one allocation. The focused batch regression saw three writes before the fix.

## Decisions and why

Write CRLF directly into the existing buffer. Coalesce adjacent notes without a command diagnostic only when they fit one writer flush. Each such flush has one bounded active-write deadline. A failed write retires the transport and accounts for only its complete prefix, retaining the incomplete suffix. A deadline setup or cleanup failure remains visible. Other transport paths and per-command first-output diagnostics retain their existing write boundaries.

The ten alternating loopback runs reduced 16-line flushes from 234.82 to 18.52 microseconds, 16 to one socket write, 32 to two write-deadline calls, and 16 to zero allocations. A single line dropped from one allocation to zero with no significant timing change (p = 0.218). Raw results are in G:/barn-sol-campaign/evidence/1457.

## Next step

Publish and verify PR checks, merge, and issue closure.
