# MOO Task Management Built-ins

## Overview

Functions for managing tasks. The task model is described in [../tasks.md](../tasks.md).

---

## 1. Current Task

### 1.1 task_id

**Signature:** `task_id() → INT`

**Description:** Returns the current task's ID, an integer from 1 to 2147483647
(see [tasks.md §3.3](../tasks.md)).

**Examples:**
```moo
id = task_id();   => 12345 (varies)
```

---

### 1.2 caller (variable)

**Type:** OBJ, or ANON or WAIF when the caller is an anonymous object or a WAIF

A variable, not a function: `caller()` is a compile error. Its value in each
kind of call is given in [tasks.md §10.1](../tasks.md).

---

### 1.3 caller_perms

**Signature:** `caller_perms() → OBJ`

**Description:** Returns the programmer of the calling activation, or `#-1`
in the task's root activation.

---

### 1.4 set_task_perms

**Signature:** `set_task_perms(who) → INT`

**Description:** Sets the programmer of the current activation only. Returns 0.

**Permissions:** A wizard may set any object number, including one that is not
valid; a non-wizard only its current programmer, otherwise `E_PERM`. The check is
against the running programmer, not the connected `player`.

**Examples:**
```moo
set_task_perms(caller_perms());  // Run with the caller's permissions
```

---

### 1.5 task_perms (ToastStunt)

**Signature:** `task_perms() → OBJ`

**Description:** Returns the programmer of the current activation.

---

## 2. Task Information

### 2.1 callers

**Signature:** `callers([include_line_numbers]) → LIST`

**Description:** Returns the call stack above the current activation, nearest
caller first. The current activation is not included, so in the root activation
the result is `{}`.

**Returns:** List of frames, each:
```moo
{this, verb_name, programmer, verb_loc, player, [line_no]}
```

- `verb_name` is the name the verb was called by.
- A builtin that called the verb (for example `move()` calling `:accept`) has
  its own frame `{#-1, builtin_name, #-1, #-1, player}`; its `line_no` is not a
  line of code.
- `eval()` code has a frame with verb name `""` and verb location `#-1`.

**Examples:** In a verb `f` on `#10` that `#10:g` calls, where `g` is the root
activation and the programmer and player are `#3`:
```moo
callers()    => {{#10, "g", #3, #10, #3}}
callers(1)   => {{#10, "g", #3, #10, #3, 1}}
```

**Note:** The argument may be any type; any true value adds line numbers.

---

### 2.2 task_stack (ToastStunt)

**Signature:** `task_stack(task_id [, line_numbers [, include_vars]]) → LIST`

**Description:** Returns the stack of a task waiting in suspend() (including
one already resumed and not yet run), in read() or read_http(), on exec(), or
on a background thread.

**Parameters:**
- `task_id` (INT): Task ID to inspect (required)
- `line_numbers` (ANY, optional): Include each frame's line number if truthy
- `include_vars` (ANY, optional): Include each frame's variables if truthy

**Returns:** List of frames in the layout of `callers()`, starting with the
activation the task is paused in. With `include_vars` each frame ends with a
map from variable name to value. A builtin that called one of the verbs has its
own frame, as in `callers()`.

**Errors:**
- E_INVARG: No such task among those above (including the current task and a
  forked task that has not yet started)
- E_PERM: Caller is neither a wizard nor the programmer of the task's current
  verb

---

### 2.3 queued_tasks

**Signature:** `queued_tasks([include_vars [, return_count]]) → LIST or INT`

**Description:** Returns the waiting tasks the caller may see, or their number.
A wizard sees every task; another programmer sees
the tasks it may kill (see [tasks.md §7.1](../tasks.md)).

**Parameters:**
- `include_vars` (INT or BOOL, optional): If truthy, each entry has the `vars` field
- `return_count` (INT or BOOL, optional): If truthy, the number of tasks is returned instead of the list

An argument of any other type raises `E_TYPE`
(`builtins/flag_args_accept_bool.yaml`).

**Returns:** Each list entry is:
```moo
{task_id, start_time, 0, 30000, programmer, verb_loc, verb_name, line, this, bytes, [vars]}
```

| Field | Value |
|---|---|
| `task_id` | The task's ID |
| `start_time` | Time the task is due, rounded to the nearest second; `9223372036854775807` if suspended indefinitely; `-1` if in `read()` or `read_http()`; a status string if waiting on `exec()` (the command's path) or a background thread (`"waiting on thread N"`) |
| `0`, `30000` | Constants: `30000` does not follow `$server_options.bg_ticks` |
| `programmer` | Programmer of the top activation; for a task in `read()` or `read_http()`, the connection's player |
| `verb_loc` | Object defining the verb, `#-1` for `eval()` code |
| `verb_name` | The verb's whole names string, not the name it was called by; `"Input to EVAL"` for `eval()` code |
| `line` | Current line number; for a fork not yet started, the line of its body |
| `this` | `this` of the top activation |
| `bytes` | Memory used by the task, in bytes; it grows with the values in its variables |
| `vars` | Map from variable name to value, for the top activation; never present for a task waiting on `exec()` or a background thread |

An anonymous object the caller does not control is shown as an invalid
anonymous object.

**Order:** tasks in `read()` on connections with nothing else queued; then each
active queue's reading task and due background tasks; then waiting forks and
suspended tasks by start time; then tasks waiting on `exec()` and threads. The
running task and input lines not yet processed are not listed.

**Examples:**
```moo
tasks = queued_tasks();              // Basic list
tasks = queued_tasks(1);            // Include variables
count = queued_tasks(0, 1);         // Just get the count
for task in (tasks)
    notify(player, "Task " + tostr(task[1]) + " at " + tostr(task[2]));
endfor
```

---

### 2.4 finished_tasks (ToastStunt)

**Signature:** `finished_tasks() → LIST`

**Description:** Returns a record of each recent run, oldest first. Wizard only
(`E_PERM` otherwise).

**Notes:**
- Only available when compiled with `SAVE_FINISHED_TASKS`, which is off by
  default. A build with it reports the value as `SAVE_FINISHED_TASKS` in
  `server_version("options")`.
- One record is added per run: a new task, and each resumption after a suspend.
  Fields describe the activation on top of the stack when the run started.
- The newest `$server_options.finished_tasks_limit` records are kept (default
  the compiled `SAVE_FINISHED_TASKS`, never fewer than 1).

**Returns:** List of maps with these keys:

| Key | Value |
|---|---|
| `this` | `this` of the top activation |
| `player` | player |
| `programmer` | programmer |
| `receiver` | object the verb was looked up on (`#-1` for an anonymous object, the class for a WAIF) |
| `object` | object defining the verb |
| `verb` | verb name as called, `"n/a"` for `eval()` code |
| `fullverb` | the verb's whole names string, `"Input to EVAL"` for `eval()` code |
| `foreground` | 1 for a new command or server task, 0 for a forked task or a resumption |
| `suspended` | 1 if the run ended by suspending |
| `time` | wall seconds the run took (FLOAT) |

---

### 2.5 queue_info (ToastStunt)

**Signature:** `queue_info([who]) → LIST, MAP or INT`

**Description:** Returns information about the server's task queues. A queue belongs to a connection's player (a negative number
before login) or to a programmer with background tasks.

**Returns:**
- Without an argument, for any caller: a list of the objects that own a queue.
- With `who`, for a non-wizard: the number of background tasks (forks and
  suspended tasks) queued for `who`, 0 if it has no queue. This is the number
  the queued-task limit applies to ([tasks.md §5.3](../tasks.md)).
- With `who`, for a wizard: 0 if `who` has no queue, otherwise a map:

| Key | Value |
|---|---|
| `player` | owner of the queue (OBJ) |
| `handler` | listener object of its connection (OBJ) |
| `connected` | whether it has a connection (BOOL) |
| `total_input_length` | bytes of queued input (INT) |
| `last_input_task_id` | ID of the last task started by its input (INT) |
| `input_suspended` | whether the server has stopped reading from the connection because too much input is queued (BOOL) |
| `usage` | accumulated usage ([tasks.md §11.1](../tasks.md)), `-1` while the queue is idle (INT) |
| `num_bg_tasks` | background tasks queued (INT) |
| `hold_input` | the `hold-input` connection option (BOOL) |
| `disable_oob` | the `disable-oob` connection option (BOOL) |
| `reading` | whether a task waits in `read()` or `read_http()` (BOOL) |
| `parsing` | whether that task is in `read_http()` (BOOL) |
| `reading_task_id` | ID of that task, or 0 (INT) |

**Errors:**
- E_TYPE: `who` is not an object

---

## 3. Task Control

### 3.1 suspend

**Signature:** `suspend([seconds]) → VALUE`

**Description:** Suspends the current task.

**Parameters:**
- `seconds` (INT or FLOAT, optional): How long to suspend

**Behavior:**
- Without an argument the task waits until it is resumed
- With `seconds` it waits for that long, or until it is resumed
- The task resumes as a background task with fresh background limits

**Returns:** Value passed to `resume()`, or 0 on timeout. If `resume()` passed
an error value (ERR), it is raised here instead of returned.

**Examples:**
```moo
suspend(5);        // Sleep 5 seconds
val = suspend();   // Wait for resume
```

**Errors:**
- E_TYPE: `seconds` is not a number
- E_INVARG: `seconds` is negative
- E_QUOTA: The queued-task limit of the calling verb's programmer is reached
  (see [tasks.md §5.3](../tasks.md))

---

### 3.2 resume

**Signature:** `resume(task_id [, value]) → INT`

**Description:** Makes a task waiting in suspend() runnable now, or replaces
the pending value of one already resumed (see [tasks.md §6.2](../tasks.md)).
Returns 0.

**Parameters:**
- `task_id` (INT): Task to resume
- `value` (ANY): Value returned by suspend() (default: 0); an error value is
  raised there instead

**Examples:**
```moo
resume(other_task, "wake up!");
```

**Errors:**
- E_INVARG: No task waiting in suspend() or already resumed has this ID
  (including the current task, a task in read(), read_http(), exec() or a
  background thread, and a forked task not yet started)
- E_PERM: Caller is neither a wizard nor the programmer of the verb the task
  is suspended in, who need not be the programmer that started the task

---

### 3.3 kill_task

**Signature:** `kill_task(task_id) → INT`

**Description:** Terminates a task and returns 0. Killing the current task ends
it at once.

**Permissions:** See [tasks.md §7.1](../tasks.md).

**Examples:**
```moo
kill_task(runaway_task);
```

**Errors:**
- E_INVARG: No such task
- E_PERM: The caller may not kill the task

---

### 3.4 read

**Signature:** `read([conn [, non_blocking]]) → STR or INT`

**Description:** Reads one line of input from a connection.

**Parameters:**
- `conn` (OBJ, optional): Connection to read from. Default: the player of the
  task's root activation
- `non_blocking` (ANY, optional): If truthy, do not wait

**Behavior:**
- Suspends the task until a line arrives, then returns it. Lines already queued
  are used first, even with the `hold-input` option set. Out-of-band lines are
  not given to `read()`.
- With `non_blocking`, returns the next queued line, or `0` if there is none.
- The task resumes with background limits.

**Examples:**
```moo
notify(player, "Enter your name: ");
name = read(player);
```

**Errors**, in order:
- E_PERM: With `conn`, the caller is neither a wizard nor the owner of the
  object `conn`. Without `conn`, the caller is not a wizard, or the current task
  is not the last one started by that connection's input
- E_INVARG: `conn` has no connection, the connection has closed and its input is
  used up, or (when it would wait) another task is already reading from it
- E_INVARG is also raised in a waiting task when the connection closes

---

### 3.5 read_http (ToastStunt)

**Signature:** `read_http(type [, conn]) → MAP`

**Description:** Reads and parses one HTTP message from a connection, suspending
the task until it is complete. Line endings reach the parser only when the
connection is in binary mode.

**Parameters:**
- `type` (STR): `"request"` or `"response"`, in any letter case
- `conn` (OBJ, optional): As for `read()`

**Returns:** A map with these keys:

| Key | Value |
|---|---|
| `"method"`, `"uri"` | Request method and URI (requests) |
| `"status"` | Status code, INT (responses) |
| `"headers"` | Map from header name to value |
| `"body"` | Body as a binary string, present only if there was one |
| `"upgrade"` | 1 if the message asks for a protocol upgrade |
| `"error"` | `{name, description}` when the message could not be parsed, e.g. `"INVALID_METHOD"` |

If a queued line is not a valid binary string the call returns `0`.

**Errors**, in order:
- E_INVARG: `type` is neither `"request"` nor `"response"`
- E_PERM: As for `read()`
- E_INVARG: As for `read()`. A response whose end is marked only by the
  connection closing is returned, not an error

---

## 4. Resource Limits

### 4.1 ticks_left

**Signature:** `ticks_left() → INT`

**Description:** Returns the ticks remaining in the current run (limits:
[tasks.md §1](../tasks.md)).

**Note:** `eval()` code runs inside the calling task, so it reports and consumes
the caller's budget.

---

### 4.2 seconds_left

**Signature:** `seconds_left() → INT`

**Description:** Returns the whole seconds remaining before the current run's
time limit, with any fraction dropped. It can be 0 while the run still has part
of a second left.

**Note:** `eval()` code shares the calling task's limit. What the limit counts is
in [tasks.md §4.3](../tasks.md).

---

### 4.3 yin (ToastStunt: yield if needed)

**Signature:** `yin([seconds [, min_ticks [, min_seconds]]]) → VALUE`

**Description:** Suspends the task only if it is low on ticks or seconds.

**Parameters:**
- `seconds` (INT or FLOAT, optional): How long to suspend if it yields (default 0)
- `min_ticks` (INT, optional): Yield when `ticks_left() < min_ticks` (default 2000)
- `min_seconds` (INT, optional): Yield when the seconds left are below
  `min_seconds` (default 2)

**Semantics:**
- Otherwise returns `0` at once without suspending.
- When it yields, the task resumes as a background task with fresh background
  limits, and `yin()` returns the value passed to `resume()` (0 by default).
- With any argument supplied, a negative `seconds`, a nonpositive threshold, or
  a threshold at or above `fg_ticks` / `fg_seconds` raises `E_INVARG`; omitted
  thresholds are then checked at their defaults. With
  `$server_options.fg_ticks` set to 1000, `yin(0)` raises `E_INVARG` and `yin()`
  does not.
- It raises `E_QUOTA` if it has to suspend and the queued-task limit is
  reached.

**Examples:**
```moo
for i in [1..10000]
    yin();         // Yield only when fewer than 2000 ticks or 2 seconds remain
    this:process_item(i);
endfor
```

---

### 4.4 set_thread_mode (ToastStunt)

**Signature:** `set_thread_mode([mode]) → INT`

**Description:** Controls whether threaded builtins run in background threads for
the current activation. They are `sort`, `all_members`,
`connection_name_lookup`, `curl`, `sqlite_query` and `sqlite_execute`, and also
`argon2` and `argon2_verify` when compiled with `THREAD_ARGON2` (off by default).

**Parameters:**
- `mode` (INT or BOOL, optional): The new mode, by its truth value. Any other
  type raises `E_TYPE`.

**Returns:** The current mode without an argument, 0 with one.

**Activation scope:** The mode belongs to the running activation, not the task. A
new activation starts with the mode on: a verb call, a `pass()` target, `eval()`
code, and a forked task. The exception is a protected builtin's `#0:bf_<name>`
wrapper, which starts with the mode of the verb that called the builtin. A
callee's change never reaches its caller, on return or on error unwind. An
activation keeps its own mode across `suspend()` and resumption.

**Threaded calls, mode on:**
- Every call suspends the task, even one with no work to do (`sort({})`), and
  other tasks run meanwhile.
- The task resumes as a background task, so `ticks_left()` and `seconds_left()`
  restart at the background limits after the call.
- An error value produced by the work is raised at the call site on resumption.
- The call raises `E_QUOTA`, without suspending, when
  `$server_options.max_background_threads` calls (default 20) are already in
  progress or at the queued-task limit ([tasks.md §5.3](../tasks.md)).
- The work runs on a pool of 2 threads, so further calls wait their turn.

**Threaded calls, mode off:**
- The work runs inline: the task does not suspend and its budget is not reset.
- An error value from the work is returned as the call's value rather than
  raised: `sort({1, "a"})` returns `E_TYPE`.

Argument type and count errors are raised in either mode, before any work
starts.

---

### 4.5 threads (ToastStunt)

**Signature:** `threads() → LIST`

**Description:** Returns a list of the integer handles of background thread
calls in progress, including those waiting for a pool thread and those whose
task has been killed.

**Notes:**
- Handles count up from 1 and start again at 1 when none is in progress.

**Errors:**
- E_PERM: Not a wizard

---

### 4.6 thread_pool (ToastStunt)

**Signature:** `thread_pool(function, pool [, value]) → INT`

**Description:** Replaces the pool of threads that runs threaded builtins.

**Parameters:**
- `function` (STR): Only `"INIT"` is accepted.
- `pool` (STR): Only `"MAIN"` is accepted.
- `value` (INT, optional): Number of threads, default 0. Its low 32 bits are read
  as a signed number.

Both names are case-sensitive.

**Semantics:**
- `value > 0` makes a new pool with that many threads.
- `value` 0 leaves no pool: the next threaded builtin called with the thread
  mode on then crashes the server.

**Returns:** 1 on success.

**Errors**, in order:
- E_PERM: Not a wizard
- E_INVARG, message `"Invalid thread pool"`: `pool` is not `"MAIN"`
- E_INVARG, message `"Invalid function"`: `function` is not `"INIT"`
- E_INVARG, message `"Invalid number of threads"`: `value` is negative

---

### 4.7 background_test (ToastStunt, optional)

**Signature:** `background_test([message [, seconds]]) → STR`

**Description:** Sleeps for `seconds` in a background thread and returns
`message`.

**Notes:**
- Only available when compiled with `BACKGROUND_TEST`, which is off by default.
- Defaults: `message` is "Hello, world.", `seconds` is 5.
- It is a threaded builtin, so it suspends when the thread mode is on (§4.4).

---

## 5. Task-Local Storage

### 5.1 set_task_local

**Signature:** `set_task_local(value) → INT`

**Description:** Stores a single value of any type in task-local storage and
returns 0. Each call replaces the previous value.

**Permissions:** Wizard only, otherwise `E_PERM`.

**Examples:**
```moo
set_task_local({#123, "request-456", time()});  // Store tuple
```

---

### 5.2 task_local

**Signature:** `task_local() → VALUE`

**Description:** Returns the value stored with `set_task_local()`, or an empty
map if none (see [tasks.md §9](../tasks.md)).

**Permissions:** Wizard only, otherwise `E_PERM`.

**Examples:**
```moo
data = task_local();  // Get stored value
if (typeof(data) == LIST)
    {obj, request_id, timestamp} = data;
endif
```

---

## 6. Fork Statement

`fork` is a statement, not a builtin. See [tasks.md §3.2](../tasks.md).

---

## 7. Server Control

`server_version()`, `memory_usage()`, `shutdown()` and `dump_database()` are
documented in [server.md](server.md) §1.1, §1.2, §2.1 and §2.2.

---

## 8. Connection Management

`connected_players()`, `connection_name()`, `connection_name_lookup()`,
`boot_player()`, `notify()`, `force_input()`, `flush_input()`,
`output_delimiters()`, `switch_player()`, `connected_seconds()` and
`idle_seconds()` are documented in [network.md](network.md).

---

## 9. Exception Raising

### 9.1 raise

**Signature:** `raise(code [, message [, value]])`

**Description:** Raises an error that can be caught by try/except blocks or catch
expressions, or propagates to the caller.

**Parameters:**
- `code` (ANY): An error constant or any other value. A handler catches it if its code list contains an
  equal value, or is `ANY`
- `message` (STR, optional): Error message. Default: the standard text of an
  error code (`"Invalid argument"` for E_INVARG), or the `tostr()` text of
  another value
- `value` (ANY, optional): Additional error data, default 0

**Behavior:**
- The three values are elements 1 to 3 of the variable in `except e (...)`
- If no handler catches it, the task ends ([tasks.md §12.1](../tasks.md))
- In a verb without the `d` flag nothing is raised: the call returns `code`

**Examples:**
```moo
raise(E_INVARG);                        // Simple raise with code only
raise(E_INVARG, "Invalid user object"); // With custom message
raise(E_PERM, "Access denied", #123);   // With message and value
raise("my-error");                      // Caught by except ("my-error") or ANY
```

**Common patterns:**
```moo
// Validation
if (!valid(what))
    raise(E_INVARG, "Object does not exist");
endif

// Permission checking
if (!caller_perms().wizard)
    raise(E_PERM, "Wizard access required");
endif

// Re-raise with context
try
    this:risky_operation();
except e (ANY)
    raise(e[1], "Failed during startup: " + e[2], e[3]);
endtry
```

**Errors:**
- E_TYPE: `message` is not a string

**Notes:**
- An error raised in a `finally` block replaces a pending error from the `try`
  block.
- An error raised in the default value of a catch expression is not caught by
  that expression.

---

## 10. Error Handling

- Every builtin here raises `E_TYPE` for an argument of the wrong type and
  `E_ARGS` for a wrong argument count.
- `E_INTRPT` is raised in a task that was waiting in `read()`, `read_http()`,
  `exec()` or a background thread when the database was saved, after a restart
  from that checkpoint ([tasks.md §11.3](../tasks.md)).
