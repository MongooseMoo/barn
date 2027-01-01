# MOO Server Lifecycle Specification

## Overview

A MOO server manages object persistence, player connections, and task execution. This spec defines the required behaviors, not implementation details.

---

## 1. Startup Sequence

### 1.1 Initialization Order

1. Load database from disk
2. Initialize network listeners (create sockets, bind ports, but do not accept yet)
3. Call `#0:do_start_script` for each startup script option (§1.3), then
   `#0:server_started()` (no arguments)
4. Begin accepting connections on initialized listeners
5. Enter main loop

No queued task runs before `#0:server_started()` has returned: a forked task
restored from the database that is already overdue at load runs after
`server_started`, even when `server_started` does work first.

### 1.2 Server Started Hook

```moo
#0:server_started()
```

**Called:** Once, after database loaded, before connections accepted.

**Purpose:** Initialize runtime state, start background tasks, log startup.

**No return value expected.** Its outcome (return value, error, suspension)
does not affect startup. Task context: `server.md` §5.2a.

### 1.3 Startup Scripts

The launch options `-c LINE` / `--start-line LINE` and `-f FILE` /
`--start-script FILE` each call `#0:do_start_script(...)` before
`#0:server_started()`, in the order the options were given. A start line is
passed as one argument string (`args == {LINE}`); a start-script file is
passed as one argument per line, blank lines included (`"first line\n\nlast
line\n"` gives `{"first line", "", "last line"}`). The arguments are passed
as data: the server never executes them as code, and if `do_start_script` is
missing or not executable nothing runs. The hook's outcome does not affect
startup.

---

## 2. Main Loop

### 2.1 Responsibilities

The server continuously:
1. Accept new connections
2. Process incoming commands
3. Run ready tasks (scheduled, resumed, forked)
4. Send output to players
5. Handle checkpoints when requested
6. Clean up disconnected/recycled players

### 2.2 Task Scheduling

Tasks run cooperatively:
- One task runs until it suspends, completes, or exceeds limits
- Scheduler picks next ready task (implementation-defined: FIFO, priority, or other)
- Forked tasks run after their delay expires
- Tasks with identical expiry times are scheduled in creation order

---

## 3. Checkpoints (Database Persistence)

### 3.1 Trigger Methods

| Method | Description |
|--------|-------------|
| Timer | Periodic interval (configurable) |
| Builtin | `dump_database()` called |
| Signal | External signal (implementation-defined) |

### 3.2 Checkpoint Hooks

**Before checkpoint:**
```moo
#0:checkpoint_started()
```

**After checkpoint:**
```moo
#0:checkpoint_finished(success)
```
- `success`: 1 if successful, 0 if failed (for example when the database
  file cannot be written or published); after a failure the server keeps
  running and later checkpoints can succeed
- Both hooks run with the server-hook task context (§5.2a); their outcome
  (return value, error, suspension) does not stop the checkpoint

### 3.3 Semantics

- Checkpoints persist all objects, properties, verbs, and queued tasks
- Checkpoint must be atomic (write to temp file, rename)
- Server continues running during checkpoint
- Database consistency during checkpoint is implementation-defined (may use copy-on-write, fork, or snapshot)
- If checkpoint fails, server continues (does not abort)

---

## 4. Shutdown

### 4.1 Graceful Shutdown

Triggered by:
- `shutdown([message])` builtin
- OS termination signal (SIGTERM, SIGINT equivalent)

**Sequence:**
1. Run `#0:shutdown_started(message)` if defined
2. Stop accepting new connections
3. Notify connected players (message parameter from shutdown(), or default implementation-defined message)
4. Flush final checkpoint
5. Close all connections
6. Exit cleanly

### 4.2 Panic Shutdown

Triggered by:
- `panic([message])` builtin (wizard only)
- Unrecoverable internal error

**Sequence:**
1. Log error with stack trace if available
2. Attempt emergency database dump (best-effort: try to write current state, may be partial or incomplete)
3. Exit immediately (non-zero status)

**No hooks called during panic.**

### 4.3 POSIX Signals

Toast installs these handlers (`server.cc` `setup_signals`, `network.cc`
`network_initialize`, `timers.cc`):

| Signal | Behavior |
|--------|----------|
| SIGINT, SIGTERM | Graceful shutdown with message `shutdown signal received`: each connection gets `*** Shutting down: shutdown signal received ***`, the log gets `SHUTDOWN: shutdown signal received`, the current state is dumped, and the server exits cleanly. `#0:handle_signal` and the checkpoint hooks are not called. |
| SIGHUP | Panic (as below), unless SIGHUP was already ignored when the server was started; then it stays ignored. |
| SIGILL, SIGQUIT, SIGSEGV, SIGBUS | Panic: log `PANIC: Caught signal N`, send `*** Shutting down: server panic ***` to each connection, write a `PANIC-DUMPING` dump to `<output db>.PANIC` (a loadable database holding the current state), then abort. |
| SIGFPE, SIGPIPE | Ignored; the server stays responsive and `#0:handle_signal` is not called. |
| SIGUSR1, SIGUSR2 | Call `#0:handle_signal("SIGUSR1")` / `("SIGUSR2")` as a server task (`player == #-1`, `this == #0`, running with the verb owner's permissions). If the hook is absent or completes immediately with a false value, the default runs: SIGUSR1 reopens the named log file (logging `LOGFILE: Closing due to remote request signal.` then `LOGFILE: Reopening due to remote request signal.`; nothing happens without a named log), SIGUSR2 requests a checkpoint (logging `CHECKPOINTING due to remote request signal.`, then calling `#0:checkpoint_started` and `#0:checkpoint_finished(1)` as for any checkpoint). If the hook returns true, raises an error, or suspends (even briefly), the default does not run. |
| SIGCHLD | Reaps finished children: `exec()` children complete their `exec()` calls with their own exit status, and checkpoint children complete their checkpoint; the two never mix. |
| SIGALRM | Runs the earliest pending real-time timer. At idle that is the checkpoint timer (a checkpoint without the remote-request log line); during a blocked outbound connect it is that connect's timeout, so `open_network_connection` fails at once with `E_INVARG` (`"Connection failure"`) and no checkpoint runs. A running task is not aborted. |
| SIGVTALRM | Task seconds limit (where the build uses virtual timers): aborts the running task and calls `#0:handle_task_timeout("seconds", ...)`; the server stays usable. |

---

## 5. System Object (#0)

### 5.1 Required Properties

| Property | Type | Description |
|----------|------|-------------|
| `server_options` | OBJ | Server configuration object (see §5.3) |
| `maxint` | INT | Maximum integer value |
| `minint` | INT | Minimum integer value |

### 5.2 Required Verbs

| Verb | Signature | When Called |
|------|-----------|-------------|
| `server_started` | `()` | After DB load, before connections |
| `checkpoint_started` | `()` | Before checkpoint begins |
| `checkpoint_finished` | `(success)` | After checkpoint completes |
| `user_connected` | `(player)` | Player successfully logged in |
| `user_disconnected` | `(player)` | Player connection closed |
| `user_reconnected` | `(player)` | Player reconnected (same object) |
| `do_login_command` | `(player, command)` | Pre-login command processing |

### 5.2a Server Hook Task Context

Every hook the server itself calls (`server_started`, `checkpoint_started`,
`checkpoint_finished`, the connection hooks, `handle_signal`, ...) runs as a
fresh server task whose frame is: `this` = the object the hook is called on,
`caller == #-1`, `player` = the hook's subject (`#-1` for `server_started` and
the checkpoint hooks; the player or connection for connection hooks),
`args` = the hook's arguments, `argstr == ""`, `dobj == #-1`, `dobjstr == ""`,
`prepstr == ""`, `iobj == #-1`, `iobjstr == ""`, `task_perms()` = the hook
verb's owner, `caller_perms() == #-1`, and `callers() == {}`.

The hook's outcome does not change what the server does next for
`server_started` and the checkpoint hooks: returning true or false, raising an
error, or suspending all leave startup and the checkpoint to complete
normally. `server_started` runs once per startup. `checkpoint_started` is
called with no arguments and `checkpoint_finished` with `{1}` after a
successful checkpoint.

### 5.3 Server Options

`#0.server_options` holds an object whose properties are the server options
(an option is looked up as a property on that object; if `#0.server_options`
is not a valid object, every option takes its default). An option of the
wrong type reads as its default. Some options are cached and need
`load_server_options()` to take effect (see `builtins/server.md` §2.3); the rest
are read when used:

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `bg_ticks` | INT | 30000 | Background task tick limit |
| `bg_seconds` | INT | 3 | Background task time limit |
| `fg_ticks` | INT | 60000 | Foreground task tick limit |
| `fg_seconds` | INT | 5 | Foreground task time limit |
| `max_stack_depth` | INT | 50 | Maximum call stack depth |
| `connect_timeout` | INT | 300 | Seconds before unlogged connection times out |
| `dump_interval` | INT | 3600 | Seconds between automatic checkpoints (a value below 60 acts as 3600) |
| `max_queued_output` | INT | 65536 | Output queue capacity in bytes (cached; a positive value below 2048 acts as 2048) |
| `outbound_connect_timeout` | INT | 5 | Seconds an `open_network_connection()` connect may take |
| `trusted_proxies` | LIST | none | IP address strings whose pre-login `PROXY` lines are honored (see `login.md` §2.2a) |

---

## 6. Connection Lifecycle

### 6.1 States

```
Connect → Unlogged → Logged In → Disconnected
```

### 6.2 Unlogged Connections

New connections start unlogged:
- Commands routed to `#0:do_login_command(conn, line)`
- Login verb returns player object on success
- Timeout if no login within `connect_timeout` seconds

### 6.3 Logged-In Connections

After successful login:
- `#0:user_connected(player)` called
- Commands parsed and dispatched to verbs
- Output sent via `notify(player, message)`

### 6.4 Disconnection

When connection closes:
- `#0:user_disconnected(player)` called
- Pending output discarded
- Associated foreground tasks are killed
- Associated background tasks continue running (implementation may allow configuration via server_options)

### 6.5 Input Line Limit

A TCP connection whose pending unterminated input line reaches
`MAX_LINE_BYTES` (5242880 bytes) is closed the next time the server reads from
it, logging ``Connection `NAME` closed for exceeding MAX_LINE_BYTES! (N /5242880)``.
A telnet subnegotiation (`IAC SB` ...) that reaches the same size is closed the
same way, logging ``Connection `NAME` exceeded MAX_LINE_BYTES in telnet command! (N /5242880)``.

### 6.6 Binary Input

On a connection with the `binary` connection option set, input is not split
into lines and telnet processing is skipped: the bytes from each network read
(at most 1024) are encoded in MOO binary string form (`~XX` for `~` and every byte that is
not a printable ASCII character or space) and delivered as one input, with no CR or LF required. Input
boundaries therefore follow network reads, not the client's writes. Text
already pending from before binary mode was enabled is kept and delivered as
the prefix of the next binary input.

---

## 7. Network Listeners

### 7.1 Listener Protocols

Barn listeners support four native protocols:

| Protocol | Transport | Input Model |
|----------|-----------|-------------|
| `tcp` | TCP byte stream | Telnet-style line input |
| `tls` | TLS over TCP | Telnet-style line input |
| `ws` | WebSocket over HTTP | Message input |
| `wss` | WebSocket over HTTPS/TLS | Message input |

Startup listener specs and the MOO `listen()` builtin use the same listener
representation. The `-port N` startup option is shorthand for one
`tcp://:N` listener.

### 7.2 Listener Options and Descriptors

`listen(object, port, [options])` accepts an optional map for extended
listener options:

| Key | Type | Applies To | Description |
|-----|------|------------|-------------|
| `protocol` | STR | all | `tcp`, `tls`, `ws`, or `wss`; default is `tcp` |
| `path` | STR | `ws`, `wss` | HTTP request path; default is `/` |
| `certificate` | STR | `tls`, `wss` | TLS certificate file path |
| `key` | STR | `tls`, `wss` | TLS private key file path |
| `print-messages` | INT | all | Whether listener connect/full/refuse messages are printed |
| `interface` | STR | `tcp`, `tls` | Bind address. Non-strings are ignored. An empty string raises E_QUOTA. |
| `ipv6` | ANY | all | A true value selects IPv6. |

The canonical listener descriptor is:

| Protocol | Descriptor Returned by `listen()` |
|----------|-----------------------------------|
| `tcp` | INT port |
| `tls` | INT port |
| `ws` | MAP with `protocol`, `port`, and `path` |
| `wss` | MAP with `protocol`, `port`, and `path` |

`unlisten(port)` removes the IPv4 TCP or TLS listener on that port. Use
`unlisten(port, 1)` for IPv6. WebSocket listeners retain their map descriptors.

`listeners([find])` returns a list of maps with these fields for every protocol:

| Key | Type | Description |
|-----|------|-------------|
| `object` | OBJ | Listener object that owns login processing |
| `port` | INT | Bound local port |
| `protocol` | STR | `tcp`, `tls`, `ws`, or `wss` |
| `path` | STR | WebSocket path, or empty string for non-WebSocket listeners |
| `print-messages` | INT | Listener message flag |
| `ipv6` | INT | Nonzero when the listener is IPv6 |
| `interface` | STR | Bound interface text |
| `TLS` | INT | Nonzero for `tls` and `wss` |

`listeners(find)` accepts a listener object, a legacy integer port, or a
canonical descriptor map.

### 7.3 WebSocket HTTP Semantics

For `ws` and `wss`, only requests whose path exactly equals the listener path
are eligible for upgrade. Matching is byte-for-byte after the HTTP server has
parsed the path. Query strings are ignored for path matching. Path matching is
case-sensitive. No prefix matching is performed.

Clients without an `Origin` header and clients whose origin host matches the
listener request host are accepted by default. A listener URL can allow
additional browser origins with repeatable `origin` parameters.
Client-supplied forwarding headers such as
`Forwarded`, `X-Forwarded-For`, and `X-Real-IP` are ignored by connection
metadata unless a future trusted-proxy option explicitly enables them.
WebSocket connections use the normal initial login command even when the peer
address is on the listener's TCP trusted-proxy list.

A non-WebSocket HTTP request to a WebSocket listener receives `426 Upgrade
Required` and does not create a Barn connection. A WebSocket upgrade request for
the wrong path receives `404 Not Found` and does not create a Barn connection.

### 7.4 WebSocket Connection Metadata

After a successful WebSocket upgrade, the connection enters the normal Barn
connection lifecycle. The listener object owns `do_login_command()` and the
same login, reconnect, disconnect, and notifier hooks used by TCP and TLS.

`connection_name(player, 0)` keeps the legacy format:

```moo
"port <listen-port> from <remote-host>, port <remote-port>"
```

For `connection_info(player)`, `source_port` is the accepting listener's local
port and destination address fields are derived from the HTTP request's remote
socket address. The `protocol` field remains the IP family string (`IPv4` or
`IPv6`) for compatibility; listener protocol is reported through `listeners()`.

### 7.5 WebSocket Input Framing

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
lifecycle. Server-initiated disconnects send a WebSocket close frame when the
connection is still writable, then close the underlying connection.

The `connect_timeout` server option applies after a successful WebSocket
upgrade. A connection that remains unlogged past the timeout is closed like an
unlogged TCP or TLS connection.

### 7.6 WebSocket Output Framing

In text mode, each logical output line is one WebSocket text
message. TCP/TLS newline bytes are not appended to the WebSocket payload.

`notify(player, message, no_flush, no_newline)` keeps its TCP/TLS meaning for
byte-stream transports. For WebSocket transports, `no_newline` is ignored
because WebSocket output is message-framed, not newline-framed. The `no_flush`
argument still buffers output; flushing sends each buffered logical message as
its own WebSocket text message.

Out-of-band lines beginning with `#$#` are application text on WebSocket
connections. They are sent and received as ordinary text messages and are not
implemented as WebSocket control frames.

The `flush-command` connection option is matched against a complete incoming
WebSocket text message. When it matches, held commands are flushed exactly as
they are for TCP/TLS.

The `binary` connection option does not change the selected WebSocket framing.

### 7.7 Telnet over WebSocket

A WebSocket listener URL with `framing=telnet`, such as
`ws://127.0.0.1:8765/?framing=telnet`, sends binary WebSocket messages. It accepts
binary and UTF-8 text messages as one byte stream. Telnet commands and line
terminators can span messages and one message can carry multiple commands.

The byte stream follows TCP listener semantics, including telnet out-of-band
input, CRLF output, `no_newline`, and the MOO `binary` connection option.
Each WebSocket message is limited to 1 MiB. The listener's origin policy,
connection metadata, and login and disconnect hooks use the same rules as text
WebSockets.

---

## 8. Error Handling

### 8.1 Task Errors

Unhandled errors in tasks:
- Foreground: Error message sent to player via notify()
- Background: Error logged to server log (implementation-defined: file, stderr, logging system), task aborts silently

### 8.2 Hook Errors

Errors in server hooks (`server_started`, `checkpoint_finished`, etc.):
- Logged but do not abort server
- Server continues with default behavior

### 8.3 Database Corruption

If database cannot be loaded:
- Log error
- Exit with non-zero status
- Do not start network listeners

---

## 9. Go Implementation Notes

### 9.1 Natural Mappings

| MOO Concept | Go Idiom |
|-------------|----------|
| Main loop | `for { select { ... } }` |
| Shutdown signal | `context.Context` cancellation |
| Checkpoint trigger | Channel send |
| Connection handling | Goroutine per connection |
| Task scheduling | Goroutine + scheduler |
| Graceful shutdown | `sync.WaitGroup` for cleanup |

### 9.2 Atomicity

Use `os.Rename` for atomic checkpoint (write temp, rename).

### 9.3 Signals

Use `signal.Notify` for OS signals, with the observable behavior of §4.3.

---

## 10. Differences from ToastStunt

This spec intentionally omits:
- Fork-based checkpointing (Go can checkpoint in-process or via goroutine)
- C++ memory management details
- Platform-specific networking

The spec defines **observable behavior**, not implementation.
