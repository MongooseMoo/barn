# MOO Task Management Built-ins

## Overview

Functions for managing tasks. The task model is described in [../tasks.md](../tasks.md).

---

## 1. Current Task

### 1.1 task_id

**Signature:** `task_id() → INT`

**Description:** Returns current task's ID, an integer from 1 to 2147483647.
The task keeps it across suspension. See [tasks.md §3.3](../tasks.md).

**Examples:**
```moo
id = task_id();   => 12345 (varies)
```

---

### 1.2 caller (variable)

**Type:** `OBJ`

**Description:** Builtin variable containing the object that called current verb.

**Note:** This is a **variable**, not a function. Use `caller` (no parentheses).

---

### 1.3 caller_perms

**Signature:** `caller_perms() → OBJ`

**Description:** Returns the programmer of the calling activation, or `#-1`
in the task's root activation (execute.cc `bf_caller_perms`). In a server
callback's root activation it is therefore `#-1` (see
[tasks.md §10.3](../tasks.md)).

---

### 1.4 set_task_perms

**Signature:** `set_task_perms(who) → INT`

**Description:** Sets the programmer of the current (top) activation
(execute.cc `bf_set_task_perms`). Returns 0.

**Permissions:** A wizard may set any object number, including one that is not
valid; a non-wizard only its current programmer, otherwise `E_PERM`.

**Examples:**
```moo
set_task_perms(caller_perms());  // Run with the caller's permissions
```

---

### 1.5 task_perms (ToastStunt)

**Signature:** `task_perms() → OBJ`

**Description:** Returns the programmer of the current activation
(execute.cc `bf_task_perms`, `RUN_ACTIV.progr`). This differs from
`caller_perms()`, which reports the calling activation's programmer.

---

## 2. Task Information

### 2.1 callers

**Signature:** `callers([include_line_numbers]) → LIST`

**Description:** Returns the call stack above the current activation, nearest
caller first (execute.cc `bf_callers`, `make_stack_list`). The current
activation is not included, so in the root activation the result is `{}`.

**Returns:** List of frames, each:
```moo
{this, verb_name, programmer, verb_loc, player, [line_no]}
```

- `verb_name` is the name the verb was called by.
- A builtin that called the verb (for example `move()` calling `:accept`)
  has its own frame `{#-1, builtin_name, #-1, #-1, player}`; its `line_no` is an
  internal step number.
- `eval()` code has a frame with verb name `""` and verb location `#-1`.

**Examples:**
```moo
callers()
  => {{#62, "look", #2, #62, #100},
      {#100, "command", #2, #6, #100}}

callers(1)
  => {{#62, "look", #2, #62, #100, 1},
      {#100, "command", #2, #6, #100, 5}}
```

**Note:** The argument may be any type; any true value adds line numbers.

---

### 2.2 task_stack (ToastStunt)

**Signature:** `task_stack(task_id [, line_numbers [, include_vars]]) → LIST`

**Description:** Returns the stack of a task waiting in suspend() (including
one already resumed and not yet run), in read() or read_http(), on exec(), or
on a background thread (execute.cc `bf_task_stack`, tasks.cc
`find_suspended_task`).

**Parameters:**
- `task_id` (INT): Task ID to inspect (required)
- `line_numbers` (ANY, optional): Include each frame's line number if truthy
- `include_vars` (ANY, optional): Include each frame's variables if truthy

**Returns:** List of frames in the layout of `callers()`, starting with the
activation the task is paused in. With `include_vars` each frame ends with a
map from variable name to value.

**Errors:**
- E_INVARG: No such task among those above (including the current task and a
  forked task that has not yet started)
- E_PERM: Caller is neither a wizard nor the programmer of the task's current
  verb

---

### 2.3 queued_tasks

**Signature:** `queued_tasks([include_vars [, return_count]]) → LIST or INT`

**Description:** Returns the waiting tasks the caller may see, or their number
(tasks.cc `bf_queued_tasks`). A wizard sees every task; another programmer sees
the tasks it may kill (see [tasks.md §7.1](../tasks.md)).

**Parameters:**
- `include_vars` (INT or BOOL, optional): If truthy, include variable info in task records
- `return_count` (INT or BOOL, optional): If truthy, return count (INT) instead of list

Both are `TYPE_FLAG` arguments: an INT or BOOL is accepted, any other type
raises `E_TYPE` (`builtins/flag_args_accept_bool.yaml`).

**Returns:**
- Without `return_count`: List of task info:
  ```moo
  {task_id, start_time, 0, 30000, programmer, verb_loc, verb_name, line, this, bytes, [vars]}
  ```
- With `return_count`: Integer count of queued tasks

| Field | Value |
|---|---|
| `task_id` | The task's ID |
| `start_time` | Time the task is due, rounded to the nearest second; `9223372036854775807` if suspended indefinitely; `-1` if in `read()` or `read_http()`; a status string if waiting on `exec()` (the command's path) or a background thread (`"waiting on thread N"`) |
| `0`, `30000` | Obsolete; `30000` is the compiled `DEFAULT_BG_TICKS` |
| `programmer` | Programmer of the top activation; for a task in `read()` or `read_http()`, the connection's player |
| `verb_loc` | Object defining the verb, `#-1` for `eval()` code |
| `verb_name` | The verb's whole names string; `"Input to EVAL"` for `eval()` code |
| `line` | Current line number; for a fork not yet started, the line of its body |
| `this` | `this` of the top activation |
| `bytes` | Approximate memory used by the task |
| `vars` | Map from variable name to value, for the top activation; never present for a task waiting on `exec()` or a background thread |

An anonymous object the caller does not control is shown as an invalid
anonymous object.

**Order:** tasks in `read()` on connections with nothing else queued; then each
active queue's reading task and due background tasks; then waiting forks and
suspended tasks by start time; then tasks waiting on `exec()` and threads. The
running task is not listed.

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

**Description:** Returns a record of each recent interpreter run, oldest first. Wizard only (`E_PERM` otherwise).

**Notes:**
- Only available when compiled with `SAVE_FINISHED_TASKS`, which is commented out in `options.h`, so a default build does not have it. A build with it reports the configured limit as `SAVE_FINISHED_TASKS` in `server_version("options")` (15 in the build the conformance suite uses).
- One record is added per run: a new task, and each resumption after a suspend. Fields describe the activation on top of the stack when the run started.
- The newest `$server_options.finished_tasks_limit` records are kept (default the compiled `SAVE_FINISHED_TASKS`, never fewer than 1).

**Returns:** List of maps with these keys:

| Key | Value |
|---|---|
| `this` | `this` of the top activation |
| `player` | player |
| `programmer` | effective programmer |
| `receiver` | object the verb was looked up on (`#-1` for an anonymous object, the class for a WAIF) |
| `object` | object defining the verb |
| `verb` | verb name as called, or `"n/a"` if empty |
| `fullverb` | the verb's whole names string, or `"n/a"` if empty |
| `foreground` | 1 for a new command or server task, 0 for a forked task or a resumption |
| `suspended` | 1 if the run ended by suspending |
| `time` | wall seconds the run took (FLOAT) |

---

### 2.5 queue_info (ToastStunt)

**Signature:** `queue_info([who]) → LIST, MAP or INT`

**Description:** Returns information about the server's task queues (tasks.cc
`bf_queue_info`). A queue belongs to a connection's player (a negative number
before login) or to a programmer with background tasks.

**Returns:**
- Without an argument, for any caller: a list of the objects that own a queue.
- With `who`, for a non-wizard: the number of background tasks (forks and
  suspended tasks) queued for `who`, 0 if it has no queue. This is the number
  the queued-task limit applies to.
- With `who`, for a wizard: 0 if `who` has no queue, otherwise a map:

| Key | Value |
|---|---|
| `player` | owner of the queue (OBJ) |
| `handler` | listener object of its connection (OBJ) |
| `connected` | whether it has a connection (BOOL) |
| `total_input_length` | bytes of queued input (INT) |
| `last_input_task_id` | ID of the last task started by its input (INT) |
| `input_suspended` | whether the server has stopped reading from the connection because too much input is queued (BOOL) |
| `usage` | accumulated usage used for scheduling, `-1` while the queue is idle (INT) |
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

**Description:** Suspends current task (execute.cc `bf_suspend`).

**Parameters:**
- `seconds` (INT or FLOAT, optional): How long to suspend

**Behavior:**
- Without args: suspend indefinitely (until resumed)
- With seconds: suspend for that duration
- The task resumes as a background task with fresh background limits

**Returns:** Value passed to `resume()`, or 0 on timeout. If `resume()` passed
an error value (ERR), it is raised here instead of returned.

**Timeout limitation:** There is no way to distinguish a timeout (returns 0) from
an explicit `resume(task, 0)`. Both return integer 0. If distinction is needed,
use a non-zero sentinel value when resuming (e.g., `resume(task, 1)`).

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
the pending value of one already resumed. Returns 0. See
[tasks.md §6.2](../tasks.md).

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
  is suspended in

---

### 3.3 kill_task

**Signature:** `kill_task(task_id) → INT`

**Description:** Terminates a task and returns 0. Killing the current task ends
it at once, without running `finally` blocks. See [tasks.md §7.1](../tasks.md).

**Permissions:**
- Wizards can kill any task
- Any task can kill itself
- Otherwise the caller must be the programmer the task is checked against: the
  forking programmer for a fork not yet started, the programmer of the verb a
  suspended task is suspended in, the queue's programmer for a task waiting in
  a background queue, the connection's player for a task in read() or
  read_http(), or the programmer of the calling verb for a task waiting on
  exec() or a background thread

**Examples:**
```moo
kill_task(runaway_task);
```

**Errors:**
- E_INVARG: No such task
- E_PERM: Caller is neither a wizard nor the programmer the task is checked
  against

---

### 3.4 read

**Signature:** `read([conn [, non_blocking]]) → STR or INT`

**Description:** Reads one line of input from a connection (execute.cc
`bf_read`, tasks.cc `make_reading_task`).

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

**Description:** Reads and parses one HTTP message from a connection
(execute.cc `bf_read_http`), suspending the task until it is complete. The
connection should be in binary mode so that line endings reach the parser.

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

**Description:** Returns the ticks remaining in the current interpreter run
(execute.cc `bf_ticks_left` returns `ticks_remaining`).

**Note:** Every run has a tick budget. `run_interpreter` sets it from
`fg_ticks` for a new foreground task (a command, including a player's `;`
eval command, or a server task) and from `bg_ticks` for a forked task or a
resumption, with a floor of 100 (`setup_task_execution_limits`, execute.cc).
`eval()` code runs inside the calling task (verbs.cc `bf_eval` pushes an
activation with `setup_activ_for_eval` and returns a call pack), so it reports
and consumes the caller's budget; it never reports 0 for lack of a limit.

---

### 4.2 seconds_left

**Signature:** `seconds_left() → INT`

**Description:** Returns the whole seconds remaining before the current run's
**Description:** Returns the whole seconds remaining before the current run's
time limit, with any fraction dropped (execute.cc `bf_seconds_left`). It can be
0 while the run still has part of a second left.

**Note:** As with `ticks_left()`, every run has a limit, set from `fg_seconds`
or `bg_seconds` with a floor of 1 second (`setup_task_execution_limits`), and
`eval()` code shares the calling task's limit. Except on macOS and WSL 1 the limit
counts the server's CPU time, not elapsed time (see
[tasks.md §4.3](../tasks.md)).

---

### 4.3 yin (ToastStunt: yield if needed)

**Signature:** `yin([seconds [, min_ticks [, min_seconds]]]) → VALUE`

**Description:** Suspends the task only if it is low on ticks or seconds
(execute.cc `bf_yield_if_needed`). See [tasks.md §4.5](../tasks.md).

**Parameters:**
- `seconds` (NUMERIC, optional): How long to suspend if it yields (default 0)
- `min_ticks` (INT, optional): Yield when `ticks_left() < min_ticks` (default 2000)
- `min_seconds` (INT, optional): Yield when the seconds left are below
  `min_seconds` (default 2)

**Semantics:**
- Otherwise returns `0` at once without suspending.
- When it yields, the task resumes as a background task with fresh background
  limits, and `yin()` returns the value passed to `resume()` (0 by default).
- With any argument supplied, a negative `seconds`, a nonpositive threshold, or
  a threshold at or above `fg_ticks` / `fg_seconds` raises `E_INVARG`; omitted
  thresholds are then checked at their defaults.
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

**Description:** Controls whether certain builtins run in background threads for the current task activation.

**Parameters:**
- `mode` (INT or BOOL, optional; `TYPE_FLAG`, any other type raises `E_TYPE`): If omitted, returns the current mode. If provided, sets the mode to its truth value.

**Returns:**
- No arguments: current mode (INT)
- With argument: returns 0

**Notes:**
- Default mode is `DEFAULT_THREAD_MODE` (true in the reference build, `options.h`).
- This affects builtins implemented via the background thread system: `sort`, `all_members`, `connection_name_lookup`, `curl`, `sqlite_query`, `sqlite_execute`, and `argon2` and `argon2_verify` when compiled with `THREAD_ARGON2` (off by default).

**Activation scope:** The mode belongs to the running activation, not the task
(`get_thread_mode`/`set_thread_mode` read and write `RUN_ACTIV.threaded`,
execute.cc). A new activation starts with `DEFAULT_THREAD_MODE`: a verb
call and a `pass()` target (`call_verb2`, execute.cc),
`eval()` code (`setup_activ_for_eval`), and a forked task (tasks.cc
`enqueue_forked_task2`). The exception is a protected builtin's
`#0:bf_<name>` wrapper, which starts with the mode of the verb that called the
builtin (functions.cc `call_bi_func`). Consequently:
- A callee's change never reaches its caller, on normal return in either
  direction and on error unwind.
- A verb called, or a `pass()` target reached, from an activation with the mode
  off starts with it on; so do `eval()` code and a forked child.
- An activation keeps its own mode across `suspend()` and resumption.

**Threaded calls** (background.cc `background_thread`): with the calling
activation's mode on, every such call suspends the task, even one with no work
to do (`sort({})`); other tasks run meanwhile. The task resumes as a background
task (`resume_from_previous_vm`, execute.cc), so `ticks_left()` and
`seconds_left()` restart at the background limits after the call. An error
value produced by the work is raised at the call site on resumption. Before
suspending, the call is refused with `E_QUOTA` when
`$server_options.max_background_threads` calls (default 20) are already in
progress or the queued-task limit of the programmer of the task's root
activation is reached. The work itself runs on a pool of 2 threads
(`TOTAL_BACKGROUND_THREADS`), so further calls wait their turn.
With the mode off the work runs inline: the task does not suspend, its budget
is not reset, and an error value from the work is returned as the call's value
rather than raised (for example `sort({1, "a"})` returns `E_TYPE`). Argument
type and count errors are raised in either mode, before any work starts.

---

### 4.5 threads (ToastStunt)

**Signature:** `threads() → LIST`

**Description:** Returns a list of the integer handles of background thread
calls in progress, including those waiting for a pool thread and those whose
task has been killed (background.cc `bf_threads`).

**Notes:**
- Order is unspecified.
- Handles count up from 1 and start again at 1 when none is in progress.
- Wizard only.

**Errors:**
- E_PERM: Not a wizard

---

### 4.6 thread_pool (ToastStunt)

**Signature:** `thread_pool(function, pool [, value]) → INT`

**Description:** Controls background thread pools (background.cc
`bf_thread_pool`).

**Parameters:**
- `function` (STR): Only `"INIT"` is accepted.
- `pool` (STR): Only `"MAIN"` is accepted.
- `value` (INT, optional): Thread count for `"INIT"`. If omitted, uses 0.

Both names are case-sensitive.

**Semantics:**
- The existing pool is destroyed.
- `value > 0` creates a new pool with that many threads.
- `value` 0 leaves no pool. The next threaded builtin called with the thread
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

**Description:** Demonstration builtin that sleeps in a background thread and returns a string.

**Notes:**
- Only available when compiled with `BACKGROUND_TEST`, which is off by default.
- Defaults: `message` is "Hello, world.", `seconds` is 5.
- Uses the background thread system and suspends when the thread mode is on.

---

## 5. Task-Local Storage

### 5.1 set_task_local

**Signature:** `set_task_local(value) → INT`

**Description:** Stores a single value of any type in task-local storage and
returns 0.

**Permissions:** Wizard only, otherwise `E_PERM`.

**Note:** Task-local storage holds ONE value per task. Each call to
`set_task_local()` replaces the previous value.

**Examples:**
```moo
set_task_local({#123, "request-456", time()});  // Store tuple
```

---

### 5.2 task_local

**Signature:** `task_local() → VALUE`

**Description:** Retrieves the value from task-local storage.

**Permissions:** Wizard only, otherwise `E_PERM`.

**Returns:** The value previously stored with `set_task_local()`, or an empty
map if none. See [tasks.md §9.3](../tasks.md) for how long it lasts.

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
expressions, or propagates to the caller (execute.cc `bf_raise`).

**Parameters:**
- `code` (ANY): Usually an error constant (E_TYPE, E_PERM, E_INVARG, etc.), but
  any value is accepted. A handler catches it if its code list contains an
  equal value, or is `ANY`
- `message` (STR, optional): Error message. Default: the standard text of an
  error code (`"Invalid argument"` for E_INVARG), or the `tostr()` text of
  another value
- `value` (ANY, optional): Additional error data to include (default 0)

**Behavior:**
- The three values are elements 1 to 3 of the variable in `except e (...)`
- If not caught by any handler, the task aborts
- In a verb without the `d` flag nothing is raised: the call returns `code`

**Examples:**
```moo
raise(E_INVARG);                        // Simple raise with code only
raise(E_INVARG, "Invalid user object"); // With custom message
raise(E_PERM, "Access denied", #123);   // With message and value
raise("my-error");                      // Caught by except ("my-error") or ANY
```

**Common Patterns:**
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
- If called from a finally block, the new error replaces any pending error from the try block
- Errors raised in catch expression default values propagate normally

---

## 10. Error Handling

| Error | Condition |
|-------|-----------|
| E_TYPE | Argument of the wrong type |
| E_ARGS | Wrong argument count |
| E_INVARG | No such task, or an argument out of range |
| E_PERM | Permission denied |
| E_QUOTA | Queued-task limit or background-thread limit reached |
| E_INTRPT | Raised in a task that was waiting in `read()`, `read_http()`, `exec()` or a background thread when the database was saved, after a restart from that checkpoint |
