<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and repair idle time accounting at accepted transport input. | Evidence: six TCP/TLS transport and fallback cases pass in three repetitions.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1419

## Goal

Update connection idle time when the server receives an input record.

## State

The input loop uses `ReadChunk` for binary TCP and `ReadBufferedInput`
for text TCP. The TLS listener uses the same TCP transport over its TLS
socket. Both routes skip `Connection.ReadLine`, the only input method
that updates `lastInput`. `idle_seconds` reads that stale timestamp.

Update it at the input loop's existing received timestamp, after the
partial-input and error branches and before input admission. Preserve the
direct line reader's update for callers outside the input loop. Pinned
ToastStunt `src/server.cc` records activity in `server_receive_line`
when a line or binary input record is handed to the task queue.

## Verification

Text and binary input originally reached the queue with an unchanged
60-second idle reading, with both TCP and TLS transports. The revised
loopback test passes for each transport/mode and for the record and line
fallbacks. Text tests also wait for the next socket read after a partial
line and verify that the timestamp has not moved. The input loop uses
the raw line reader when it owns the timestamp update, so a completed
line takes one update.

## Next step

Check merge compatibility, send the branch and draft for publication, and
monitor CI.
