# MOO Task Model Specification

## Overview

Tasks run one at a time, under tick and time limits. A task can be suspended,
resumed and killed.

---

## 1. Task Types

### 1.1 Foreground Tasks

A task started by a line of player input, or by the server calling a verb on
its own, runs in the foreground until it first suspends:
- Tick limit 60,000 by default
- Time limit 5 seconds by default

### 1.2 Background Tasks

A forked task, and any task that has been resumed after a suspension, runs in
the background:
- Tick limit 30,000 by default
- Time limit 3 seconds by default

`$server_options.fg_ticks`, `.bg_ticks`, `.fg_seconds`, and `.bg_seconds`
replace these defaults. They are read each time a run starts or resumes, so a
change needs no `load_server_options()`. A value that is not an INT is ignored.
Ticks below 100 act as 100 and seconds below 1 act as 1.

---

## 2. Task Lifecycle

### 2.1 States

A forked task waits until its start time. A suspended task waits until it is
resumed (§6). A task that has returned or was aborted is gone:
`queued_tasks()` does not list it, and `kill_task()`, `resume()` and
`task_stack()` raise `E_INVARG` for its ID.

### 2.2 Lifecycle Diagram

```
player input or server initiative
                |
                v
      run with foreground limits
          |            |
       return/abort    suspend/read/host wait
                       |
                       v
                 suspended task
                       |
                       v
              resume with background limits

fork statement -> waiting forked task -> run with background limits
```

---

## 3. Task Creation

### 3.1 Foreground Task

Each line of input from a connection is handled by a task of its own. The
server also starts tasks itself (§10.3). Input lines are handled by kind:

- **Out-of-band:** a line starting with `#$#` runs
  `do_out_of_band_command` on the connection's listener object, before or
  after login. It never goes to a task waiting in `read()`. A line starting
  with `#$"` has that prefix removed and is treated as ordinary input. With
  the `disable-oob` connection option set, lines with either prefix are
  ordinary input and keep the prefix.
- **Ordinary input** goes to the task waiting in `read()` or `read_http()` on
  that connection, if there is one. Otherwise a connection that has not logged
  in runs the login path ([login.md](login.md)) and a logged-in one runs the
  command path below.

A line equal to the connection's flush command (default `.flush`,
`$server_options.default_flush_command`) is not queued: it discards the
connection's queued input.

Command path:

1. While the connection is in `.program` mode, the line is verb code, and `.`
   ends it.
2. Intrinsic commands (`.program`, for programmers only, `PREFIX`,
   `OUTPUTPREFIX`, `SUFFIX` and `OUTPUTSUFFIX`), where the
   `intrinsic-commands` option enables them, are handled without calling
   `do_command`.
3. `do_command` runs on the listener object. A true return value, a suspension,
   an error or an abort ends the command.
4. Otherwise the line is matched against verbs on the player, the player's
   location, the direct object and the indirect object, in that order.
5. With no match, `huh` is called on the player's location, or on the player
   when `$server_options.player_huh` is a nonzero INT. With no `huh` the player is sent
   `I couldn't understand that.`

`do_command` and the verb or `huh` that follows it share one task ID and one
task-local value. The connection's output prefix is sent before step 3 and its
suffix after the first run of the command ends or suspends.

### 3.2 Fork Statement

```moo
fork (delay)
  // Background task body
endfork

fork task_id (delay)
  // task_id receives new task ID
endfork
```

**Semantics:**
1. A delay that is neither INT nor FLOAT raises `E_TYPE`, and a negative one
   raises `E_INVARG`.
2. Next, at the running programmer's queued-task limit (§5.3), the statement
   raises `E_QUOTA`.
3. The new task gets an ID, and a named fork assigns it to the fork variable.
4. The child gets a copy of the parent's variables, including the fork
   variable. Later assignments in one task do not change the variables of the
   other. An anonymous object or WAIF held in a variable is the same one in
   both tasks.
5. The parent goes on after `endfork`, and the child runs at its start time.

When step 1 or 2 fails, no task is created and the fork variable keeps its old
value. In a verb without the `d` flag the error is not raised either: the
parent continues after `endfork`.

The child runs the fork body as the same verb activation (`this`, `player`,
`verb`, programmer, `d` flag), with an empty call stack, an empty task-local
map and the default thread mode.

**Delay of 0:** A `fork (0)` child waits until the parent's current run has
ended. It therefore sees every write the parent made after the `fork` statement
in that run, even when the forking verb's programmer differs from the connected
player (`fork/fork_timing.yaml::fork_zero_delay_child_observes_rest_of_forking_slice`).
It is not necessarily the next task to run (§11.1).

**Start time:** The delay is added to the current time, and very long delays are
honoured: a `fork (10000000000)` or `fork (1.0e10)` task is reported by
`queued_tasks()` with a start time at least `time() + 9999999990`
(`fork/fork_timing.yaml::fork_ten_billion_second_*`). A delay that takes the
start time beyond the signed 64-bit range (about 9.2e18 seconds) gives a start
time in the past, so the child is due at once.

### 3.3 Task ID

Every task has a nonzero integer ID:

```moo
id = task_id();  // Get current task's ID
```

IDs are random numbers from 1 to 2147483647, not an increasing sequence. A new
ID is not checked against the tasks that exist, so two tasks can have the same
one. A task keeps its ID across suspension and a checkpoint restart.

`kill_task()`, `resume()` and `task_stack()` use only the low 32 bits of their
ID argument: `kill_task(id + 4294967296)` kills task `id`.

---

## 4. Tick System

### 4.1 Running Out

A task that uses up its ticks or its seconds is aborted (§7.2).

### 4.2 Tick Costs

Ticks are charged for operations as they run:

| Operation | Ticks |
|-----------|-------|
| Assigning to a variable | 1 |
| Testing the condition of an `if`, `elseif` or `while` | 1 |
| `for` loop | 1 for each element, and 1 to end the loop |
| `break`, `continue` | 1 |
| Entering a `try` statement or a catch expression | 1 |
| Storing the caught error in a named `except` variable | 1 |
| `fork` | 1 |
| Reading or assigning a property | 1 |
| Calling a verb or a builtin | 1 |
| Reading an element or a range | 1 |
| Assigning to an element, such as `l[1][1] = 5` | 1 for each index, and 1 for the variable or property |
| Assigning to a range | 1 |
| Making a list with at least one element, including an argument list | 1, whatever its length |
| Scattering assignment | 1, and 1 for each default value used |
| Arithmetic, comparison, `in`, `&&`, <code>&#124;&#124;</code>, `!`, bitwise and conditional operators | 1 each |
| Literals, reading a variable, `{}`, making a map, `else`, `return` | 0 |

A loop built only from `try` statements that store the error in a named
variable still ends with a ticks abort (`vm/named_except_tick_budget.yaml`).

The tick that takes the remaining count to zero aborts the task before its
operation runs, so a limit of N allows N - 1 charged operations.

### 4.3 Seconds Limit

The seconds limit counts the CPU time the server process uses in user mode, not
time spent waiting. Builds on macOS, and on Linux systems whose system name
contains `Microsoft`, count elapsed time instead.

### 4.4 Oversized Results

When a string, list or map result would exceed the configured maximum size, the
task is aborted as out of seconds (§7.2). With
`$server_options.max_concat_catchable` true, `E_QUOTA` is raised instead. A
change to that option takes effect at `load_server_options()`.

### 4.5 Yielding

`yin()` suspends the task only when it is low on ticks or seconds; see
[builtins/tasks.md](builtins/tasks.md) §4.3.

---

## 5. Task Suspension

### 5.1 Explicit Suspension

`suspend()` is described in [builtins/tasks.md](builtins/tasks.md) §3.1.

- A suspended task keeps its call stack, variables, task ID and task-local
  value.
- The wake time is computed like a fork's start time, so
  `suspend(10000000000)` is scheduled at least `time() + 9999999990`
  (`fork/fork_timing.yaml::suspend_ten_billion_seconds_*`).
- `suspend(0)` puts the task behind every task already due, so a task that
  forks a zero-delay child and then calls `suspend(0)` resumes only after the
  child's run: it observes the child's writes, and a child that ran to its own
  `suspend()` is listed by `queued_tasks()`
  (`fork/fork_timing.yaml::suspend_zero_read_only_parent_observes_ready_child`,
  `::suspend_zero_queued_tasks_lists_child_suspended_first`).

### 5.2 I/O Suspension

These builtins also suspend the task:

- `read()` and `read_http()` while waiting for input;
- `exec()` while waiting for a child process;
- threaded builtins (`sort`, `all_members`, `curl`, `connection_name_lookup`,
  `sqlite_query`, `sqlite_execute`, and others in some builds) when the calling
  activation's thread mode is on; see [builtins/tasks.md](builtins/tasks.md)
  §4.4.

The task resumes with background limits. `open_network_connection()` does not
suspend: it blocks the server while it connects.

### 5.3 Suspension Limits

A programmer's queued-task limit is:

- the programmer object's `queued_task_limit` property, if it is an INT of at
  least 0;
- otherwise `$server_options.queued_task_limit`, default `-1`.

A negative limit means no limit, and 0 refuses every new queued task. Wizards
are not exempt.

The count is the programmer's queued background tasks: forks and suspended
tasks, waiting or due. Tasks waiting in `read()`, `read_http()`, `exec()` or a
background thread are not counted. There is no server-wide total:
`$server_options.queued_task_limit` is the default for each programmer.

`fork` checks the running programmer; `suspend()` and `yin()` check the
programmer of the verb that calls them; a threaded builtin checks the
programmer of the task's root activation. Each raises `E_QUOTA` at the limit.
`resume()`, `read()`, `read_http()` and `exec()` do not check it.

---

## 6. Task Resumption

### 6.1 Automatic Resume

A suspended task resumes when:
- The time given to `suspend()` or `yin()` has passed
- The child process or background thread it waits for finishes
- Input it waits for is received, or its connection closes

### 6.2 Manual Resume

`resume()` ([builtins/tasks.md](builtins/tasks.md) §3.2) reaches two kinds of
task:
- A task waiting in `suspend()`, which it makes runnable at once. A resumer
  that then calls `suspend(0)` resumes only after the target's next run
  (`fork/fork_timing.yaml::suspend_zero_after_resume_observes_resumed_slice`).
  A task still counts as waiting until it runs again: one in `suspend(0)`, or
  one whose timed suspension expired while another task was running, can be
  resumed and receives the value (`fork/fork_timing.yaml::resume_reaches_task_*`).
- A task already resumed that has not run yet. The new value replaces the old
  one, and the task keeps its place in the queue.

---

## 7. Task Killing

### 7.1 Kill Task

`kill_task()` ([builtins/tasks.md](builtins/tasks.md) §3.3) may be called by a
wizard, by the task itself, or by one programmer that depends on where the task
is:
- a forked task that has not yet started: the programmer that executed the
  `fork`;
- a task waiting in `suspend()`: the programmer of the verb it is suspended in,
  which need not be the programmer that started it;
- a task resumed or forked and about to run: the same programmer as before it
  was due;
- a task blocked in `read()` or `read_http()`: the player of the connection
  it reads from, not the programmer of the verb that called it;
- a task waiting on `exec()` or a background thread: the programmer of the verb
  that made the call.

Killing a task that waits on a background thread does not stop the thread's
work: its handle stays in `threads()` until the work ends.

### 7.2 Aborts

| Abort | Cause | Effect |
|-------|-------|--------|
| Ticks | Tick limit reached | `#0:handle_task_timeout` with `"ticks"` (§12.1) |
| Seconds | Time limit reached | `#0:handle_task_timeout` with `"seconds"` (§12.1) |
| Kill | `kill_task()` | No handler is called and nothing is printed |

An abort cannot be caught: no `except`, catch expression or `finally` block of
the task runs.

---

## 8. Task Inspection

`task_id()`, `task_perms()`, `caller_perms()`, `callers()`, `task_stack()`,
`queued_tasks()` and `queue_info()` are described in
[builtins/tasks.md](builtins/tasks.md) §1 and §2.

---

## 9. Task-Local Storage

`set_task_local()` and `task_local()` are described in
[builtins/tasks.md](builtins/tasks.md) §5.

- A new foreground task and a forked child each start with an empty map; a
  child does not inherit its parent's value.
- The value survives suspension, resumption and a checkpoint restart.

---

## 10. Task Context

### 10.1 Context Variables

Available in every verb:

| Variable | Description |
|----------|-------------|
| `this` | Object the verb was called on |
| `player` | Player who initiated the task |
| `caller` | `this` of the calling verb, `#-1` in a server call, the player in a command |
| `verb` | Name the verb was called by |
| `args` | Argument list |
| `argstr`, `dobj`, `dobjstr`, `prepstr`, `iobj`, `iobjstr` | Parsed command values, inherited by called verbs |

### 10.2 Permission Context

`set_task_perms()` is described in [builtins/tasks.md](builtins/tasks.md) §1.4.

A verb call or `pass()` refused with `E_MAXREC` at the activation-depth limit
leaves the calling activation unchanged. A programmer-owned verb that catches
that `E_MAXREC` from calling a wizard-owned verb keeps its own `task_perms()`,
`caller_perms()`, thread mode, and lack of wizard authority
(`vm/max_recursion_caller_context.yaml`).

### 10.3 Server-Initiated and Nested Callback Context

The server calls these verbs in a new task, with a fresh task ID and an empty
task-local map: `#0:server_started`, `checkpoint_started`,
`checkpoint_finished`, `do_start_script`, `handle_signal`, the listener input
and connection hooks, and deferred `recycle`. When no callable verb is found
(absent, or present without the `x` flag) the server goes on as if the verb had
returned `0`.

`handle_uncaught_error`, `handle_task_timeout` and `handle_lagging_task` run
when the failing or lagging run ends, as part of the same task: `task_id()` and
`task_local()` are those of that run, and `player` is the player of its root
activation.

In the root activation of every one of these calls:
- the programmer is the verb's owner;
- `caller` is `#-1`, so `caller_perms()` is `#-1` and `callers()` is `{}`;
- `dobj` and `iobj` are `#-1`; `dobjstr`, `iobjstr` and `prepstr` are `""`;
  `verb` is the name in the table below;
- the task runs with foreground limits and default thread mode.

The other variables are:

| Callback | `this` | `player` | `args` | `argstr` |
|---|---|---|---|---|
| `server_started` | `#0` | `#-1` | `{}` | `""` |
| `do_start_script` | `#0` | `#-1` | the script's lines | `""` |
| `checkpoint_started` | `#0` | `#-1` | `{}` | `""` |
| `checkpoint_finished` | `#0` | `#-1` | `{1}` on success, `{0}` on failure | `""` |
| `handle_uncaught_error` | `#0` | originating player | `{code, message, value, stack, traceback}` | `""` |
| `handle_task_timeout` | `#0` | originating player | `{"ticks" or "seconds", stack, traceback}` | `""` |
| `handle_lagging_task` | `#0` | originating player | `{stack or partial frame, elapsed FLOAT}` | `""` |
| `do_login_command`, `do_blank_command` | listener object | the connection (negative ID) | input words | the whole input line |
| `do_command` | listener object | the user | input words | the whole input line |
| `do_out_of_band_command` | listener object | the connection (negative ID) before login, else the user | input words | the whole input line |
| `user_connected`, `user_created`, `user_reconnected`, `user_disconnected`, `user_client_disconnected` | listener object | affected user, or connection ID before login | `{that player}` | `""` |
| deferred `recycle` of an anonymous object, WAIF `:recycle` | the object | `#-1` | `{}` | `""` |

Sources: `server/server_started_callback_context.yaml`,
`server/startup_script_callback_context.yaml`,
`server/checkpoint_callback_context.yaml`,
`server/checkpoint_failure_callback_context.yaml`,
`server/checkpoint_io_failure_callback_context.yaml`,
`server/error_callback_context.yaml`, `server/error_handler_outcomes.yaml`,
`server/lag_callback_context.yaml`, `server/input_callback_context.yaml`,
`server/connection_callback_context.yaml`,
`server/deferred_callback_context.yaml`.

- `do_start_script` receives a `--start-line` argument as a one-element list
  and a `--start-script` file as one element per line (blank lines kept); a
  repeated option keeps only its last value, so there are at most two calls. The
  file goes first if a `--start-script` comes before any `--start-line`,
  otherwise the line does. Every call precedes `server_started`. With no
  callable `do_start_script` the argument is not executed as code.
- `server_started` runs once per boot whatever it returns, raises, or
  suspends. `checkpoint_started` and `checkpoint_finished` outcomes do not stop
  the checkpoint. After a failed open, write or publication,
  `checkpoint_finished` gets `{0}`, and a later checkpoint succeeds with `{1}`.
- `handle_uncaught_error` runs after the failing task's `finally` blocks have
  run, for foreground, forked and resumed failures; a caught error, and a
  `kill_task()`, invoke neither it nor `handle_task_timeout`. Its stack frames
  are `{this, verb, programmer, verb_loc, player, line}`. A true return or a
  suspension suppresses the traceback; a false return, or an absent or
  non-executable handler, prints the original traceback to the player; a
  handler that raises prints its own traceback and then the original one.
- `handle_lagging_task` fires only when `$server_options.task_lag_threshold`
  (a FLOAT, default 5.0; a value of another type reads as the default) is
  at least `0.1` and a run's elapsed wall time reaches it. For a run that
  completed, its first argument is a six-element frame `{#-1, verb names, #-1,
  verb location, #-1, #-1}`; for one that aborted or suspended it is the stack
  list.
- A true `$server_options.include_rt_vars`, once `load_server_options()` has
  been called, adds each frame's variable map as a last element to the stacks
  passed to `handle_uncaught_error`, `handle_task_timeout` and, for a run that
  aborted or suspended, `handle_lagging_task`.
- A listener's `do_command` that returns false lets native command parsing run;
  a true return, an error, or a suspension (even one that later returns false)
  stops it. Native dispatch, and `huh` when no verb matches (on the player or
  its location, per `$server_options.player_huh`, with no fallback to the
  other), get `verb` = the typed command word, `caller` = `player` = the user,
  the parsed `args`, `argstr`, `dobj`, `dobjstr`, `prepstr`, `iobj` and
  `iobjstr`, and still `caller_perms()` `#-1` and `callers()` `{}`.
- `user_created` is chosen only when the logged-in object's number is above the
  highest object number before login; a recreated object below it gets
  `user_connected`.
- A deferred anonymous or WAIF recycle hook runs once, after the last
  reference is dropped, and its `verb` is `"recycle"` or `":recycle"` (the WAIF
  colon is kept on this path).

A callback a builtin makes inside the running task (`:initialize`, `:accept`,
`:exitfunc`, `:enterfunc`, `:recycle` from `recycle()`, WAIF `:_index` and
`:_set_index`, `#0:bf_*` protected-builtin wrappers) is a nested verb call:
- its programmer is the callback verb's owner, and `caller_perms()` is the
  calling verb's programmer;
- `caller` is the calling activation's `this`;
- `argstr`, `dobj`, `dobjstr`, `prepstr`, `iobj` and `iobjstr` are copied from
  the calling activation's variables, including values the caller assigned;
- `player` is copied from the caller's `player` variable when the caller's
  programmer is a wizard and that variable holds an object, and is otherwise
  the calling activation's player;
- for WAIF `:_index`/`:_set_index` the `verb` variable drops the leading `:`
  (`"_index"`), while `callers()` shows `":_index"`;
- these fields are unchanged after the callback suspends and resumes.

For a callback made from inside `create()`, `recreate()`, `move()` or
`recycle()`, `callers()[1]` is a builtin frame `{#-1, builtin name, #-1, #-1,
player}` and `callers()[2]` is the calling verb's frame. A `#0:bf_*` wrapper
and the WAIF index hooks see the calling verb's frame directly as
`callers()[1]`.

- `:initialize` gets `create()`'s initializer list (`{}` from `recreate()`); an
  absent or non-executable `:initialize` is skipped; an error it raises
  propagates out of `create()`.
- `:accept`, `:exitfunc` and `:enterfunc` run in that order and get
  `{moved object}`; `:exitfunc` and `:enterfunc` see the object already in its
  new location. `recycle()` of a located object or of a container calls
  `:exitfunc` after the contents have moved to `#-1`.
- An explicit `recycle()` calls `:recycle` once; it is not called again when
  the value is later dropped.
- A protected `#0:bf_<name>` wrapper receives the raw argument list before
  native argument-count and type checks.
- A WAIF `:_set_index` hook's return value replaces the WAIF in the variable,
  while the assignment expression's value is the assigned value. A missing,
  non-executable, or non-wizard-owned hook raises `E_TYPE`, and an invalid
  class `E_INVIND`, without calling it.

Sources: `builtins/builtin_callback_context.yaml`,
`builtins/move_callback_context.yaml`,
`builtins/recycle_exit_callback_context.yaml`,
`builtins/protected_callback_context.yaml`,
`builtins/waif_index_callback_context.yaml`, `builtins/waif_index_dispatch.yaml`.

For a requested checkpoint, `checkpoint_started` runs after the
`dump_database()` caller's run has finished
(`server/dump_database_hook_order.yaml`).

---

## 11. Scheduling

### 11.1 Task Queue

Forked and suspended tasks become due in order of start time; tasks with equal
start times become due in the order they were queued. Due tasks wait in a queue
for their programmer, first in, first out. A logged-in player's input uses the
queue of the same object, and an unlogged connection's input a queue of its own.

The next task comes from the queue with the lowest accumulated usage. After
each task, `time()` at its end minus `time()` at its start is added to its
queue's usage, and the queue goes behind the others of equal usage, so queues
whose tasks are short take turns. A queue that becomes active again starts at the usage of the lowest
active queue (0 if none).

Within the chosen queue, input is taken before background work. With the
`hold-input` option set and no task reading, only out-of-band input is taken.

### 11.2 Execution Model

A task runs until it returns, suspends, or aborts; no other task runs
meanwhile. When a connection's queued
input exceeds 65536 bytes the server stops reading from it until less than half
of that is queued.

### 11.3 Tasks Across a Checkpoint Restart

A checkpoint saves every queued fork and every suspended task. After loading such
a checkpoint, each task is still queued with its task ID and variables, and runs
its remaining code when due. Start times are saved rounded to the nearest second,
so a task due 8.3 seconds after a whole second runs at 8.0 seconds and one due at
8.7 seconds runs at 9.0.

A task waiting in `read()`, `read_http()`, `exec()` or a background thread is
saved too, except that a task in `read()` or `read_http()` on a connection whose
queue has unprocessed input or due background tasks is not saved. After the
restart it is due at once and the call it was waiting in raises `E_INTRPT`
(`audit/task_scheduling_toast_oracle.yaml::audit_blocked_read_resumes_with_interrupted_after_restart`,
`::audit_waiting_exec_resumes_with_interrupted_after_restart`). A restored fork
always runs with debug on, whatever the `d` flag of its verb
(`server/fork_debug_flag.yaml`).

- A fork with an empty body (`fork t (3600) endfork`) stays queued across two
  successive checkpoint restarts, and does not stop the second checkpoint from
  being written (`server/empty_fork_checkpoint_restart.yaml`).
- A fork body ending in a compound statement (`if`, `while`, `try ... finally`,
  a nested `fork`) runs its whole body after restart
  (`server/fork_trailing_block_checkpoint_restart.yaml`).
- In a named fork, the child's copy of the fork variable holds the child's own
  task ID, not the parent's binding before the fork, and that value survives a
  restart (`server/fork_variable_checkpoint_restart.yaml`).
- A fork body that is a `try` with computed except codes (`except (E_PERM,
  @codes)`) restores, and the codes still catch
  (`server/fork_try_computed_codes_checkpoint_restart.yaml`).
- `eval()` source with lines beginning with `.` restores both as a suspended
  eval frame and as a queued fork body
  (`server/dot_source_line_checkpoint_restart.yaml`).
- A task suspended inside guarded code whose handler codes were computed
  before the suspension (`` `{suspend(4), 1 / 0} ! c, E_RANGE => 5' `` and
  `try ... except e (c, E_PERM)`) keeps the evaluated codes, which catch after
  restart (`server/suspended_computed_codes_checkpoint_restart.yaml`).
- A task suspended indefinitely inside a catch expression's handler, nested
  under pending operands, resumes after restart at the catch's entry depth:
  `` {1 + `1/0 ! ANY => 5 + suspend()', {`1/0 ! E_DIV => "d"'}} `` resumed with 10
  yields `{16, {"d"}}` (`server/catch_handler_suspend_checkpoint_restart.yaml`).
- A task suspended with no timeout is still queued and unresumed after restart
  (`server/restart_task_semantics.yaml::indefinitely_suspended_task_across_checkpoint_restart`).
- A restored fork that is already overdue at load runs only after
  `#0:server_started` returns
  (`server/restart_task_semantics.yaml::restored_overdue_fork_runs_after_server_started_returns`).

---

## 12. Error Handling in Tasks

### 12.1 Unhandled Errors

When no handler in the task catches an error, the task ends after running its
`finally` blocks, and `#0:handle_uncaught_error` is called or the traceback is
sent to the player (§10.3).

A run stopped by the tick or seconds limit calls `#0:handle_task_timeout` in the
same way, without running `finally` blocks. Neither handler is called for an
error or timeout inside a handler itself; its traceback goes straight to the
player.

When the run also reaches the lag threshold (§10.3), `#0:handle_lagging_task`
runs first. If that verb is callable and does not itself end in an uncaught
error or timeout, the original run's handler is not called and its traceback is
not sent. If it does, the handler for its own kind of failure is called with the
original run's arguments: when a run raises `E_PERM` and the lag handler then runs
out of ticks, `#0:handle_task_timeout` is called with `E_PERM` as its first
argument.

### 12.2 Error in Fork

An error in a forked task does not affect the task that forked it. It uses the
same handlers and traceback as an error in any other task.
