# MOO Network Built-ins

## Overview

Functions for connections, listeners, outbound connections and HTTP requests.
The connection lifecycle and the hooks the server calls are in
[server.md](../server.md) §6 and [login.md](../login.md).

A connection is named by an object number: a player's own number once the
connection is logged in, and a negative number (`#-2`, `#-3`, ...) before that.
"Self" below means that the calling verb's permissions (`task_perms()`) equal
the object given. "Connected" means that the object has an open connection
which is not being disconnected: after `boot_player(x)`, `x` counts as not
connected at once. `buffered_output_length()` and `output_delimiters()` are the
exceptions: they still answer until the connection is closed.

---

## 1. Player Connections

### 1.1 connected_players

**Signature:** `connected_players([show_all]) → LIST`

**Description:** Returns the connected players, most recent connection first.

**Parameters:**
- `show_all` (ANY, optional): If true, connections that have not logged in are
  included, as their negative object numbers

**Returns:** List of OBJ. Without `show_all`, only connections that have a
connection time are listed: a connection gets one when it logs in, or when
`switch_player()` moves it to a player (even if `do_login_command` has not
returned). A connection being booted or disconnected is left out at once,
before its disconnect is processed.

**Permissions:** None; any programmer may call it.

**Examples:**
```moo
connected_players()     => {#107, #23, #5}
connected_players(1)    => {#-4, #107, #23, #5}   // #-4 has not logged in
```

---

### 1.2 connection_name

**Signature:** `connection_name(conn [, method]) → STR`

**Description:** Returns the name or address of the other end of a connection.

**Parameters:**
- `conn` (OBJ): Player or connection
- `method` (INT, optional):

| Call | Returns |
|------|---------|
| no `method` | The host name, or the IP address when the name was not resolved |
| `1` | The numeric IP address |
| any other INT | The legacy form `port <listen-port> from <name> [<ip>], port <remote-port>`; for an outbound connection `to` replaces `from` |

Host names are resolved when the connection is accepted unless
`$server_options.no_name_lookup` is true (default 0).

**Examples:**
```moo
connection_name(player)      => "client.example.net"
connection_name(player, 1)   => "192.0.2.10"
connection_name(player, 0)   => "port 7777 from client.example.net [192.0.2.10], port 50312"
```

**Errors:**
- E_PERM: Caller is neither a wizard nor self (checked first)
- E_INVARG: `conn` is not connected

---

### 1.3 connection_info

**Signature:** `connection_info(conn) → MAP`

**Description:** Returns the network details of a connection.

**Returns:** A map with these keys. "Source" is the server's listening end and
"destination" the other end.

| Key | Type | Value |
|-----|------|-------|
| `"source_address"` | STR | Name of the address the listener is bound to (`"0.0.0.0"` or `"::"` for all interfaces); `""` for an outbound connection |
| `"source_ip"` | STR | IP address the listener is bound to; `""` for an outbound connection |
| `"source_port"` | INT | Listening port; 0 for an outbound connection |
| `"destination_address"` | STR | Name of the other end, as `connection_name(conn)` |
| `"destination_ip"` | STR | IP address of the other end |
| `"destination_port"` | INT | Port of the other end |
| `"protocol"` | STR | `"IPv4"`, `"IPv6"` or `"unknown"` |
| `"outbound"` | INT | 1 if `open_network_connection()` made it, else 0 |
| `"TLS"` | MAP | `["active" -> 0]`, or for a TLS connection `["active" -> 1, "cyphersuite" -> STR, "version" -> STR]` (builds with `USE_TLS`, the default) |

**Errors:**
- E_INVARG: `conn` is not connected (checked first)
- E_PERM: Caller is neither a wizard nor self

---

### 1.4 boot_player

**Signature:** `boot_player(conn) → INT`

**Description:** Marks a connection to be closed. Returns 0, also when `conn`
has no connection.

**Parameters:**
- `conn` (OBJ): Player or connection to disconnect

**Behavior:** The calling task goes on. After its current run the server calls
`user_disconnected(conn)` on the connection's listener, sends the `boot_msg`
message if the listener prints messages, writes what output it can, and closes
the connection.

**Errors:**
- E_PERM: Caller is neither a wizard nor self

---

### 1.5 connection_name_lookup

**Signature:** `connection_name_lookup(conn [, rewrite]) → STR`

**Description:** Looks up the host name of a connection's address in DNS and
returns it. If the lookup fails, returns the connection's current name.

**Parameters:**
- `conn` (OBJ): Player or connection
- `rewrite` (ANY, optional): If true and the lookup succeeds, the result also
  becomes the connection's name, as `connection_name()` returns it

**Behavior:** The lookup runs in a background thread and the task suspends
until it finishes, unless `set_thread_mode(0)` is in effect. If the connection
has gone when the thread starts work, the result is the map
`["error" -> E_INVARG, "message" -> "Invalid connection"]`.

**Errors:**
- E_PERM: Caller is neither a wizard nor self (checked first)
- E_INVARG: `conn` is not connected
- E_QUOTA: `$server_options.max_background_threads` (default 20) background
  calls are already queued

---

### 1.6 switch_player

**Signature:** `switch_player(old, new [, silent]) → INT`

**Description:** Makes the connection of `old` the connection of `new`.
Returns 0.

**Parameters:**
- `old` (OBJ): Connected player, or a connection that has not logged in
- `new` (OBJ): Player object
- `silent` (INT or BOOL, optional): If true, the redirect and connect messages
  are not sent. It does not change which hooks run

**Behavior:** The change of identity is immediate. If `new` was connected, that
older connection is closed. The hooks run after the calling task's run; see
[login.md](../login.md) §4 for which ones and §8.2 for the effect on input.

**Errors:**
- E_PERM: Caller is not a wizard (checked first)
- E_INVARG: `old` and `new` are the same, `old` is not connected, or `new` is
  not a player object

---

## 2. Output

### 2.1 notify

**Signature:** `notify(conn, message [, no_flush [, no_newline]]) → INT`

**Description:** Queues `message` as output on `conn`'s connection, followed by
a newline (sent as CR LF) unless `no_newline` is true. On a connection in
binary mode the message is decoded from MOO binary string form (`~XX`
escapes) and sent as raw bytes with no newline.

**Parameters:**
- `conn` (OBJ): Target player or connection
- `message` (STR): Message to send
- `no_flush` (ANY, optional): If true, the line may be refused instead of discarding older queued output
- `no_newline` (ANY, optional): If true, no line terminator is added

**Returns:** 1 when the line is queued. 1 also when `conn` has no connection
(the message is dropped). 0 when `no_flush` is true, output is already queued,
and the line would push the queue past `max_queued_output` even after the
server has written what the peer accepts; the line is not queued. Without
`no_flush`, older queued output is discarded to make room and the call
returns 1.

**Permissions:** The caller must be a wizard or self; otherwise `E_PERM`,
checked before looking up the connection (so a non-wizard notifying a
disconnected other target also gets `E_PERM`).

**Examples:**
```moo
notify(player, "Hello, world!")   => 1
```

**Errors:**
- E_PERM: Caller is neither a wizard nor self
- E_INVARG: Binary-mode connection and `message` is not a valid binary string

---

### 2.2 buffered_output_length

**Signature:** `buffered_output_length([conn]) → INT`

**Description:** With `conn`, returns the number of bytes queued for output on
that connection: the wire bytes of each queued line, including its CR LF
terminator (`notify(c, "abc", 1)` adds 5; with `no_newline` it adds 3), and
the decoded byte count of binary output (`"~41~42"` adds 2). Within one task
the count accumulates across successive `notify()` calls.

With no argument, returns the server's output capacity, the cached
`max_queued_output` option (default 65536). It follows `load_server_options()`
in the same task. A positive value below 2048 is raised to 2048; zero and
negative values are kept as given; a non-integer value reads as the default.

**Examples:**
```moo
buffered_output_length(#5)  => 1234
buffered_output_length()    => 65536
```

**Errors:**
- E_INVARG: `conn` has no connection (checked first)
- E_PERM: Caller is neither a wizard nor self

---

### 2.3 output_delimiters

**Signature:** `output_delimiters(conn) → LIST`

**Description:** Returns `{prefix, suffix}`, the two strings that the
`PREFIX`/`OUTPUTPREFIX` and `SUFFIX`/`OUTPUTSUFFIX` commands set on the
connection ([login.md](../login.md) §5.4). A string that is not set is `""`.

**Errors:**
- E_PERM: Caller is neither a wizard nor self (checked first)
- E_INVARG: `conn` has no connection

---

## 3. Input

`read()` and `read_http()` are in [tasks.md](tasks.md) §3.4 and §3.5.

### 3.1 force_input

**Signature:** `force_input(conn, line [, at_front]) → INT`

**Description:** Adds `line` to `conn`'s input queue as if it had been typed.
Returns 0. The line is processed after the calling task's run. It is not
compared with the connection's flush command. `conn` need not be connected.

**Parameters:**
- `conn` (OBJ): Player or connection
- `line` (STR): Input line
- `at_front` (ANY, optional): If true, the line goes before the lines already
  waiting instead of after them

**Errors:**
- E_PERM: Caller is neither a wizard nor self

---

### 3.2 flush_input

**Signature:** `flush_input(conn [, show_messages]) → INT`

**Description:** Discards the input lines waiting in `conn`'s queue. Returns 0,
also when `conn` has no queue.

**Parameters:**
- `conn` (OBJ): Player or connection
- `show_messages` (ANY, optional): If true, `conn` is told what was discarded,
  as the flush command does: `>> Flushing the following pending input:`, one
  `>>     LINE` for each line, `>> (Done flushing)`; or
  `>> No pending input to flush...`

**Errors:**
- E_PERM: Caller is neither a wizard nor self

---

## 4. HTTP Client

### 4.1 curl

**Signature:** `curl(url [, options]) → ANY` or
`curl(url [, include_headers [, timeout]]) → STR`

**Description:** Makes an HTTP request with libcurl. The function exists only
in builds that found libcurl.

**Permissions:** Wizard only.

**Parameters:**
- `url` (STR): An `http`, `https` or `dict` URL
- `options` (MAP, optional): See below. A map as second argument selects the
  first form; no third argument is then allowed
- `include_headers` (ANY, optional): If true, the response headers come before
  the body in the result
- `timeout` (INT, optional): Seconds for the whole request, from 1 to
  `$server_options.curl_max_timeout`

**Options:** keys are matched without regard to case.

| Key | Type | Description |
|-----|------|-------------|
| `"method"` | STR | `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE` or `OPTIONS`, in any case. Default: `POST` when there is a body, else `GET` |
| `"headers"` | MAP | Request headers: each value is a STR, or a LIST of STR to send the header once per element |
| `"body"` | STR | Request body, as a binary string |
| `"json"` | ANY | Value to send as a JSON body; adds `Content-Type: application/json` unless `"headers"` sets that header |
| `"timeout"` | INT | Seconds for the whole request, from 1 to `$server_options.curl_max_timeout` |
| `"max_size"` | INT | Largest response body in bytes; a value above the server's limit has no effect |
| `"follow_redirects"` | INT or BOOL | 0 or false (default): do not follow. 1 or true: follow up to 5 redirects. 2 to 20: follow up to that many. Redirects may go only to `http` and `https` |
| `"parse"` | ANY | If true, the body is parsed as JSON and the resulting value takes its place |
| `"full"` | ANY | If true, the result is a map |
| `"include_headers"` | ANY | As the second argument of the other form; not together with `"full"` or `"parse"` |

**Returns:** The response body as a binary string, whatever the HTTP status.
With `"parse"`, the parsed value. With `"full"`, the map
`["status" -> INT, "headers" -> MAP, "body" -> body, "url" -> STR]`, where
`"url"` is the last URL requested and `"headers"` has the headers of the final
response; a header that occurs more than once, in any mix of case, has a LIST of its values.

A request that fails does not raise an error. It returns a map
`["error" -> ERR, "message" -> STR]`:

| `"error"` | `"message"` |
|-----------|-------------|
| `E_INVARG` | libcurl's error text, for example `"Couldn't connect to server"`, `"Couldn't resolve host name"` or `"Unsupported protocol"` |
| `E_INVARG` | `"Response body is not valid JSON"` (with `"parse"`) |
| `E_QUOTA` | `"Response exceeded the maximum allowed size"` |
| `E_QUOTA` | `"Could not initialize curl handle"` |

**Behavior:**
- The request runs in a background thread and the task suspends until it ends,
  unless `set_thread_mode(0)` is in effect
- TLS certificates and host names are always verified
- The `User-Agent` is `ToastStunt/` and the server version
- Compressed responses are decoded

**Server options** (read at each call):

| Option | Default | Description |
|--------|---------|-------------|
| `curl_timeout` | 60 | Seconds allowed when the call gives no timeout |
| `curl_max_timeout` | 300 | Largest timeout a call may give |
| `curl_max_response_bytes` | 10485760 | Largest response body; at most 268435456 |
| `json_max_parse_depth` | 1000 | Nesting limit for `"parse"` |

**Examples:**
```moo
curl("https://api.example.com/data")   => "{\"ok\": true}"

r = curl("https://api.example.com/post",
         ["json" -> ["name" -> "value"], "full" -> 1, "parse" -> 1]);
if (maphaskey(r, "error"))
  return r["message"];
endif
return {r["status"], r["body"]};
```

**Errors:**
- E_PERM: Caller is not a wizard; outbound connections are disabled
  (`"Outbound network connections are disabled."`); the method is not in the
  compile-time list `CURL_ALLOWED_METHODS` (default: all seven)
- E_INVARG: A bad option, with one of these messages:
  - `"Option names must be strings"`, `"Unknown curl option"` (value: the name)
  - `"\"method\" must be a string"`, `"Unsupported request method"` (value: the method)
  - `"\"headers\" must be a map"`, `"Header names must be strings"`,
    `"Header values must be strings or lists of strings"`,
    `"Header values must be strings"`, `"Invalid header name"`,
    `"Invalid header value"` (a value with a control character other than tab)
  - `"\"body\" must be a (binary) string"`, `"\"body\" is an invalid binary string"`
  - `"\"json\" value cannot be represented as JSON"`
  - `"\"body\" and \"json\" cannot both be given"`
  - `"This request method does not accept a body"` (`GET`, `HEAD` or `OPTIONS` with a body)
  - `"\"timeout\" must be an integer"`,
    `"\"timeout\" must be between 1 and $server_options.curl_max_timeout seconds"`
  - `"\"max_size\" must be a positive integer"`
  - `"\"follow_redirects\" must be an integer or boolean"`, `"\"follow_redirects\" is out of range"`
  - `"\"include_headers\" cannot be combined with \"full\" or \"parse\""`
  - `"The timeout argument cannot be combined with an options map; use the \"timeout\" option"`
  - `"Timeout must be between 1 and $server_options.curl_max_timeout seconds"`
- E_QUOTA: Too many background calls are queued

`url_encode()` and `url_decode()` are in [strings.md](strings.md).

---

## 5. Listeners and Outbound Connections

### 5.1 listen

**Signature:** `listen(object, point [, options]) → INT`

**Description:** Creates a listener. Connections it accepts call their login
and connection hooks on `object`.

**Parameters:**
- `object` (OBJ): Object that handles the connections
- `point` (INT): Port number
- `options` (MAP, optional), keys matched without regard to case:
  - `"print-messages"`: true to send the server's connection messages ([server.md](../server.md) §5.4); default false
  - `"ipv6"`: true for IPv6; default IPv4
  - `"interface"` (STR): Interface name or address to bind to; default all
    interfaces. An empty string raises E_QUOTA, and a value that is not a string
    is ignored
  - `"TLS"`: true makes the listener TLS
  - `"certificate"`, `"key"` (STR): Paths of the certificate and private key;
    default the server's own ([server.md](../server.md) §6.8). They are read
    when a connection is accepted, so a bad path does not make `listen()` fail

**Returns:** `point`, which is the listener's descriptor for `unlisten()` and
`listeners()`, also for TLS and IPv6 listeners.

**Permissions:** Wizard only. Options are read before the permission check, so
an option error is reported even to a non-wizard.

**Examples:**
```moo
listen(#0, 8080, ["print-messages" -> 1])             => 8080
listen(#0, 7777, ["ipv6" -> 1, "interface" -> "::"])  => 7777
```

**Errors:**
- E_INVARG: `"TLS is not enabled"` (the server has no TLS context),
  `"Certificate path should be a string"`, `"Private key path should be a string"`;
  when several apply, the last in this order is reported
- E_PERM: Caller is not a wizard, or the system refuses the port to the server
- E_INVARG: `object` is not valid, or a listener with the same point and
  address family exists
- E_TYPE: `point` is not an INT, or `options` is not a map
- E_QUOTA: The address cannot be resolved or bound, or `"Failed to listen on port"`

---

### 5.2 unlisten

**Signature:** `unlisten(point [, ipv6]) → INT`

**Description:** Closes a listener. Returns 0. Connections it accepted stay open.

**Parameters:**
- `point` (ANY): The listener's descriptor
- `ipv6` (ANY, optional): If true, closes the IPv6 listener; otherwise the IPv4
  one. The two can share a port number

**Errors:**
- E_PERM: Caller is not a wizard (checked first)
- E_INVARG: There is no such listener

---

### 5.3 listeners

**Signature:** `listeners([find]) → LIST`

**Description:** Returns the active listeners, most recently created first.

**Parameters:**
- `find` (ANY, optional): An OBJ selects the listeners with that object; any
  other value selects those whose descriptor equals it. No match gives `{}`

**Returns:** List of MAP values:

| Key | Type | Value |
|-----|------|-------|
| `"object"` | OBJ | Object that handles the connections |
| `"port"` | INT | Descriptor |
| `"print-messages"` | INT | 1 if connection messages are sent |
| `"ipv6"` | INT | 1 for IPv6, 0 for IPv4 |
| `"interface"` | STR | Name or address of the bound interface |
| `"TLS"` | INT | 1 for a TLS listener (builds with `USE_TLS`) |

**Permissions:** None; any programmer may call it.

**Examples:**
```moo
listeners(7777)
=> {["interface" -> "0.0.0.0", "ipv6" -> 0, "object" -> #0, "port" -> 7777,
     "print-messages" -> 1, "TLS" -> 0]}
```

---

### 5.4 open_network_connection

**Signature:** `open_network_connection(host, port [, options]) → OBJ`

**Description:** Opens an outbound network connection. Available when the
server is built with `OUTBOUND_NETWORK` and not started with `-O`; the default
is on.

**Parameters:**
- `host` (STR): Host name or IP address
- `port` (INT): Port number
- `options` (MAP, optional), keys matched without regard to case:
  - `"ipv6"`: true resolves the host as IPv6; otherwise IPv4 only
  - `"listener"` (OBJ): object that handles the connection
  - `"tls"`: true makes the connection a TLS client. The server's certificate
    chain is verified (builds with `VERIFY_TLS_PEERS`, the default), but not
    that it was issued for `host`
  - `"tls_verify"`: read but has no effect

**Permissions:** Wizard only (checked before the options).

**Returns:** The new connection's negative object number (for use with
`read()`, `notify()`). The connect, including any TLS handshake, must finish
within `$server_options.outbound_connect_timeout` seconds (default 5). The
server does nothing else meanwhile.

**Connection behavior:** Without `"listener"` the connection's handler is `#0`,
it gets no initial empty input line, and it does not print connection
messages; with `"listener" -> OBJ` that object handles it (using that
listener's print-messages setting, or none for an object that is not a
listener) and it gets one initial empty input line, as an accepted connection
does. Outbound connections are never closed by `connect_timeout`.
`connection_info()` reports them with `"outbound" -> 1`. Connecting to one of
the server's own listeners gives two connections: the dialled end (returned)
and the accepted end.

**Errors:**
- E_PERM: Caller is not a wizard; `"TLS is not enabled"` (the server has no TLS
  context); outbound connections disabled (`"Outbound network connections are disabled."`)
- E_TYPE: `"listener should be an object"` (value: the value given)
- E_INVARG: `"getaddrinfo error"` (value: resolver error text) when the host has no address in the selected family; `"Connection failure"` (value: a system error text, which need not be that of the connect, because the server writes to its log before it reads the error) when the connect is refused, unreachable, the address is unavailable, or it times out (including a SIGALRM-driven timeout); `"TLS connection failed"` (value: TLS error text); `"Error creating TLS context"`
- E_QUOTA: socket setup failure, or another connect failure (`"Connection failure"`)

---

## 6. Connection Options

### 6.1 set_connection_option

**Signature:** `set_connection_option(conn, option, value) → INT`

**Description:** Sets an option of a connection. Returns 0. Option names are
matched without regard to case.

| Option | Value read back | Default | Description |
|--------|-----------------|---------|-------------|
| `"binary"` | INT 0/1 | 0 | Input and output are binary strings; see [server.md](../server.md) §6.6 |
| `"flush-command"` | STR | `$server_options.default_flush_command`, else `".flush"` | An input line equal to this, without regard to case, discards the waiting input lines and reports them. `""`, or a value that is not a string, means no flush command |
| `"hold-input"` | INT 0/1 | 0 | In-band input lines stay queued until a task calls `read()` or the option is turned off |
| `"disable-oob"` | INT 0/1 | 0 | Out-of-band lines are treated as ordinary input |
| `"intrinsic-commands"` | LIST | `{".program", "PREFIX", "SUFFIX", "OUTPUTPREFIX", "OUTPUTSUFFIX"}` | Commands the server itself handles ([login.md](../login.md) §5.4). Set it to a list of these names, or to an INT: nonzero for all, 0 for none |
| `"client-echo"` | INT 0/1 | 1 | Setting it sends telnet `IAC WONT ECHO` (true: the client echoes) or `IAC WILL ECHO` (false: it does not) |
| `"keep-alive"` | MAP | `["count" -> 5, "enabled" -> 0, "idle" -> 300, "interval" -> 120]` | TCP keep-alive. Set it to an INT to turn it on or off, or to a map with any of `"idle"`, `"interval"` and `"count"`; a map that is not empty turns it on, an empty one off. Values that are not positive INTs are ignored |

`"binary"`, `"hold-input"`, `"disable-oob"` and `"client-echo"` take any value
and store whether it is true.

**Errors:**
- E_PERM: Caller is neither a wizard nor self (checked first, so it applies
  even when `conn` is not connected)
- E_INVARG: `conn` is not connected, there is no such option, or the value is
  refused: `"intrinsic-commands"` accepts only an INT or a LIST of the names
  above (an abbreviation such as `".pr"` counts as `".program"`), and
  `"keep-alive"` only an INT or a MAP

---

### 6.2 connection_options

**Signature:** `connection_options(conn [, option]) → LIST or ANY`

**Description:** With `option` (STR), returns that option's value. Without it,
returns all options as a list of `{name, value}` pairs, in the order of the
table in §6.1.

**Examples:**
```moo
connection_options(player, "hold-input")  => 0
connection_options(player)[1]             => {"binary", 0}
```

**Errors:**
- E_INVARG: `conn` is not connected (checked first), or there is no such option
- E_PERM: Caller is neither a wizard nor self

---

## 7. Timeouts

### 7.1 idle_seconds

**Signature:** `idle_seconds(conn) → INT`

**Description:** Returns the seconds since the connection last received input,
or since it opened. Works for connections that have not logged in.

**Permissions:** None; any programmer may call it.

**Errors:**
- E_INVARG: `conn` is not connected

---

### 7.2 connected_seconds

**Signature:** `connected_seconds(conn) → INT`

**Description:** Returns the seconds since the connection logged in, or since
`switch_player()` last moved it.

**Permissions:** None; any programmer may call it.

**Errors:**
- E_INVARG: `conn` is not connected or has not logged in

---

## 8. Error Handling

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong number of arguments |
| E_TYPE | Argument of the wrong type |
| E_PERM | Caller is neither a wizard nor self, or not a wizard where one is needed; outbound connections disabled |
| E_INVARG | Object not connected; no such listener or option; connect failure |
| E_QUOTA | Listener or socket setup failed; too many background calls |

The order in which a function checks permission and connection differs; each
section gives it.
