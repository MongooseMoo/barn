# Barn extensions

What Barn has that ToastStunt does not. The
[specification](https://github.com/MongooseMoo/barn/tree/master/spec) describes
what ToastStunt does.

## Network listeners

### Listener protocols

Barn listeners support three protocols:

| Protocol | Transport | Input model |
|----------|-----------|-------------|
| `tcp` | TCP byte stream | Telnet-style line input |
| `tls` | TLS over TCP | Telnet-style line input |
| `ws` | WebSocket over HTTP | Message input |

`wss` is refused.

`--listen URL` creates a listener at startup and may be repeated. The MOO
`listen()` builtin makes the same kinds of listener while the server runs.
`--port N` is shorthand for one `tcp://:N` listener. A `tls` URL names its files
with the `cert` and `key` parameters, for example
`tls://0.0.0.0:7443?cert=cert.pem&key=key.pem`.

### Options of listen()

`listen(object, port [, options])` takes these options. Their names are matched
without regard to case.

| Key | Type | Applies to | Description |
|-----|------|------------|-------------|
| `protocol` | STR | all | `tcp`, `tls` or `ws`, in any case; default `tcp`. Any other string raises `E_INVARG` |
| `path` | STR | `ws` | HTTP request path, which must begin with `/`; default `/`. With another protocol it raises `E_INVARG` |
| `interface` | STR | all | Address to bind to; default and `""`: all interfaces |
| `ipv6` | ANY | all | A true value selects IPv6 |
| `TLS` | ANY | `tcp` | A true value selects `tls` |
| `certificate` | STR | `tls` | TLS certificate file path. Required for `tls`; without it `listen()` raises `E_INVARG` |
| `key` | STR | `tls` | TLS private key file path. Required in the same way |
| `print-messages` | ANY | all | Whether the server's connection messages are sent |

`protocol`, `path` and `interface` raise `E_TYPE` when they are not strings.
`certificate` and `key` are ignored for `tcp` and raise `E_INVARG` for `ws`. The
two files are read at each TLS handshake, so a replaced certificate is used for
new connections, and `listen()` succeeds before the files exist. A port above
65535 raises `E_INVARG`.

### Listener descriptors

`listen()` returns the listener's descriptor:

| Listener | Descriptor |
|----------|------------|
| `tcp` on IPv4 | INT port |
| `tcp` on IPv6 | MAP with `protocol`, `port` and `ipv6` |
| `tls` | MAP with `protocol`, `port` and `ipv6` |
| `ws` | MAP with `protocol`, `port`, `ipv6` and `path` |

`unlisten(descriptor)` removes a listener. `unlisten(port)` removes only a `tcp`
listener on IPv4, and `unlisten(port, 1)` only a `tcp` listener on IPv6. In a
map given to `unlisten()`, `protocol` defaults to `tcp`, `ipv6` to 0 and the
`path` of a `ws` listener to `/`.

`listeners([find])` returns a list of maps with these keys for every protocol,
newest listener first:

| Key | Type | Description |
|-----|------|-------------|
| `object` | OBJ | Listener object that owns login processing |
| `port` | INT | Bound local port |
| `protocol` | STR | `tcp`, `tls` or `ws` |
| `path` | STR | WebSocket path; `""` for the other protocols |
| `print-messages` | INT | 1 if connection messages are sent |
| `ipv6` | INT | 1 for IPv6 |
| `interface` | STR | Address the listener is bound to |
| `TLS` | INT | 1 for `tls` |

`find` is a listener object, a port, which selects the listeners of every
protocol on it, or a complete descriptor map.

### WebSocket HTTP Semantics

For `ws`, only requests whose path exactly equals the listener path
are eligible for upgrade. Matching is byte-for-byte after the HTTP server has
parsed the path. Query strings are ignored for path matching. Path matching is
case-sensitive. No prefix matching is performed.

Clients without an `Origin` header and clients whose origin host matches the
listener request host are accepted by default. A listener URL can allow
additional browser origins with repeatable `origin` parameters.
Client-supplied forwarding headers such as
`Forwarded`, `X-Forwarded-For`, and `X-Real-IP` are ignored by connection
metadata.
WebSocket connections use the normal initial login command even when the peer
address is on the listener's TCP trusted-proxy list.

A non-WebSocket HTTP request to a WebSocket listener receives `426 Upgrade
Required` and does not create a Barn connection. A WebSocket upgrade request for
the wrong path receives `404 Not Found` and does not create a Barn connection.

### WebSocket Connection Metadata

After a successful WebSocket upgrade, the connection enters the normal Barn
connection lifecycle. The listener object owns `do_login_command()` and the
same login, reconnect, disconnect, and notifier hooks used by TCP and TLS.

`connection_name(player, 0)` has the same format as for TCP:

```moo
"port <listen-port> from <remote-host> [<remote-ip>], port <remote-port>"
```

For `connection_info(player)`, `source_port` is the accepting listener's local
port and destination address fields are derived from the HTTP request's remote
socket address. The `protocol` field remains the IP family string (`IPv4` or
`IPv6`) for compatibility; listener protocol is reported through `listeners()`.

### WebSocket Input Framing

Text framing is the default. One complete WebSocket text message is one MOO input line. The message payload
is delivered without adding or requiring CRLF framing.

Text messages containing `\r` or `\n` are invalid input. The server closes the
WebSocket with a policy/protocol error and does not split the payload into
multiple MOO commands.

Binary WebSocket messages are invalid input. The server closes the WebSocket
with an unsupported-data or policy/protocol error and does not expose the bytes
to MOO code.

Valid UTF-8 text payloads may contain high-byte Unicode code points. Invalid
UTF-8 text payloads are invalid input and close the WebSocket before the
payload is delivered.

WebSocket ping and pong control frames are transport-level events. They do not
surface as MOO input, do not affect idle command text, and do not call login or
command verbs.

Client close frames close the Barn connection and trigger the normal disconnect
lifecycle. `boot_player()` sends a WebSocket close frame when the connection is
still writable, then closes the underlying connection.

The `connect_timeout` server option applies after a successful WebSocket
upgrade. A connection that remains unlogged past the timeout is sent the
`timeout_msg` and closed with a normal close frame.

### WebSocket Output Framing

In text mode, each logical output line is one WebSocket text
message. TCP/TLS newline bytes are not appended to the WebSocket payload.

For WebSocket transports, the `no_newline` argument of `notify()` is ignored
because WebSocket output is message-framed, not newline-framed. The `no_flush`
argument keeps its meaning: it makes `notify()` refuse a line that the output
queue has no room for.

Out-of-band lines beginning with `#$#` are application text on WebSocket
connections. They are sent and received as ordinary text messages and are not
implemented as WebSocket control frames.

The `flush-command` connection option is matched against a complete incoming
WebSocket text message. When it matches, held commands are flushed exactly as
they are for TCP/TLS.

The `binary` connection option does not change the selected WebSocket framing.

### Telnet over WebSocket

A WebSocket listener URL with `framing=telnet`, such as
`ws://127.0.0.1:8765/?framing=telnet`, sends binary WebSocket messages. It accepts
binary and UTF-8 text messages as one byte stream. Telnet commands and line
terminators can span messages and one message can carry multiple commands.

The byte stream follows TCP listener semantics, including telnet out-of-band
input, CRLF output, `no_newline`, and the MOO `binary` connection option.
Each WebSocket message is limited to 1 MiB, with either framing. The listener's origin policy,
connection metadata, and login and disconnect hooks use the same rules as text
WebSockets.

## Vector search in SQLite

Barn includes [sqlite-vec](https://github.com/asg017/sqlite-vec) on connections opened by `sqlite_open()`. Use a `vec0` virtual table to store embeddings and query their nearest neighbors.

```moo
db = sqlite_open(":memory:");
sqlite_query(db, "CREATE VIRTUAL TABLE embeddings USING vec0(embedding float[2])");
sqlite_execute(db, "INSERT INTO embeddings(rowid, embedding) VALUES (1, ?), (2, ?)", {"[3,4]", "[0,0]"});
rows = sqlite_execute(db, "SELECT rowid, distance FROM embeddings WHERE embedding MATCH ? AND k = 1 ORDER BY distance", {"[0,0]"});
// => {{2, 0.0}}
sqlite_close(db);
```

## File names on Windows

On Windows, where `\` also separates components, the file functions also refuse
a name whose `..\` would leave `files/`.
