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

## Next step
Larger gains need Barn's output written as fewer, larger messages. Not done: it changes output timing and is beyond the option Q asked for. Reported to Q.
