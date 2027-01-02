# MOO Server Lifecycle Specification

What the server does outside any one task is here: startup, the main loop, checkpoints, shutdown, server options, connections and listeners. Login and command input are in [login.md](login.md), tasks in [tasks.md](tasks.md).

---

## 1. Startup Sequence

### 1.1 Initialization Order

1. Open the log file, and then the input file. If the log file cannot be
   opened the server exits with status 1
2. Create the command line's listeners: create sockets and bind ports, but do
   not accept yet. If none can be created the server exits with status 1. If some
   can, it starts with those
3. Load the database from the input file (§7.3)
4. Load the server options (§5.3) and set `#0.maxint` and `#0.minint` (§5.1)
5. Call `#0:do_start_script` for each startup script option (§1.3), or run
   emergency mode if `-e` was given (§9)
6. Start listening. If no listener can, the server exits with status 1. If some
   can, it goes on with those
7. Call `user_disconnected` for each connection that was open when the database
   was written (§4.1)
8. Call `#0:server_started()`, set the checkpoint timer, and enter the main loop

Clients can connect from step 6, but the server handles no connection and no
input before the main loop.

No queued task runs before `#0:server_started()` has returned: a forked task
restored from the database that is already overdue at load runs after
`server_started`, even when `server_started` does work first.

### 1.2 Server Started Hook

```moo
#0:server_started()
```

Called once at each startup, as step 8 of §1.1. Its outcome (return value,
error, suspension) does not affect startup.

### 1.3 Startup Scripts

The command-line options `-c LINE` / `--start-line LINE` and `-f FILE` /
`--start-script FILE` each call `#0:do_start_script(...)` before
`#0:server_started()`. Each option counts once: when it is repeated, its last
value is used. With both, the script file goes first if an `-f` comes before
any `-c`, otherwise the line goes first.

A start line is
passed as one argument string (`args == {LINE}`); a start-script file is
passed as one argument per line, blank lines included (`"first line\n\nlast
line\n"` gives `{"first line", "", "last line"}`). Every character outside
printable ASCII is dropped, tab included.

The arguments are passed as data: the server never executes them as code. The
hook's outcome does not affect startup. It is logged as `SCRIPT: => VALUE`,
`SCRIPT: *Aborted*` or `SCRIPT: *Suspended*`. If `do_start_script` is missing or
not executable nothing runs, and `SCRIPT: => 0` is logged. A script file that
cannot be read makes the server panic.

---

## 2. Main Loop

### 2.1 Responsibilities

The server repeats these steps:
1. Act on SIGUSR1 and SIGUSR2 (§4.3)
2. Collect garbage, if `run_gc()` was called, more than 2000
   possible roots are waiting, or a checkpoint is due
3. Checkpoint when one was requested (§3), and report a finished one. Network
   input and output is done once between `checkpoint_started` and the checkpoint
4. Recycle anonymous objects and WAIFs that are no longer referenced
5. Read input, write output and accept connections
6. Run one ready task
7. Close connections that timed out, were booted, or belong to recycled
   players, and call the hooks of `switch_player()` (§6.4)

### 2.2 Task Scheduling

Which task runs next, and when forked and suspended tasks become ready, is in
[tasks.md](tasks.md) §11.

---

## 3. Checkpoints (Database Persistence)

### 3.1 Trigger Methods

| Method | Description |
|--------|-------------|
| Timer | Every `dump_interval` seconds (§5.3). The option is read when the timer is set: at startup and at each checkpoint |
| Builtin | `dump_database()` called |
| Signal | SIGUSR2, unless `#0:handle_signal` handles it (§4.3) |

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
  file cannot be written or published). After a failure the server keeps
  running and later checkpoints can succeed
- The outcome of either hook (return value, error, suspension) does not stop the
  checkpoint

### 3.3 Semantics

- Checkpoints persist all objects, properties, verbs, and queued tasks, and the
  list of open connections
- The checkpoint is written to `<output db>.#N#`. When it is complete the
  output file is removed and the new file renamed to take its place, so the
  output file is never partly written but for a moment may not exist. The input
  file is never changed
- A write error that first shows when the last part of the file is written, as
  the file is closed, is not noticed: the damaged file takes the output file's
  place and `checkpoint_finished` gets 1
- A forked child process writes the file, so it holds the state at the moment
  of the fork while the server goes on running. Builds with
  `UNFORKED_CHECKPOINTS` (default off) write it in the server process, which
  waits
- `#0:checkpoint_finished` is called when the child process has ended

---

## 4. Shutdown

### 4.1 Graceful Shutdown

Triggered by:
- `shutdown([message])` builtin
- SIGTERM or SIGINT (§4.3)

**Sequence:**
1. The running task and the current pass of the main loop finish
2. Log `SHUTDOWN: TEXT` and send `*** Shutting down: TEXT ***` to every
   connection, whatever its listener's `print-messages` setting
3. Write what output the connections accept, then close connections and listeners
4. Write a final dump of the database as in §3.3. If writing it fails, the server
   waits 60 seconds and tries again. If the file cannot be opened or renamed, the
   server logs that and exits with status 0 without the dump
5. Exit with status 0

No MOO code runs during shutdown: there is no shutdown hook, and neither the
checkpoint hooks nor the disconnection hooks are called. The dump records the
connections that were open. The next server to load it calls
`user_disconnected(player)` for each, on the listener object it came from,
before `#0:server_started()`.

### 4.2 Panic Shutdown

Triggered by:
- `shutdown(message, 1)` (wizard only)
- SIGHUP, SIGILL, SIGQUIT, SIGSEGV or SIGBUS (§4.3)
- An internal error, such as a startup script that cannot be read (§1.3)

**Sequence:**
1. Log `PANIC: MESSAGE` and the running task's traceback
2. Send `*** Shutting down: server panic ***` to every connection and close the network
3. Write a dump to `<output db>.PANIC`
4. Abort (SIGABRT)

**No hooks called during panic.**

### 4.3 POSIX Signals

| Signal | Behavior |
|--------|----------|
| SIGINT, SIGTERM | Graceful shutdown with message `shutdown signal received`: each connection gets `*** Shutting down: shutdown signal received ***`, the log gets `SHUTDOWN: shutdown signal received`, the current state is dumped, and the server exits with status 0. `#0:handle_signal` and the checkpoint hooks are not called |
| SIGHUP | Panic (as below), unless SIGHUP was already ignored when the server was started; then it stays ignored |
| SIGILL, SIGQUIT, SIGSEGV, SIGBUS | Panic: log `PANIC: Caught signal N`, send `*** Shutting down: server panic ***` to each connection, write a dump to `<output db>.PANIC` (a loadable database holding the current state), then abort |
| SIGFPE, SIGPIPE | Ignored; the server stays responsive and `#0:handle_signal` is not called |
| SIGUSR1, SIGUSR2 | Call `#0:handle_signal("SIGUSR1")` / `("SIGUSR2")` as a server task (`player == #-1`, `this == #0`, running with the verb owner's permissions). If the hook is absent or completes immediately with a false value, the default runs. SIGUSR1 closes and reopens the named log file, logging `LOGFILE: Closing due to remote request signal.` to the old one and `LOGFILE: Reopening due to remote request signal.` to the new one; without a named log it logs the first line and `Error reopening log file: Bad address`, and logging goes on as before. SIGUSR2 requests a checkpoint, logging `CHECKPOINTING due to remote request signal.`. If the hook returns true, raises an error, or suspends (even briefly), the default does not run |
| SIGCHLD | Reaps finished children: `exec()` children complete their `exec()` calls with their own exit status, and checkpoint children complete their checkpoint; the two never mix |
| SIGALRM | At idle it starts a checkpoint, without the log line of SIGUSR2. During a blocked outbound connect it ends that connect, so `open_network_connection` fails at once with `E_INVARG` (`"Connection failure"`) and no checkpoint runs. A running task is not aborted |
| SIGVTALRM | Aborts the running task as one that ran out of seconds, and calls `#0:handle_task_timeout("seconds", ...)`; the server stays usable |

---

## 5. System Object (#0)

### 5.1 Properties

The server uses these properties if they exist:

| Property | Type | Description |
|----------|------|-------------|
| `server_options` | OBJ | Server configuration object (see §5.3) |
| `maxint` | INT | Set by the server at startup to the maximum integer value |
| `minint` | INT | Set by the server at startup to -9223372036854775807, one more than the smallest INT |

### 5.2 Verbs

The server calls these verbs if they exist and are executable. All are
optional; a missing one counts as returning 0.

Always on `#0`:

| Verb | Arguments | When Called |
|------|-----------|-------------|
| `do_start_script` | lines | At startup, for `-c` and `-f` (§1.3) |
| `server_started` | none | After DB load, before connections (§1.2) |
| `checkpoint_started` | none | Before checkpoint begins (§3.2) |
| `checkpoint_finished` | `success` | After checkpoint completes (§3.2) |
| `handle_signal` | signal name | On SIGUSR1 or SIGUSR2 (§4.3) |
| `handle_uncaught_error` | `code, message, value, stack, traceback` | A task ends with an uncaught error (§7.1) |
| `handle_task_timeout` | `resource, stack, traceback` | A task runs out of ticks or seconds (§7.1) |
| `handle_lagging_task` | `stack, seconds` | A task ran for `task_lag_threshold` seconds or more |
| `bf_<name>` | the builtin's arguments | In place of a protected builtin ([builtins/server.md](builtins/server.md) §2.4) |

On the listener object of the connection, which is `#0` for the listeners made
from the command line:

| Verb | Arguments | When Called |
|------|-----------|-------------|
| `do_login_command` | the line's words | Input before login ([login.md](login.md) §2) |
| `do_blank_command` | none | Blank line before login from a trusted proxy ([login.md](login.md) §2.2a) |
| `do_command` | the line's words | Input after login, before the server looks for a command verb ([login.md](login.md) §5) |
| `do_out_of_band_command` | the line's words | Out-of-band input ([login.md](login.md) §5.5) |
| `user_created` | `player` | Login as a player created during the login |
| `user_connected` | `player` | Player successfully logged in |
| `user_reconnected` | `player` | Player logged in again on the same listener |
| `user_disconnected` | `player` | The server closed the connection |
| `user_client_disconnected` | `player` | The client closed the connection |

### 5.2a Server Hook Task Context

Every hook of §5.2 except `bf_<name>` runs with this frame: `this` = the object
the hook is called on, `caller == #-1`, `player` = the hook's subject (`#-1` for
`server_started`, `do_start_script`, `handle_signal` and the checkpoint hooks;
the player or connection for connection hooks; the task's player for the
`handle_uncaught_error`, `handle_task_timeout` and `handle_lagging_task` hooks),
`args` = the hook's arguments, `argstr == ""`, `dobj == #-1`, `dobjstr == ""`,
`prepstr == ""`, `iobj == #-1`, `iobjstr == ""`, `task_perms()` = the hook
verb's owner, `caller_perms() == #-1`, and `callers() == {}`. For the input
hooks (`do_login_command`, `do_blank_command`, `do_command`,
`do_out_of_band_command`) `argstr` is the input line. Each hook is a new task
except the three error hooks, which have the `task_id()` of the task that failed
or lagged; see [tasks.md](tasks.md) §10.3.

### 5.3 Server Options

`#0.server_options` holds an object whose properties are the server options. If
it is not a valid object, or does not exist, every option takes its default. An
option that is
absent takes its default. An INT or FLOAT option of another type reads as its
default, except where the table says otherwise; an option marked flag
may have any type and counts as its truth value.

Options marked "listener" are looked up through the connection's listener
object instead: if that object has a `server_options` property (its own or
inherited), the option is read only from the object there, otherwise from
`#0.server_options`.

Options marked "cached" need
`load_server_options()` to take effect (see `builtins/server.md` §2.3); the rest
are read when used:

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `bg_ticks` | INT | 30000 | Background task tick limit (below 100 acts as 100) |
| `bg_seconds` | INT | 3 | Background task time limit (below 1 acts as 1) |
| `fg_ticks` | INT | 60000 | Foreground task tick limit (below 100 acts as 100) |
| `fg_seconds` | INT | 5 | Foreground task time limit (below 1 acts as 1) |
| `max_stack_depth` | INT | 50 | Maximum call stack depth (below 50 acts as 50) |
| `task_lag_threshold` | FLOAT | 5.0 | Seconds a task may run before the server logs it and calls `#0:handle_lagging_task` (below 0.1: never) |
| `queued_task_limit` | INT | none | Most forked and suspended tasks a player may have. A `queued_task_limit` property on the player comes first |
| `connect_timeout` | INT | 300 | Seconds before unlogged connection times out. Listener. Zero, a negative value, or another type: never |
| `dump_interval` | INT | 3600 | Seconds between automatic checkpoints (a value below 60 acts as 3600) |
| `max_queued_output` | INT | 65536 | Output queue capacity in bytes (cached; a positive value below 2048 acts as 2048) |
| `default_flush_command` | STR | `".flush"` | Initial `flush-command` of a new connection; `""` or another type: none |
| `outbound_connect_timeout` | INT | 5 | Seconds an `open_network_connection()` connect may take |
| `trusted_proxies` | LIST | none | IP address strings whose pre-login `PROXY` lines are honored (see `login.md` §2.2a). Listener |
| `no_name_lookup` | INT | 0 | If nonzero, addresses are not resolved to host names |
| `player_huh` | INT | 0 | If nonzero, call `huh` on the player instead of the location ([login.md](login.md) §5.2). The default is the compile option `PLAYER_HUH` |
| `max_string_concat` | INT | 64537861 | Longest string, in bytes, that `+`, assignment to a range, `tostr()`, `toliteral()`, `strsub()`, `substitute()`, `encode_binary()`, `encode_base64()` and `random_bytes()` may make. `generate_json()` is not limited (cached) |
| `max_list_value_bytes` | INT | 64537861 | Largest list, in bytes as `value_bytes()` counts them (cached) |
| `max_map_value_bytes` | INT | 64537861 | Largest map, in bytes as `value_bytes()` counts them (cached) |
| `max_concat_catchable` | flag | 0 | If true, exceeding one of these three limits raises `E_QUOTA` that the task can catch; otherwise the task is aborted as if out of seconds (cached) |
| `include_rt_vars` | flag | 0 | Add each frame's variables to the stacks given to the error hooks (cached) |
| `protect_<builtin>` | flag | 0 | Protect a builtin function (cached; [builtins/server.md](builtins/server.md) §2.4) |
| `protect_<property>` | flag | 0 | Protect a built-in property (cached; [builtins/properties.md](builtins/properties.md) §6) |
| `support_numeric_verbname_strings` | flag | 0 | Accept a verb's number given as a string |
| `max_background_threads` | INT | 20 | Most background calls that may be queued at once (negative: no limit) |
| `curl_timeout`, `curl_max_timeout`, `curl_max_response_bytes` | INT | 60, 300, 10485760 | See [builtins/network.md](builtins/network.md) §4.1 |
| `json_max_parse_depth` | INT | 1000 | Nesting limit for parsed JSON (a negative value acts as 0) |
| `file_io_max_files` | INT | 256 | Most files open at once (negative: no limit) |
| `sqlite_max_handles` | INT | 20 | Most SQLite databases open at once (negative: no limit) |
| `pcre_match_max_iterations` | INT | 1000 | Most passes of the match loop in one `pcre_match()` call (0 to 99 acts as 100; a negative value, or one above 100000000, acts as 100000000) |

`max_string_concat`, `max_list_value_bytes` and `max_map_value_bytes` have a
minimum of 1021 and a maximum of 2147482626. A positive value below the minimum
acts as the minimum; zero, a negative value, or one above the maximum acts as the
maximum.

### 5.4 Connection Messages

The server sends these messages to a connection if its listener's
`print-messages` setting is true, as it is for listeners made from the command
line. Each text is an option looked up through the listener (§5.3). The value
is a STR, or a LIST of STR to send several lines; elements of other types are
skipped. An empty list, or a value of another type, sends nothing. `""` sends an
empty line.

| Option | Default | Sent |
|--------|---------|------|
| `connect_msg` | `*** Connected ***` | At login, before `user_connected` |
| `create_msg` | `*** Created ***` | At login as a player created during the login, before `user_created` |
| `redirect_from_msg` | `*** Redirecting connection to new port ***` | To the old connection of a player who logs in again |
| `redirect_to_msg` | `*** Redirecting old connection to this port ***` | To the new connection of a player who logs in again |
| `boot_msg` | `*** Disconnected ***` | After `boot_player()` |
| `timeout_msg` | `*** Timed-out waiting for login. ***` | When `connect_timeout` ends |
| `recycle_msg` | `*** Recycled ***` | When the connected player object was recycled |
| `server_full_msg` | `*** Sorry, but the server cannot accept any more connections right now.` and `*** Please try again later.` | When a connection is refused for lack of file descriptors |

---

## 6. Connection Lifecycle

### 6.1 States

```
Connect → Unlogged → Logged In → Disconnected
```

Each new connection, accepted or outbound, gets the next unused negative object
number, starting at `#-2` and counting down. Numbers are not reused while the
server runs.

### 6.2 Unlogged Connections

New connections start unlogged:
- An accepted connection, and an outbound one that was given a listener object,
  gets one empty input line to begin with, so the login verb can send a welcome
- Each input line calls `do_login_command(@words)` on the listener object ([login.md](login.md) §2)
- A player object that the login verb returns logs the connection in
- The connection is closed when it has sent no input for `connect_timeout` seconds

### 6.3 Logged-In Connections

After successful login:
- `user_connected(player)`, `user_created(player)` or `user_reconnected(player)` called on the listener object
- Commands parsed and dispatched to verbs
- Output sent via `notify(player, message)`

### 6.4 Disconnection

| Cause | Hook on the listener object | Message (§5.4) |
|-------|------|---------|
| The client closes the connection, or it fails | `user_client_disconnected(player)` | none |
| `boot_player(player)` | `user_disconnected(player)` | `boot_msg`, after the hook |
| No login within `connect_timeout` | `user_disconnected(connection)` | `timeout_msg`, after the hook |
| The player object was recycled | none | `recycle_msg` |
| Another connection logs in as the player | see [login.md](login.md) §4 | `redirect_from_msg` |
| Server shutdown | none until the next startup (§4.1) | §4.1 |

When a connection closes:
- The server tries once to write the output still queued; the rest is discarded
- Running, forked and suspended tasks of the player are not affected
- Input lines already received stay in the queue and are processed
- A task waiting in `read()` on the connection gets `E_INVARG` once no input is left

### 6.5 Input Line Limit

A TCP connection whose pending unterminated input line reaches
`MAX_LINE_BYTES` (5242880 bytes) is closed the next time the server reads from
it, logging ``Connection `NAME` closed for exceeding MAX_LINE_BYTES! (N /5242880)``.
A telnet subnegotiation (`IAC SB` ...) that reaches the same size is closed the
same way, logging ``Connection `NAME` exceeded MAX_LINE_BYTES in telnet command! (N /5242880)``.
In both cases `user_client_disconnected` is called.

### 6.6 Binary Input

On a connection with the `binary` connection option set, input is not split
into lines and telnet processing is skipped: the bytes from each network read
(at most 1024) are encoded in MOO binary string form (`~XX` for `~` and every byte that is
not a printable ASCII character or space) and delivered as one input, with no CR or LF required. Input
boundaries therefore follow network reads, not the client's writes. Text
already pending from before binary mode was enabled is kept and delivered as
the prefix of the next binary input.

### 6.7 Input and Output Queues

Input is split into lines at CR, LF or CR LF. Characters that are not printable
ASCII are dropped, except tab. Backspace and DEL delete the character before
them (builds with `INPUT_APPLY_BACKSPACE`, the default). Telnet commands are
taken out of the line and delivered as out-of-band input
([login.md](login.md) §5.5). When a connection has more than
`MAX_QUEUED_INPUT` (65536) bytes of input waiting, the server stops reading
from it until less than half of that is left.

Output is queued and written when the main loop next does network I/O, so it is
sent after the task's current run, not during it. When a line would take the
queue past `max_queued_output`, the server first writes what the client
accepts. If that is not enough, the oldest queued lines are discarded, and the
client is later sent `>> Network buffer overflow: N lines of output to you have
been lost <<`. `notify()` can refuse the line instead
([builtins/network.md](builtins/network.md) §2.1).

### 6.8 TLS

Builds with `USE_TLS` (the default) can accept TLS connections, on the ports
given with `--tls-port` or on a `listen()` listener with the `"TLS"` option. The
certificate and key come from that option map, else from `--tls-cert` and
`--tls-key`, else from the compiled defaults
`/etc/letsencrypt/live/fullchain.pem` and `/etc/letsencrypt/live/privkey.pem`.
A listener's own certificate and key are read when a connection is accepted;
if they cannot be used, the connection is closed and the error logged. The
server's own certificate and key are read at startup. If they cannot be used the
error is logged, the server starts all the same, and TLS handshakes fail on
listeners that have no certificate of their own.

---

## 7. Error Handling

### 7.1 Task Errors

A task that ends with an uncaught error calls `#0:handle_uncaught_error`, and
one that runs out of ticks or seconds calls `#0:handle_task_timeout`. Unless the
hook returns a true value or suspends, the traceback is sent to the task's
player with `notify()`. This is the same for foreground and background tasks;
if the player is not connected the traceback is lost. See
[tasks.md](tasks.md) §12.

### 7.2 Hook Errors

An error in a server hook (`server_started`, `checkpoint_finished`, etc.) is
handled as in §7.1, with the hook's `player` (§5.2a) as the player. The server
continues as if the hook had returned.

### 7.3 Database Corruption

If the input file cannot be opened, the server prints its usage text and exits
with status 1. If the database cannot be loaded, it logs the error and exits
with status 1, before it starts listening.

---

## 8. Command Line

```
moo [options] input-db output-db [port]
```

The database is read from `input-db` and written to `output-db`. With fewer than
two names the server prints its usage text and exits with status 1. An unknown
option is an error, and the server exits with status 1. The last
argument, a bare port number, adds a port as `-p` does.

| Option | Description |
|--------|-------------|
| `-v`, `--version` | Print the version and exit with status 1 |
| `-h`, `--help` | Print the usage text and exit with status 1 |
| `-e`, `--emergency` | Start in emergency mode (§9). Not together with `-f` or `-c`: the server prints its usage text and exits with status 1 |
| `-l FILE`, `--log FILE` | Write the log to FILE instead of standard error |
| `-f FILE`, `--start-script FILE` | Pass FILE's lines to `#0:do_start_script` (§1.3) |
| `-c LINE`, `--start-line LINE` | Pass LINE to `#0:do_start_script` (§1.3) |
| `-m`, `--clear-move` | Read every saved `last_move` as 0, give new objects 0, and record no moves during this run. Objects from a database format older than 15, which saves no `last_move`, keep the empty map |
| `-w TYPE`, `--waif-type TYPE` | Type number that the input database uses for WAIFs, when it differs |
| `-p PORT`, `--port PORT` | Listen on PORT. May be repeated. Default 7777 (`DEFAULT_PORT`) when no port of either kind is given |
| `-t PORT`, `--tls-port PORT` | Listen for TLS connections on PORT. May be repeated |
| `-4 ADDR`, `--ipv4 ADDR` | Address for IPv4 listeners |
| `-6 ADDR`, `--ipv6 ADDR` | Address for IPv6 listeners |
| `--no-ipv6` | Make no IPv6 listeners. Otherwise each port gets an IPv4 and an IPv6 listener |
| `-r FILE`, `--tls-cert FILE` | TLS certificate (§6.8) |
| `-k FILE`, `--tls-key FILE` | TLS private key (§6.8) |
| `-o`, `--outbound` | Enable outbound connections. They are enabled by default, or disabled by default in a build with the compile option `OUTBOUND_NETWORK` 0. A build without `OUTBOUND_NETWORK` has none, and exits with status 1 on this option |
| `-O`, `--no-outbound` | Disable outbound connections: `open_network_connection()` raises `E_PERM` |
| `-i DIR`, `--file-dir DIR` | Directory for the file functions. Default `files/` |
| `-x DIR`, `--exec-dir DIR` | Directory for `exec()`. Default `executables/` |

The listeners made from the command line have `#0` as their object and print
connection messages.

---

## 9. Emergency Mode

With `-e` the server reads commands from standard input before it starts
listening. Code runs with the permissions of the lowest-numbered wizard in the
database; if there is none, the first valid object is made a wizard. Commands
may be in any case.

| Command | Effect |
|---------|--------|
| `;EXPR` | Evaluate an expression and print `=> VALUE` |
| `;;CODE` | Run statements and print the value returned. With nothing after `;` or `;;`, the code is read from the next lines, up to a line with only `.` |
| `program OBJECT:VERB` | Read new code for a verb, up to a line with only `.` |
| `list OBJECT:VERB` | Print a verb's code |
| `disassemble OBJECT:VERB` | Print a verb's compiled form |
| `debug` | Toggle the `d` flag for evaluated code |
| `wizard #N` | Run later commands as wizard `#N`, or as the lowest-numbered wizard if `#N` is not one |
| `continue` | Leave emergency mode and start the server |
| `quit` | Write the database and exit with status 0 |
| `abort` | Exit with status 1 without writing the database |
| `help`, `?` | Describe the commands |

Code that fails prints `=> *Aborted*` after its traceback, and code that
suspends prints `=> *Suspended*`. Forked and suspended tasks do not run until
emergency mode ends. End of input does not end it: the server runs on, also
after SIGTERM, until SIGKILL ends it.
