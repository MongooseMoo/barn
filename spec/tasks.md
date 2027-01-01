# MOO Task Model Specification

## Overview

MOO runs tasks cooperatively, one at a time, under tick and time limits. Tasks are units of execution that can be suspended, resumed, and killed.

## Authority

When in doubt, match Toast behavior. In the ToastStunt source, `src/server.cc`
drives the server loop; `src/tasks.cc` owns runnable-task selection, task-ID
allocation, task queues, persisted tasks, and task builtins; `src/execute.cc`
runs the interpreter, applies the limits and holds the other task builtins;
`src/background.cc` runs threaded builtins; and `src/include/options.h` defines
the compiled defaults.

---

## 1. Task Types

### 1.1 Foreground Tasks

Created by player input or by the server's initiative, provided the task has
never suspended:
- Higher tick limit (compiled default 60,000)
- Higher time limit (compiled default 5 seconds)

### 1.2 Background Tasks

Created by `fork` statements, or produced when any task resumes after
suspension:
- Lower tick limit (compiled default 30,000)
- Lower time limit (compiled default 3 seconds)

`$server_options.fg_ticks`, `.bg_ticks`, `.fg_seconds`, and `.bg_seconds`
override the compiled defaults. They are read each time a run starts or
resumes (`run_interpreter`, execute.cc), so a change needs no
`load_server_options()`. A value that is not an INT is ignored and the default
applies. Ticks below 100 act as 100 and seconds below 1 act as 1
(`setup_task_execution_limits`).

---

## 2. Task Lifecycle

### 2.1 States

Toast does not expose a general task-state enum. It has input tasks on
per-connection queues, the currently executing task, a `waiting_tasks` queue
for forked programs and timed or indefinite suspensions, per-programmer queues
of due background tasks, VMs blocked in `read()` or `read_http()`, and
registered external task queues for `exec()` and background threads. A new
server task runs with foreground limits. A fork waits until its start time. A
suspended VM waits for its wake condition and, when resumed, runs with
background limits. A task that returns or aborts is removed rather than
retained in a completed or aborted queue state.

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
              waiting suspended VM
                       |
                       v
              resume with background limits

fork statement -> waiting forked program -> run with background limits
```

---

## 3. Task Creation

### 3.1 Foreground Task

Created when a line of input is processed or the server calls a verb on its
own initiative. Each input line of a connection becomes one input task
(`run_ready_tasks`, tasks.cc), handled by kind:

- **Out-of-band:** a line starting with `#$#` runs
  `do_out_of_band_command` on the connection's listener object, before or
  after login. It never goes to a task waiting in `read()`. A line starting
  with `#$"` has that prefix removed and is treated as ordinary input. With
  the `disable-oob` connection option set, both prefixes are ordinary input.
- **Ordinary input** goes to the task waiting in `read()` or `read_http()` on
  that connection, if there is one. Otherwise a connection that has not logged
  in runs the login path ([login.md](login.md)) and a logged-in one runs the
  command path below.

A line equal to the connection's flush command (default `.flush`,
`$server_options.default_flush_command`) is not queued: it discards the
connection's queued input.

Command path (`do_command_task`):

1. While the connection is in `.program` mode, the line is verb code, and `.`
   ends it.
2. Intrinsic commands (`.program`, for programmers only, `PREFIX`,
   `OUTPUTPREFIX`, `SUFFIX` and `OUTPUTSUFFIX`), where the
   `intrinsic-commands` option enables them, run without a task.
3. `do_command` runs on the listener object. A true return value, a suspension
   or an abort ends the command.
4. Otherwise the line is matched against verbs on the player, the player's
   location, the direct object and the indirect object, in that order.
5. With no match, `huh` is called on the player's location, or on the player
   when `$server_options.player_huh` is true. With no `huh` the player is sent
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

**Semantics** (`OP_FORK`, execute.cc; `enqueue_forked_task2`, tasks.cc):
1. Check the delay: a value that is neither INT nor FLOAT raises `E_TYPE`, and
   a negative one raises `E_INVARG`.
2. Check the running programmer's queued-task limit (§5.3); at the limit the
   statement raises `E_QUOTA`.
3. Allocate a nonzero task ID.
4. For a named fork, bind that ID in the parent's runtime environment.
5. Copy the resulting runtime environment for the child.
6. Queue the child for its calculated start time.
7. Continue the parent without running the child at the fork opcode.

When step 1 or 2 fails, no task is created and the fork variable keeps its old
value. In a verb without the `d` flag the error is not raised either: the
parent continues after `endfork`.

The child runs the fork body as the same verb activation (`this`, `player`,
`verb`, programmer, `d` flag), with an empty call stack, an empty task-local
map and the default thread mode.

**Environment copy:** In Toast, `copy_rt_env()` applies `var_ref()` to every
runtime slot. Observable value updates in one task do not assign a different
value to the corresponding variable in the other task; values with reference
identity retain the identity defined by their type. Reference counts and
copy-on-write are implementation mechanisms, not an additional MOO contract.

**Delay of 0:** Even with `delay = 0`, the forked task is queued and runs on the
server loop after the current interpreter run returns control. The fork opcode
does not yield to the child, so the child cannot run before the parent continues
past that statement. This does not promise that the child is the very next task
selected. Because the child starts only after the forking slice has ended, it
observes every write the parent made after the `fork` statement in that slice,
even when the forking verb's programmer differs from the connected player
(`fork/fork_timing.yaml::fork_zero_delay_child_observes_rest_of_forking_slice`).

**Start time:** The delay, integer or float, is added to the current time as a
double (`double_to_start_tv`, tasks.cc), so very long delays are honoured: a
`fork (10000000000)` or `fork (1.0e10)` task is reported by `queued_tasks()`
with a start time at least `time() + 9999999990`
(`fork/fork_timing.yaml::fork_ten_billion_second_*`). A delay that takes the
start time beyond the signed 64-bit range (about 9.2e18 seconds) overflows to a
start time in the past, so the child is due at once.

**Task ID binding:** When using `fork task_id (delay)`, the task_id variable is
bound synchronously when the fork statement executes, before the parent continues.
The parent can use the ID immediately after the fork statement.

### 3.3 Task ID

Every running task has an opaque, nonzero integer ID:

```moo
id = task_id();  // Get current task's ID
```

Toast's `new_task_id()` (tasks.cc) draws a nonzero value from its PRNG
(`RANDOM`, `include/random.h`) into a C `int`, so IDs lie in 1..2147483647.
Task IDs are not a monotonic allocation sequence, and the allocator itself does
not scan existing tasks for collisions. A task keeps its ID across suspension
and a checkpoint restart.

`kill_task()`, `resume()` and `task_stack()` also read their ID argument into a
C `int`, so only its low 32 bits count: `kill_task(id + 4294967296)` kills task
`id`.

---

## 4. Tick System

### 4.1 Purpose

Prevent infinite loops and resource hogging:
- Selected opcodes consume ticks
- Task aborted when ticks exhausted
- Configurable limits

### 4.2 Tick Costs

Tick cost is an opcode property, not a general cost table for source-level
operations. In Toast, `COUNT_TICK(op)` charges one tick for every ordinary
opcode through `OP_G_PUT`; later ordinary opcodes do not charge at dispatch.
`COUNT_EOP_TICK(eop)` charges one tick for extended opcodes from `EOP_CATCH`
onward. Both are tested against the budget before the opcode runs (extended
opcodes since ToastStunt 2.8). Consequently, a singleton-list opcode costs one tick while empty-list
construction and list-tail/append opcodes do not; variable reads cost no tick,
assignments cost one, and the builtin-call opcode costs one. Storing a caught
error into a named except variable (`except f (ANY)`) is an ordinary `OP_PUT`,
so it charges and tests a tick like any assignment; a loop built only from that
store and extended opcodes still ends with a ticks abort
(`vm/named_except_tick_budget.yaml`). The complete
ordering is defined in `src/include/opcode.h` and enforced by `src/execute.cc`.

The tick that takes the remaining count to zero aborts the task before its
opcode runs, so a limit of N allows N - 1 charged opcodes.

### 4.3 Limits

| Context | Default Ticks | Default Seconds |
|---------|---------------|-----------------|
| Foreground | 60,000 | 5 |
| Background | 30,000 | 3 |

The seconds limit is set as a process timer (`set_virtual_timer`, timers.cc).
On ordinary systems it is `ITIMER_VIRTUAL`, which counts the server process's
user CPU time, not time spent waiting. Builds on macOS, and on Linux systems
whose system name contains `Microsoft` (WSL 1), use a real-time timer instead.

### 4.4 Checking Limits

```moo
ticks = ticks_left();    // Remaining ticks
secs = seconds_left();   // Whole remaining seconds, fraction dropped
```

`seconds_left()` can therefore return 0 during the last second of a run that
has not yet timed out.

Some builtins also abort the task as out of seconds (`ABORT_SECONDS`, §7.2)
when a string, list or map result would exceed the configured maximum size and
`$server_options.max_concat_catchable` (cached) is not true; with it true they raise
`E_QUOTA`.

### 4.5 Yielding

```moo
yin();
yin(seconds);
yin(seconds, min_ticks, min_seconds);
```

**Semantics:**
- Defaults are `seconds = 0`, `min_ticks = 2000`, and `min_seconds = 2`.
- Suspend for `seconds` when `ticks_left() < min_ticks` or
  `seconds_left() < min_seconds`; otherwise return `0` immediately.
- When at least one argument is given, a negative delay, a nonpositive
  threshold, a tick threshold at or above the foreground tick limit, or a
  seconds threshold at or above the foreground seconds limit raises `E_INVARG`.
  Omitted thresholds are checked at their default values too: with
  `$server_options.fg_ticks` set to 1000, `yin(0)` raises `E_INVARG` and
  `yin()` does not.
- When it does suspend, it is subject to the queued-task limit (§5.3) and
  raises `E_QUOTA` at the limit.
- Resumption uses fresh background tick and seconds limits.

---

## 5. Task Suspension

### 5.1 Explicit Suspension

```moo
suspend();           // Suspend indefinitely
suspend(seconds);    // Suspend for duration
```

**Semantics:**
- Toast captures the explicit VM, including activation stack, runtime
  environments, program counters, task ID, and task-local value.
- With no argument, the task waits indefinitely. With a nonnegative numeric
  argument, it is queued for that many seconds in the future; a negative delay
  raises `E_INVARG`.
- A timed suspension becomes runnable when its wake time arrives. `resume()`
  can make a suspended task runnable earlier.
- `suspend()` returns `0` when the time expires and the value given to
  `resume()` otherwise. If that value is an error (ERR), it is raised at the
  suspension point instead of returned (`resume_from_previous_vm`, execute.cc;
  `audit/divergence_parenting_task_lifecycle.yaml::resume_error_value_raises_inside_suspended_task`).
- At the queued-task limit (§5.3) it raises `E_QUOTA` and does not suspend.
- The wake time is computed like a fork's start time (`double_to_start_tv`), so
  `suspend(10000000000)` is scheduled at least `time() + 9999999990`
  (`fork/fork_timing.yaml::suspend_ten_billion_seconds_*`).
- `suspend(0)` queues the task in `waiting_tasks` behind every entry already due,
  so a task that forks a zero-delay child and then calls `suspend(0)` resumes
  only after the child's slice: it observes the child's writes, and a child that
  ran to its own `suspend()` is listed by `queued_tasks()`
  (`fork/fork_timing.yaml::suspend_zero_read_only_parent_observes_ready_child`,
  `::suspend_zero_queued_tasks_lists_child_suspended_first`).

### 5.2 I/O Suspension

Only builtins that explicitly return a Toast suspension package suspend the
VM:

- `read()` and `read_http()` while waiting for input;
- `exec()` while waiting for a child process;
- threaded builtins (`sort`, `all_members`, `curl`, `connection_name_lookup`,
  `sqlite_query`, `sqlite_execute`, and others in some builds) when the calling
  activation's thread mode is on; see [builtins/tasks.md](builtins/tasks.md)
  §4.4.

All of them resume the task with background limits. A network operation by
itself does not imply suspension: `open_network_connection()` blocks the server
while it connects.

### 5.3 Suspension Limits

`check_user_task_limit()` (tasks.cc) finds the limit for a programmer:

- the programmer object's `queued_task_limit` property, if it is an INT of at
  least 0;
- otherwise `$server_options.queued_task_limit`, default `-1`.

A negative limit means no limit, and 0 refuses every new queued task. Wizards
are not exempt.

The count is the programmer's queued background tasks: forks and suspended
tasks, waiting or due. It is not a separate suspended-task limit. Tasks waiting
in `read()`, `read_http()`, `exec()` or a background thread are not counted.
There is no server-wide total: `$server_options.queued_task_limit` is the
default for each programmer.

`fork` checks the running programmer; `suspend()` and `yin()` check the
programmer of the verb that calls them; a threaded builtin checks the
programmer of the task's root activation (`background_suspender`,
background.cc). Each raises `E_QUOTA` at the limit. `resume()`, `read()`,
`read_http()` and `exec()` do not check it.

Once a foreground task suspends, Toast resumes it under the background tick and
seconds limits. The original foreground limits do not survive suspension.

---

## 6. Task Resumption

### 6.1 Automatic Resume

Suspended tasks resume when:
- Delay period expires
- The child process or background thread they wait for finishes
- Input they wait for is received, or its connection closes

### 6.2 Manual Resume

```moo
resume(task_id);
resume(task_id, value);
```

**Semantics** (Toast `do_resume`, tasks.cc):
- `resume()` reaches exactly two kinds of task:
  - a task waiting in `suspend()`, which it makes runnable now with `value`,
    moving it at once to the background queue of the programmer it is
    checked against (`enqueue_bg_task`). A resumer that then calls
    `suspend(0)` therefore resumes only after the target's next slice
    (`fork/fork_timing.yaml::suspend_zero_after_resume_observes_resumed_slice`).
    A task stays "waiting in `suspend()`" until it actually runs again: one in
    `suspend(0)`, or one whose timed suspension expired while another task
    was running, can still be resumed and receives `value`
    (`fork/fork_timing.yaml::resume_reaches_task_*`);
  - a task already resumed and waiting in a runnable background queue, whose
    pending value it replaces, leaving its place in the queue.
- `value`, defaulting to `0`, becomes the result delivered at the suspension
  point. An error value is raised there (§5.1).
- Permission: the caller must be a wizard or the programmer of the verb the
  target is suspended in (the programmer of its top activation,
  `progr_of_cur_verb`), which need not be the programmer that started the
  task. For an already-resumed task it is the programmer whose background
  queue holds it, which is that same programmer at the time of the resume.
  Otherwise `E_PERM`.
- Any other ID receives `E_INVARG`: no such task, the current task, a forked
  task that has not yet started, a task waiting in `read()` or `read_http()`,
  and a task waiting on `exec()` or a background thread.

---

## 7. Task Killing

### 7.1 Kill Task

```moo
kill_task(task_id);
```

**Permissions** (Toast `kill_task`, tasks.cc): the caller must be a wizard or
the programmer the located task is checked against, which depends on where it
is:
- a forked task that has not yet started: the programmer that executed the
  `fork`;
- a task waiting in `suspend()`: the programmer of the verb it is suspended in
  (its top activation, `progr_of_cur_verb`), which need not be the programmer
  that started it;
- a task waiting in a background queue (resumed or forked, about to run): the
  programmer whose queue holds it;
- a task blocked in `read()` or `read_http()`: the player of the connection
  it reads from, not the programmer of the verb that called it;
- a task waiting on `exec()` or a background thread: the programmer of the verb
  that made the call.

Killing the current task aborts it with `ABORT_KILL`, whoever its programmer
is. A located task the caller may not kill yields `E_PERM`; an unknown task ID
yields `E_INVARG`. Killing a task that waits on a background thread does not
stop the thread's work: its handle stays in `threads()` until the work ends.

### 7.2 Abort Reasons

| Reason | Cause |
|--------|-------|
| ABORT_TICKS | Tick limit exceeded |
| ABORT_SECONDS | Time limit exceeded |
| ABORT_KILL | Explicit kill_task() |

An abort cannot be caught: no `except`, catch expression or `finally` block of
the task runs. `ABORT_TICKS` and `ABORT_SECONDS` lead to
`#0:handle_task_timeout` (§12.1); `ABORT_KILL` calls no handler and prints
nothing.

Unhandled MOO errors also terminate a task, but they are not an
`abort_reason` enum value in Toast.

---

## 8. Task Inspection

### 8.1 Current Task

```moo
task_id()      // Current task ID
task_perms()   // Current activation's programmer
caller_perms() // Calling activation's programmer, or #-1 at the root
```

### 8.2 Queued Tasks

```moo
queued_tasks()
queued_tasks(include_variables)
queued_tasks(include_variables, return_count)
```

With two arguments and a true `return_count`, this returns the number of tasks
visible to the caller. Otherwise it returns a list. Wizards see all queues;
other programmers see their own tasks, by the same ownership as `kill_task()`
(§7.1). A true first argument appends a runtime variable map to each entry,
whether or not a second argument is given.

Each ordinary entry has this layout:

```moo
{task_id, start_time, 0, 30000, programmer, verb_loc, verb_name,
 line, this, bytes, [variables]}
```

- `start_time` is rounded to the nearest second. A task blocked in `read()` or
  `read_http()` has `-1`; a task suspended indefinitely has
  `9223372036854775807`; a task waiting on `exec()` or a thread has a status
  string.
- Fields 3 and 4 are obsolete clock fields retained for compatibility; field 4
  is the compiled `DEFAULT_BG_TICKS`, not the active server override.
- `programmer` is the programmer of the top activation, except for a task in
  `read()` or `read_http()`, where it is the connection's player.
- `verb_name` is the verb's whole names string, not the name it was called by.
- `bytes` is the task's approximate memory size.

The running task and input lines not yet processed are never listed. Field
details and order are in [builtins/tasks.md](builtins/tasks.md) §2.3.

### 8.3 Task Stack

```moo
callers()
callers(include_line_numbers)

task_stack(task_id)
task_stack(task_id, include_line_numbers)
task_stack(task_id, include_line_numbers, include_variables)
```

`callers()` reports calling activations and excludes the current activation.
`task_stack()` (execute.cc `bf_task_stack`, tasks.cc `find_suspended_task`)
finds a task waiting in `suspend()` (including one already resumed and not yet
run), in `read()` or `read_http()`, or in an external queue such as `exec()`
or a background thread. It includes the task's current activation and requires
the caller to be a wizard or the programmer of the verb the task is paused in
(`progr_of_cur_verb`). Any other ID raises `E_INVARG`, including the current
task and a forked task that has not yet started
(`builtins/task_management.yaml`); another programmer receives `E_PERM`.

Each frame has this layout:

```moo
{this, verb_name, programmer, verb_loc, player, [line_no]}
```

When `task_stack()` includes variables, the runtime-variable map is the last
element of the frame. A builtin that called a verb, or is itself suspended with
more work to do, appears as a frame whose object and programmer fields are
`#-1`, whose verb name is the builtin name, and whose line number is the
builtin's internal step, not a line of code.

---

## 9. Task-Local Storage

### 9.1 Setting Values

```moo
set_task_local(value);
```

### 9.2 Getting Values

```moo
value = task_local();
```

### 9.3 Semantics

- Both builtins require wizard permission and raise `E_PERM` otherwise.
- The value is one arbitrary MOO value, not a keyed store.
- A new foreground task and a forked child each start with an empty map.
- The value survives suspension, resumption and a checkpoint restart.
- A forked child does not inherit its parent's task-local value.
- `do_command` and the command verb that follows it are one task and share the
  value (§3.1).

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

```moo
task_perms()         // Current activation's programmer
caller_perms()       // Calling activation's programmer, or #-1 at the root
set_task_perms(obj)  // Change the current activation's programmer
```

A non-wizard may set permissions only to the current programmer; a wizard may
set them to any object number, valid or not. The check is against the running
programmer, not the connected `player`. The change affects the top activation.

A verb call or `pass()` refused with `E_MAXREC` at the activation-depth limit
leaves the calling activation unchanged: `call_verb2` (execute.cc) tests
`push_activation()` after verb lookup and before it sets the new activation's
programmer or thread mode. A programmer-owned verb that catches that
`E_MAXREC` from calling a wizard-owned verb keeps its own `task_perms()`,
`caller_perms()`, thread mode, and lack of wizard authority
(`vm/max_recursion_caller_context.yaml`).

### 10.3 Server-Initiated and Nested Callback Context

A server callback that starts a new task (`#0:server_started`,
`checkpoint_started`, `checkpoint_finished`, `do_start_script`,
`handle_signal`, listener input and connection hooks, deferred recycling, and
similar) runs through `run_server_task_setting_id` (tasks.cc), which allocates
a fresh task ID and an empty task-local map. When no callable verb is found
(absent, or present without the `x` flag) it simulates an empty verb returning
`0`. `handle_uncaught_error`, `handle_task_timeout` and `handle_lagging_task`
are instead run by `run_interpreter` (execute.cc) through `do_server_verb_task`
after the failing or lagging run ends, with `player` set to that run's
root-activation player. They are part of the same task: `task_id()` and
`task_local()` are those of the failing or lagging run. Both paths build the
root activation in
`do_server_program_task` (execute.cc):
- `this` is the supplied receiver; the programmer is the verb's owner;
- `player`, `args` and `argstr` are what the dispatch supplies;
- `caller` is `#-1`, so `caller_perms()` is `#-1` and `callers()` is `{}`;
- `dobj` and `iobj` are `#-1`; `dobjstr`, `iobjstr` and `prepstr` are `""`;
  `verb` is the supplied name;
- the task runs with foreground limits and default thread mode.

What the dispatches supply (each row is pinned by the suites cited below, which
assert every field above):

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
`server/deferred_callback_context.yaml`. Further pinned details:
- `do_start_script` receives a `--start-line` argument as a one-element list
  and a `--start-script` file as one element per line (blank lines kept); with
  several options it is called once per option in command-line order, and every
  call precedes `server_started`. With no callable `do_start_script` the
  argument is not executed as code.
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
  at least `0.1` and a run's elapsed wall time reaches it. For a run that completed,
  its first argument is a six-element frame `{#-1, verb names, #-1,
  verb location, #-1, #-1}` (`run_interpreter` builds `lag_info`); for one that aborted or suspended it is the stack list.
- A true `$server_options.include_rt_vars` (cached by `load_server_options()`)
  adds each frame's variable map as a last element to the stacks passed to
  `handle_uncaught_error`, `handle_task_timeout` and, for a run that aborted or
  suspended, `handle_lagging_task`.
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
`:_set_index`, `#0:bf_*` protected-builtin wrappers) is an ordinary nested
verb call (`call_verb2`, execute.cc):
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
`callers()[1]`. Pinned specifics:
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

Toast keeps forked and suspended tasks in `waiting_tasks`, ordered by
start time; equal start times retain insertion order. At the start of
`run_ready_tasks()`, all due entries are moved in that order to FIFO background
queues keyed by programmer. A logged-in player's input uses the queue of the
same object, and an unlogged connection's input a queue of its own.

Runnable queues are ordered by accumulated usage, lowest first. After each task
the whole seconds it took are added to its queue's usage and the queue goes
behind the others of equal usage, so queues whose tasks are short take turns. A
queue that becomes active again starts at the usage of the lowest active queue
(0 if none), so an idle period earns no credit.

Within the chosen queue, runnable input is selected before background work.
With the `hold-input` option set and no task reading, only out-of-band input is
runnable. Background work is FIFO. This is not one global earliest-time FIFO
queue.

### 11.2 Execution Model

The main loop in `src/server.cc` calls `run_ready_tasks()` once per iteration.
That call chooses at most one runnable input, forked, or suspended task from the
lowest-usage active queue and runs it until it returns, suspends, or
aborts. Forks created during that interpreter run are queued; they do not run
inside the parent opcode.

Input waits in its queue until selected. When a connection's queued input
exceeds `MAX_QUEUED_INPUT` (65536 bytes) the server stops reading from it until
less than half of that is queued.

### 11.3 Time Slicing

No preemption:
- A task runs until it returns, suspends, or aborts.
- Tick-counting opcodes enforce the tick and seconds limits; exhaustion aborts
  rather than preempting and later resuming the same execution slice.
- Long-running code can use `yin()` to suspend conditionally and resume later
  with background limits.

### 11.4 Tasks Across a Checkpoint Restart

`write_task_queue()` (tasks.cc) saves every queued fork and every suspended
task, whether still in `waiting_tasks` or already in a background queue.
A fork is saved as its activation, its runtime environment and the unparsed
code of its fork body (`write_forked_task`, `dbio_write_forked_program`); a
suspended task as its pending resume value and whole VM (`write_suspended_task`,
`write_vm`). Start times are rounded to whole seconds. After loading such a
checkpoint, each task is still queued with its task ID, has not run early, and
runs its remaining code when due.

A task waiting in `read()`, `read_http()`, `exec()` or a background thread is
saved as an interrupted task (`write_task_queue`), except that a task in `read()`
or `read_http()` on a connection whose queue is active (it has unprocessed input
or due background tasks) is not saved. After the restart it is due
at once and the call it was waiting in raises `E_INTRPT`
(`audit/task_scheduling_toast_oracle.yaml::audit_blocked_read_resumes_with_interrupted_after_restart`,
`::audit_waiting_exec_resumes_with_interrupted_after_restart`). A restored fork
always runs with debug on, whatever the `d` flag of its verb
(`server/fork_debug_flag.yaml`).

Managed conformance tests pin these shapes:

- A fork with an empty body (`fork t (3600) endfork`) stays queued across two
  successive checkpoint restarts, and does not stop the second checkpoint from
  being written (`server/empty_fork_checkpoint_restart.yaml`).
- A fork body ending in a compound statement (`if`, `while`, `try ... finally`,
  a nested `fork`) runs its whole body after restart
  (`server/fork_trailing_block_checkpoint_restart.yaml`).
- In a named fork, the child's copy of the fork variable holds the child's own
  task ID, not the parent's binding before the fork (`enqueue_forked_task2`
  stores the ID in the activation's environment before `copy_rt_env`), and
  that value survives a restart (`server/fork_variable_checkpoint_restart.yaml`).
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
  `#0:server_started` returns (`server.cc` runs `server_started` before
  `main_loop()`;
  `server/restart_task_semantics.yaml::restored_overdue_fork_runs_after_server_started_returns`).

---

## 12. Error Handling in Tasks

### 12.1 Unhandled Errors

If an error propagates to top level:
- The interpreter unwinds the task, running its `finally` blocks, and the
  task's outcome is an abort.
- `#0:handle_uncaught_error` is called when callable. If it returns a true
  value or suspends, nothing more happens; otherwise the traceback lines are
  sent to the root activation's `player`.
- A run stopped by the tick or seconds limit calls `#0:handle_task_timeout`
  in the same way, without running `finally` blocks.
- Neither handler is called for an error or timeout inside a handler itself;
  its traceback goes straight to the player.

When the run also reaches the lag threshold (§10.3), `#0:handle_lagging_task`
runs first. If that verb is callable and does not itself end in an uncaught
error or timeout, the original run's handler is not called and its traceback is not sent: the
nested `run_interpreter` call clears `handler_verb_name` (execute.cc).

### 12.2 Error in Fork

Background task errors don't affect parent:
- The parent has already continued after queueing the fork.
- The child aborts independently and uses the same handler/traceback path as
  other task entry points.

---

## 13. Barn Design Differences (non-normative)

Sections 1-12 describe ToastStunt. Barn differs on purpose in these places:

- **Task IDs** come from a counter that starts above the highest loaded ID,
  wraps to 1 after 2147483647 and skips IDs still in use
  (`engine/runtime.go` `newTaskID`), not from a PRNG.
- **Concurrent slices.** Barn runs several task slices at once, each in an MVCC
  transaction; a commit that read stale data is retried. It keeps Toast's order
  only among tasks that share an order (`task/order.go`,
  `engine/task_order.go`): what one slice forks or resumes, tasks taking turns
  with equal suspensions, and what one player's commands leave behind. Other
  tasks may run side by side where Toast would run them one after another.
- **`queued_tasks()`** also lists forked or resumed tasks that are running in
  another slice at that moment, never the caller. In Toast only the caller can
  be running.
- **`yin()`** yields for 0 seconds, even when the thresholds are not reached, in a
  task that was not forked, whose current slice started after a suspension and
  has run at least 10000 ticks, and that is not holding back a task it has made
  ready (`builtins/tasks.go` `builtinYin`). The yield commits the slice.
