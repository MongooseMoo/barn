# MOO Server Administration Built-ins

## Overview

Functions for server administration, monitoring, and control.

---

## 1. Server Information

### 1.1 server_version

**Signature:** `server_version([detail]) → ANY`

**Description:** Without arguments, returns the server's version string. An empty string or non-string argument returns the complete version information list.

**Returns:** The information list contains `major`, `minor`, `release`, `ext`, `string`, `os`, `features`, `options`, and `source`. A nonempty string selects a key or slash-separated nested path; one trailing slash is accepted. Keys are matched with regard to case. Unknown keys and traversal through a non-list value raise `E_INVARG`. Version numbers and source metadata describe the running server.

The `options` group lists the compile options as `{name, value}` pairs, whether
or not the option is set: a defined flag
option's value is `{0}`, an undefined option's value is `#-1`, a string option
(`NETWORK_PROTOCOL`, `OUT_OF_BAND_PREFIX`, `OUTBOUND_NETWORK`, ...) reports a
STR, and an integer
option (compiled limits such as `MAX_QUEUED_OUTPUT`, `DEFAULT_MAX_STACK_DEPTH`,
`DEFAULT_FG_TICKS`, `DEFAULT_BG_TICKS`, `DEFAULT_FG_SECONDS`,
`DEFAULT_BG_SECONDS`, `DEFAULT_MAX_STRING_CONCAT`, `MIN_STRING_CONCAT_LIMIT`,
`DEFAULT_MAX_LIST_VALUE_BYTES`, `MIN_LIST_VALUE_BYTES_LIMIT`,
`DEFAULT_MAX_MAP_VALUE_BYTES`, `MIN_MAP_VALUE_BYTES_LIMIT`) reports its
compiled INT value. So `server_version("options/ONLY_32_BITS")` is `#-1` on a
64-bit build rather than raising `E_INVARG`.

**Examples:**
```moo
server_version("string") == server_version()  => 1
server_version("source/vcs")  // Version-control system, or "unknown"
```

---

### 1.2 memory_usage

**Signature:** `memory_usage() → LIST`

**Description:** Returns the server process's memory statistics.

**Returns:** A list of five FLOATs read from `/proc/self/statm`, in pages:
`{size, resident, share, text, data}` (total program size, resident set,
shared pages, text, data + stack). On macOS, which has no `/proc`, only the
resident set size is available: it is reported in bytes as element 2 and the
other four elements are `0.0`.

**Errors:**
- E_FILE: `/proc/self/statm` cannot be opened (macOS: the resident-size query fails)
- E_NACC: `/proc/self/statm` cannot be parsed

No permission check: any programmer may call it.

---

### 1.3 usage

**Signature:** `usage() → LIST`

**Description:** Returns system load and process resource usage.

**Permissions:** Wizard only (`E_PERM` otherwise). Never raises any other error.

**Returns:** A 10-element list:
1. `{load1, load5, load15}`: system load averages as INTs in `sysinfo()`
   fixed-point form (load × 65536), not FLOATs; all 0 if `sysinfo()` fails
2. User CPU time (FLOAT seconds)
3. System CPU time (FLOAT seconds)
4. Minor page faults (INT)
5. Major page faults (INT)
6. Block input operations (INT)
7. Block output operations (INT)
8. Voluntary context switches (INT)
9. Involuntary context switches (INT)
10. Signals received (INT)

Elements 2-10 come from `getrusage(RUSAGE_SELF)`.

---

### 1.4 function_info

**Signature:** `function_info([name]) → LIST`

**Description:** Describes built-in functions.

**Parameters:**
- `name` (STR, optional): Function name, in any case

**Returns:** With `name`, `{name, min-args, max-args, types}`. `max-args` is -1
when there is no limit. `types` has one type code per argument position, up to
`max-args`, or up to `min-args` when there is no limit: the `typeof()` codes,
and -1 for any type, -2 for INT or FLOAT, -3 for INT or BOOL. Without `name`,
the list of these descriptions for every function.

No permission check: any programmer may call it.

**Examples:**
```moo
function_info("notify")  => {"notify", 2, 4, {1, 2, -1, -1}}
```

**Errors:**
- E_INVARG: No such function

---

### 1.5 db_disk_size

**Signature:** `db_disk_size() → INT`

**Description:** Returns the size in bytes of the database file: the output
file once this run has written a checkpoint, before that the input file.

No permission check: any programmer may call it.

**Errors:**
- E_QUOTA: `"No database file(s) available"`: neither file can be examined

---

### 1.6 malloc_stats

**Signature:** `malloc_stats() → MAP`

**Description:** Returns the memory allocator's statistics. The function exists
only in builds that use jemalloc.

**Returns:** A map of INT byte counts with the keys `"allocated"`, `"active"`,
`"resident"`, `"metadata"`, `"mapped"`, `"allocated_large"` and
`"active_large"`. A figure that the allocator does not supply is 0.

No permission check: any programmer may call it.

---

### 1.7 Verb cache statistics

`verb_cache_stats()` and `log_cache_stats()` are in [verbs.md](verbs.md) §12.

---

### 1.8 getenv

**Signature:** `getenv(name) → STR or INT`

**Description:** Returns the value of an environment variable of the server
process, as a binary string, or 0 if it is not set.

**Errors:**
- E_PERM: Caller is not a wizard

---

## 2. Server Control

### 2.1 shutdown

**Signature:** `shutdown([message [, panic]]) → INT`

**Description:** Requests server shutdown and returns 0.

**Parameters:**
- `message` (STR, optional): Text added to the shutdown message
- `panic` (ANY, optional): If true, the server panics at once

**Permissions:** Wizard only.

**Behavior:**
- Normal: the calling task runs on, and the server shuts down after its current
  run ([server.md](../server.md) §4.1). The text logged and sent to every
  connection is `shutdown() called by NAME (#N)`, followed by `: message` if
  one is given
- Panic: the call does not return. The server logs `PANIC: message`, writes a
  panic dump and aborts ([server.md](../server.md) §4.2)

**Examples:**
```moo
shutdown();                           // Normal shutdown
shutdown("Maintenance");              // With message
shutdown("Emergency!", 1);            // Panic
```

**Errors:**
- E_PERM: Caller is not a wizard

---

### 2.2 dump_database

**Signature:** `dump_database() → INT`

**Description:** Requests a database checkpoint.

**Permissions:** Wizard only.

**Behavior:**
- Only records the request and returns 0 at once (does not block)
- The server performs the checkpoint after the calling task's run has
  finished, so `#0:checkpoint_started()`, the checkpoint itself and
  `#0:checkpoint_finished()` observe every write the caller made after
  calling `dump_database()`

**Examples:**
```moo
dump_database();
```

**Errors:**
- E_PERM: Caller is not a wizard

---

### 2.3 load_server_options

**Signature:** `load_server_options() → INT`

**Description:** Refreshes the server's cached option values from the
properties of the `$server_options` object (`#0.server_options` must hold a
valid object; each option is a property on it).

**Permissions:** Wizard only.

**Behavior:**
- Re-reads every cached option: each `protect_<builtin>` flag, each
  `protect_<builtin-property>` flag, and the cached miscellaneous options
  (`max_list_value_bytes`, `max_map_value_bytes`, `max_string_concat`,
  `max_concat_catchable`, `include_rt_vars`, `max_queued_output`, ...).
- An option of the wrong type reads as its default; out-of-range values are
  clamped to the compiled limits. Nothing is rejected: the call never raises
  `E_INVARG` and returns 0.
- Uncached options (for example `fg_ticks`, `bg_ticks`,
  `pcre_match_max_iterations`, `sqlite_max_handles`) are read from
  `$server_options` each time they are used and need no reload.
- The refresh takes effect in the calling task before it finishes: a lowered
  `max_string_concat` makes the next concatenation in the same task raise
  `E_QUOTA`, and `yin()` in the same task validates against a raised
  `fg_ticks`. The exception is `max_stack_depth`, which is sampled when a task
  starts: raising it and reloading does not deepen the running task's stack
  (recursing past the old limit still raises `E_MAXREC`), but tasks started
  afterwards get the new depth.

**Examples:**
```moo
add_property($server_options, "max_string_concat", 100000, {player, "r"});
load_server_options();  // Apply new limit
```

**Errors:**
- E_PERM: Caller is not a wizard

---

### 2.4 Protected Builtins

When `$server_options.protect_<name>` is true (as cached by
`load_server_options()`), every call to builtin `<name>` from a frame whose
`this` is not `#0` is redirected to `#0:bf_<name>(@args)`, and the builtin
call returns whatever that verb returns. The redirect does not depend on the
caller's wizard bit: a wizard's eval frame and a verb on an ordinary object
both get the wrapper's result. The wrapper itself (`this == #0`) reaches the
real builtin.

If `#0:bf_<name>` does not exist (or the call fails), a wizard falls through to
the real builtin and a non-wizard gets `E_PERM`. `E_MAXREC` from the wrapper
call is returned as `E_MAXREC`.

```moo
// with $server_options.protect_valid = 1 and
// #0:bf_valid = "return valid(args[1]) + 10;"  then load_server_options():
{valid(#0), valid(#-1)}   // wizard eval
=> {11, 10}
```

---

## 3. Logging

### 3.1 server_log

**Signature:** `server_log(message [, level]) → INT`

**Description:** Writes `> message` to the server log and returns 0.

**Parameters:**
- `message` (STR): Message to log
- `level` (ANY, optional): How the line is marked

| `level` | Line begins with |
|---------|------------------|
| not given, 0 to 4, or any other false value | no mark |
| 5 | `!!! ` (notice) |
| 6 | `### ` (warning) |
| 7, or any other true value | `*** ` (error) |

**Examples:**
```moo
server_log("Player count: " + tostr(length(connected_players())));
server_log("Quota exceeded for #123", 6);  // Warning
```

**Errors:**
- E_PERM: Caller is not a wizard

---

## 4. Object Management

`reset_max_object()` and `renumber()` are in [objects.md](objects.md) §7.2 and §7.8.

---

## 5. Connection Management

Connection, listener and output functions are in [network.md](network.md).

---

## 6. Network Functions

`open_network_connection()`, `listen()`, `unlisten()`, `listeners()` and
`curl()` are in [network.md](network.md) §4 and §5.

---

## 7. Garbage Collection

Both functions need a build with `ENABLE_GC`, which is the default.

### 7.1 run_gc

**Signature:** `run_gc() → INT`

**Description:** Requests a run of the cycle collector for anonymous objects
and returns 0. The collection happens after the calling task's run, not during
the call.

**Errors:**
- E_PERM: Caller is not a wizard

---

### 7.2 gc_stats

**Signature:** `gc_stats() → MAP`

**Description:** Returns the collector's count of values in each state, as INTs
under the keys `"black"`, `"gray"`, `"green"`, `"pink"`, `"purple"`, `"white"`
and `"yellow"`. The counts cover only the values the collector is holding as
possible roots, not every value in memory.

**Errors:**
- E_PERM: Caller is not a wizard

---

## 8. Error Handling

| Error | Condition |
|-------|-----------|
| E_PERM | Caller is not a wizard |
| E_INVARG | Unknown function or version key |
| E_TYPE | Argument of the wrong type |
| E_ARGS | Wrong number of arguments |
| E_QUOTA | No database file to measure |
