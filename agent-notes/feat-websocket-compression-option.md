# WebSocket compression option

## Goal
Q (2026-12-06): make WebSocket compression a Barn option ("this should probably be a Barn option given Barn has this nice options infrastructure", then "Make it so!").

## State
- `WEBSOCKET_COMPRESSION = 0|1` in the `--config` file (`config/options.go`, `config/parser.go`), default 0.
- 1 sets `websocket.CompressionContextTakeover` on the connection manager (`server/server.go`), passed to `websocket.Accept` (`server/connection_manager.go`).
- On in `profiles/barn/mongoose-outbound-{on,off}.conf`; the local stack uses the off profile.
- Tests: `config/options_test.go` TestWebSocketCompressionConfiguration, `server/websocket_compression_test.go` (handshake answers permessage-deflate only when on).

## Measured (local stack, guest login + look/help/who/look, server-to-client TCP bytes)
- Off: 6259 wire bytes (5847 payload, 112 messages).
- On, library default threshold 128: 4928 wire bytes, 21% less.
- On, threshold 1: 7662 wire bytes, worse than off. Kept the default.

## Surprises
- 103 of 112 messages were under 128 bytes (3377 of 5847 payload bytes). The telnet WebSocket wraps the conn in `websocket.NetConn` (`server/websocket_telnet.go:20`), so each Barn write is one message.
- coder/websocket compresses with `flate.BestSpeed` (`compress.go:156`). Go's BestSpeed writes a flush under 128 bytes as a Huffman-only block with its own table, or stored if <=16 bytes, and resets history (`compress/flate/deflate.go:342-353`). Small messages cannot use the shared window, whatever the threshold.

## Longer session (49 commands: looks, inventory, who, look me, exits, help)
- Off: 20867 wire bytes, 305 messages, 11325 of 20005 payload bytes in messages under 128.
- On: 13845 wire bytes, 34% less.
- Estimate with one message per command (python zlib level 1, shared window, sync flush per message; not Go's encoder): about 2711, 87% less.

## Where per-line messages come from
`notify` queues a task's lines until commit (`builtins/network.go:1111-1116`); commit publishes them one at a time (`builtins/pending_effects.go:85-93` -> `SendNotification` -> `TCPTransport.WriteOutput`, which flushes per line, `server/transport.go:294-300`). `TCPTransport.writeOutputBatch` (`server/transport.go:348`) already writes several notes with one flush, used today only for no-flush buffered output. Publishing a task's committed lines per connection as one batch gives one message per command, with no MOO-side change.

## Batch publish (Q 2026-12-06: "make it so", then "Proceed")
- Decision: `SendNotification(notes ...PendingNotification)` (one implementation; single-line callers unchanged). The commit step (`builtins/pending_effects.go`) hands each connection its run of committed lines in one call; `Connection.SendNotification` buffers them and flushes once through `writeOutputBatch`; `outputBatchSize` stops excluding command-timed notes, and the batch path records `Output` for each delivered note.
- Timing is unchanged: every committed slice publishes (`engine/task_runtime.go:671-673`), suspend is a commit, and `renewUnderGate` publishes before irreversible effects (`:1460`). A suspending countdown still sends each line live.
- Done. Tests: `builtins/network_test.go` TestCommittedNotificationsReachConnectionTogether, `server/tcp_output_batch_test.go` TestTCPCommittedNotificationsShareOneWrite, `server/websocket_telnet_batch_test.go` (three lines arrive as one WebSocket message). The old diagnostic-boundary test is now TestTCPBufferedOutputSplitsAtWriterSize (2 writes, split at the 4 KB writer).
- Surprise: `flushLocked` asserted `*TCPTransport`; `webSocketTelnetTransport` embeds it, so the first build still sent 305 messages. It now checks for the batch methods (`outputBatcher`).
- `TestPreloginBinaryOutputDoesNotExpireLogin` logs `deferred effect flush failed ... E_INVARG`; it does the same on the branch before this change and passes in both.

## Long session after batching (same 49 commands)
- Off: 20443 wire bytes, 87 messages (was 305), 1755 payload bytes under 128.
- On: 4913 wire bytes, 76% less than off (34% before batching).

## Later knob (Q)
Shared compressor or a window over 32 KB is impossible with permessage-deflate (window bits 8-15, per-connection history). Needs app-level compression (e.g. zstd with a trained dictionary) decoded in the client.

## Next step
Push, watch CI on PR 1972, update the PR description with the batching and measurements. Merge is Q's.
