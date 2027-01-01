# MOO Login Flow Specification

## Overview

Player connections go through authentication before entering the command loop. The login system is entirely MOO-programmable via hooks on the connection's listener object, which is `#0` for the listeners made from the command line.

---

## 1. Connection States

```
New Connection → Unlogged → Logged In → Disconnected
                    ↓
                 Timeout
```

| State | Description |
|-------|-------------|
| Unlogged | Fresh connection, not yet authenticated |
| Logged In | Associated with a player object |
| Disconnected | Connection closed |

---

## 2. Unlogged Connection Handling

### 2.1 Command Routing

Every input line from an unlogged connection, blank ones included, calls
`do_login_command` on the connection's listener object, run with
`player` set to the connection's negative object number, `args` set to the
line's words and `argstr` set to the line. Out-of-band lines (§5.5) do not. A
new accepted connection gets one empty line first.

```moo
<listener>:do_login_command(@words)
```

**Return value:**
- A valid object with the player flag: the connection logs in as that player
- Anything else: the connection stays unlogged. The value is not reported

The return value counts only if the call finishes without suspending. A
`do_login_command` that suspends, for example in `read()`, logs the connection
in with `switch_player()` (§8.2).

### 2.2 Example Login Verb

```moo
"#0:do_login_command";
if (length(args) == 3 && args[1] == "connect")
  "connect username password";
  who = $login:authenticate(args[2], args[3]);
  if (valid(who))
    return who;
  endif
  notify(player, "Invalid username or password.");
endif
return 0;
```

### 2.2a Trusted Proxy Prelude

A connection is from a trusted proxy when its IP address appears (as a string)
in the `trusted_proxies` server option list, looked up through the listener
(`server.md` §5.3; ToastStunt
`is_trusted_proxy`, server.cc). Every login-phase line from a trusted proxy is
inspected before `do_login_command` runs (`do_login_task`, tasks.cc). This is a
per-line check, not a first-bytes handshake: a PROXY line sent seconds after
connect, or after other input, behaves the same as one sent first.

- A blank line, including the empty line queued when the connection opens,
  calls the listener's `do_blank_command` verb. Unless that returns true, the
  line is dropped: no `do_login_command` call, so a trusted proxy's connection
  gets no welcome output on connect.
- A line beginning with `PROXY` (for example
  `PROXY TCP4 198.51.100.9 127.0.0.1 4242 7777`) is split on spaces and needs
  at least six words. The third word (the client address) and the sixth word
  (a port or service name) must resolve as a TCP endpoint; the client address
  may be an IP literal or a host name. On success the connection's address and
  name become the client IP, the server port reported by
  `connection_name(player, 2)` and `connection_info()` becomes the sixth word's
  numeric value, and the real remote port is kept. `do_login_command` is then
  called with an empty command (`args == {}`, `argstr == ""`) instead of the
  PROXY line, so the welcome runs after the rewrite, and a `read()` in that call
  consumes the next input line.
- When a PROXY line has fewer than six words or its endpoint does not resolve,
  `do_login_command` receives only the line's first word (for example
  `args == {"PROXY"}`, `argstr == "PROXY"`), because ToastStunt tokenizes the
  line in place before the failure.

After a rewrite the connection's address is the client's, so later lines are
inspected only if that address is itself a trusted proxy. Lines from addresses
not in `trusted_proxies` are passed to `do_login_command` unchanged.

### 2.3 Timeout

An accepted connection that has not logged in is closed once it has sent no
input for `connect_timeout` seconds (default: 300; `server.md` §5.3). Each
input line starts the time again.

On timeout:
1. `user_disconnected(connection)` is called on the listener object
2. The `timeout_msg` message is sent (`server.md` §5.4)
3. The connection is closed

---

## 3. Login Success

When `do_login_command` returns a valid player object:

### 3.1 Simple Login (New Connection)

1. Associate connection with player object. Input lines still waiting from an
   earlier connection of the player are discarded
2. Send `create_msg` or `connect_msg` (`server.md` §5.4)
3. Call `user_created(player)` on the listener if the player's object number
   is above the highest object number that existed before the
   `do_login_command` call (the player was created during login); otherwise
   `user_connected(player)`. A recycled number reused by `recreate()` is below
   that maximum, so it gets `user_connected`.
4. Enter command loop

### 3.2 Reconnection (Player Already Connected)

If player is already connected elsewhere:

1. Associate new connection with player
2. Send `redirect_from_msg` to the old connection and `redirect_to_msg` to the new one
3. Close the old connection. `user_disconnected` is not called for it
4. If both connections came through the same listener object, call
   `user_reconnected(player)`. Otherwise call `user_client_disconnected(player)`
   on the old listener object, then `user_connected(player)` on the new one
5. Enter command loop

---

## 4. User Lifecycle Hooks

All hooks are verbs on the connection's listener object (`#0` for the default
listener), called with `player` and `args[1]` both set to the player (or, for
a connection that never logged in, the connection's negative object number).
Their task context is the server-hook frame in `server.md` §5.2a.

Which hook runs for each event:

| Event | Hook(s), in order |
|-------|-------------------|
| Login as an existing player | `user_connected` |
| Login as a player created during the login | `user_created` |
| Login as a player already connected through the same listener | `user_reconnected` |
| Login as a player already connected through another listener | `user_client_disconnected` on the old listener, then `user_connected` on the new one |
| `switch_player(old, new)` where `new` is connected | `user_reconnected(new)` (with or without `silent`); no hook for `old` |
| `switch_player(old, new)` where `new` is not connected and `old` is a player | `user_disconnected(old)`, then `user_connected(new)` (with or without `silent`) |
| `switch_player` of an unlogged connection | `user_connected(new)`, or `user_reconnected(new)` if `new` was connected |
| `boot_player()` (logged in or not) | `user_disconnected` |
| No login within `connect_timeout` | `user_disconnected` |
| Client closes the connection (logged in or not) | `user_client_disconnected` |
| The player object is recycled | none |
| Server shutdown | `user_disconnected`, at the next startup (`server.md` §4.1) |

### 4.1 user_connected

```moo
<listener>:user_connected(player)
```

**Called:** After successful login for a fresh connection.

**Typical use:**
- Send welcome message
- Announce arrival to other players
- Initialize session state

### 4.2 user_reconnected

```moo
<listener>:user_reconnected(player)
```

**Called:** When player reconnects while already connected (replaces old connection).

**Typical use:**
- Send "reconnected" message
- Announce reconnection

### 4.3 user_disconnected

```moo
<listener>:user_disconnected(player)
```

**Called:** When the server closes the connection (`boot_player()`, an
unlogged connection's `connect_timeout`), or for the old player of a
`switch_player()` to an unconnected player. When the client closes the
connection, `user_client_disconnected(player)` is called instead (see the
table above).

**Typical use:**
- Announce departure
- Save session state
- Clean up resources

### 4.4 Hook Errors

An uncaught error in a lifecycle hook is handled like any other
(`server.md` §7.2): `#0:handle_uncaught_error` is called, and unless it handles
the error the traceback is sent to the player. The connection proceeds normally.

---

## 5. Command Loop

Once logged in, each input line is a command. The server handles it in this
order:

1. A line equal to the connection's flush command (default `.flush`, in any
   case) discards the lines that are waiting and reports them (`builtins/network.md` §3.2)
2. An out-of-band line goes to `do_out_of_band_command` (§5.5)
3. If a task is waiting in `read()` on the connection, the line is its result.
   Otherwise, with the `hold-input` option set, the line waits
4. After `.program` (§5.4) the line is verb code, up to a line with only `.`
5. Intrinsic commands (§5.4)
6. The listener object's `do_command(@words)`, with `argstr` set to the whole
   line as typed (a first `"`, `:` or `;` is not replaced, §5.1). If it returns
   a true value, suspends, or ends with an error, the command is finished
7. The command verb (§5.1, §5.2)

A line with no words is ignored after step 4.

If an output prefix or suffix is set (§5.4), the prefix is sent before step 6 and
the suffix when the command's task finishes or first suspends.

### 5.1 Parsing

Leading spaces are skipped. A first character `"`, `:` or `;` is replaced by
`say `, `emote ` or `eval `. The line is split into words at spaces; a
part in double quotes belongs to one word, spaces included, and a backslash makes the next
character ordinary. The first word is the verb.

```
command     → verb
            → verb dobj
            → verb prep iobj
            → verb dobj prep iobj
```

The first preposition found after the verb, reading from left to right, divides
the rest: the words before it are `dobjstr`, those after it `iobjstr`. Without a
preposition all of them are `dobjstr`. Case does not matter. At one position the
phrases are tried in the order of this table, so `off of` is read as `off`, with
`of` left in `iobjstr`:

| Prepositions |
|---|
| `with` / `using` |
| `at` / `to` |
| `in front of` |
| `in` / `inside` / `into` |
| `on top of` / `on` / `onto` / `upon` |
| `out of` / `from inside` / `from` |
| `over` |
| `through` |
| `under` / `underneath` / `beneath` |
| `behind` |
| `beside` |
| `for` / `about` |
| `is` |
| `as` |
| `off` / `off of` |

`dobjstr` and `iobjstr` are matched to objects without regard to case:

| Text | Object |
|------|--------|
| empty | `#-1` (`$nothing`) |
| `#N` | The object, if it is valid |
| `me` | The player |
| `here` | The player's location |
| otherwise | An object in the player's contents or the location's contents, by its `name` or an element of its `aliases` |
| no match, or `#N` that is not valid | `#-3` (`$failed_match`) |
| more than one match | `#-2` (`$ambiguous_match`) |

A full name match is preferred over a match of the beginning of a name; only
matches of the better kind are counted.

### 5.2 Dispatch

1. Look for a verb whose name matches the first word and whose argument
   specification matches `dobj`, the preposition and `iobj`
   (`builtins/verbs.md` §4) on, in order: the player, the player's location,
   `dobj`, `iobj`. Inherited verbs count
2. If there is none, call `huh` on the player's location, or on the player if the
   `player_huh` server option is true (`server.md` §5.3)
3. If that does not exist either, send `I couldn't understand that.`

The verb runs in a foreground task.

### 5.3 Context Variables

| Variable | Value |
|----------|-------|
| `player` | The connected player object |
| `this` | Object the verb was found on (player, location, `dobj` or `iobj`), which may be a descendant of the one that defines it |
| `caller` | The player |
| `verb` | The command word as typed |
| `args` | List of the words after the verb |
| `argstr` | Text after the verb |
| `dobj` | Direct object |
| `dobjstr` | Direct object string |
| `iobj` | Indirect object |
| `iobjstr` | Indirect object string |
| `prepstr` | Preposition as typed |

### 5.4 Intrinsic Commands

The server handles these commands itself. The `intrinsic-commands` connection
option turns them off (`builtins/network.md` §6.1). All but `.program` must be
typed in capitals.

| Command | Effect |
|---------|--------|
| `PREFIX TEXT`, `OUTPUTPREFIX TEXT` | Send TEXT as a line before the output of each command. Without TEXT, send nothing |
| `SUFFIX TEXT`, `OUTPUTSUFFIX TEXT` | The same after the output of each command |
| `.program OBJECT:VERB` | Replace the code of a verb. Only for programmers; for others the line is an ordinary command. May be shortened to `.pr` |

`.program` answers `Now programming NAME:VERB.  Use "." to end.` and takes the
following lines as code. At the line `.` it sends any compile errors and
`N error(s).`, then `Verb programmed.` or `Verb not programmed.` If it cannot
start it answers with one of:

- `Usage:  .program object:verb` (not exactly one argument)
- `You must specify a verb; use the format object:verb.`
- `I don't see "X" here.`, `I don't know which "X" you mean.` or `"X" is not a valid object.`
- `That object does not have that verb definition.`
- `Permission denied.` (the player may not write the verb)

If the verb or its object is gone when the code ends, it answers
`That verb appears to have disappeared ...` or `That object appears to have disappeared ...`.

### 5.5 Out-of-Band Input

A line that begins with `#$#` (`OUT_OF_BAND_PREFIX`) is out-of-band, before and
after login. It calls the listener object's `do_out_of_band_command(@words)` with
`argstr` set to the line, even while `hold-input` is set or a task is waiting in
`read()`. Telnet commands from the client are delivered the same way, as a
binary string: the commands completed by one network read are joined in one
string, which is delivered after the text lines of that read.

A line that begins with `#$"` (`OUT_OF_BAND_QUOTE_PREFIX`) has those three
characters removed and is then ordinary input, even if the rest begins with
`#$#`.

With the `disable-oob` connection option set, both kinds are ordinary input and
keep their prefix.

---

## 6. Output

### 6.1 notify()

```moo
notify(conn, message [, no_flush [, no_newline]])
```

Sends message to a connection. See `builtins/network.md` §2.1.

### 6.2 Output Buffering

Output is queued during a task and written when the server next does network
I/O. The queue holds `max_queued_output` bytes (default: 65536); see
`server.md` §6.7 for what happens when it is full.

---

## 7. Disconnection

### 7.1 Voluntary

The server has no quit command. A database provides one by calling `boot_player(player)`.

### 7.2 boot_player()

```moo
boot_player(player)
```

Forcibly disconnects a player.

**Permissions:** Wizard, or player disconnecting self.

**Sequence**, after the calling task's run:
1. Call `user_disconnected(player)` on the listener object
2. Send the `boot_msg` message (`server.md` §5.4)
3. Close connection

### 7.3 Connection Lost

If the client closes the connection or it fails:
1. The server finds out at its next network I/O on the connection
2. It calls `user_client_disconnected(player)` on the listener object
3. Input lines already received are still processed (`server.md` §6.4)

---

## 8. Multiple Connections

### 8.1 Same Player

The server keeps at most one connection per player. When a player logs in again:
- Old connection is closed
- New connection takes over
- `user_reconnected` is called if both use the same listener object (§3.2)

### 8.2 Connection Switching

`switch_player(old, new [, silent])` (wizard only) changes which player object
a connection represents. It stamps the connection's connection time, so the
connection appears in `connected_players()` and `connected_seconds()` at once,
even when called from a `do_login_command` that is still running (for example,
one suspended in `read()` or `yin()`). Whether a queued input line runs as a
login line or a command is decided when it runs, from the connection's player
at that moment: once `switch_player()` has moved the connection to a player,
its next line is a command. Whatever the connection of `new` was, it is closed
at once; the hooks (§4) run after the calling task's run. Without `silent`, the
messages of §3 are sent at once. See `builtins/network.md` §1.6 for the builtin itself.
