# MOO database file format

This document describes the file ToastStunt reads at startup and writes at every
checkpoint.

The format is owned by these ToastStunt source files:

- `src/include/version.h` and `src/version.cc`: the format version numbers;
- `src/db_file.cc`: version dispatch, section order, object records, anonymous
  batches, the verb-program section, validation, and dump files;
- `src/db_io.cc`: numbers, floats, strings, tagged values, and program text;
- `src/db_objects.cc`: object slots and anonymous-object numbers;
- `src/waif.cc`: WAIF records;
- `src/server.cc`: values pending finalization and active connections;
- `src/tasks.cc`: queued, suspended, and interrupted tasks;
- `src/eval_vm.cc`: a saved VM; and
- `src/execute.cc`: a saved activation.

The commit of the stock Toast oracle is recorded in
`profiles/toast/stock-wsl-testdb.json`.

The file is a sequence of lines ending in a newline. Strings are bytes: the
format records no character encoding, and nothing converts or checks one.

## 1. Versions

The header line is:

```text
** LambdaMOO Database, Format Version <N> **
```

`<N>` is the numeric value of a `DB_Version` enumerator. The enumeration is only
ever appended to. Toast reads versions 0 through 17 and writes 17.

| Version | Enumerator | Change |
|---:|---|---|
| 0 | `DBV_Prehistory` | No header line; a file whose first line does not match the header is read as this version |
| 1 | `DBV_Exceptions` | `try`, `except`, `finally`, `endtry` |
| 2 | `DBV_BreakCont` | `break`, `continue` |
| 3 | `DBV_Float` | `FLOAT` and `INT` variables, `E_FLOAT`, and the `language version` line on each saved activation |
| 4 | `DBV_BFBugFixed` | No layout change; turns off a repair of builtin states saved by version 3 servers |
| 5 | `DBV_NextGen` | Object records carry tagged lists for location, contents, parents, and children |
| 6 | `DBV_TaskLocal` | Task-local value in a saved VM |
| 7 | `DBV_Map` | `MAP` variable and map values |
| 8 | `DBV_FileIO` | `E_FILE` |
| 9 | `DBV_Exec` | `E_EXEC` |
| 10 | `DBV_Interrupt` | `E_INTRPT` and the interrupted-task section |
| 11 | `DBV_This` | Tagged `this` in a saved activation |
| 12 | `DBV_Iter` | Map iterator |
| 13 | `DBV_Anon` | `ANON` variable, anonymous objects, values pending finalization, and the version 13 section order |
| 14 | `DBV_Waif` | `WAIF` variable and WAIF values |
| 15 | `DBV_Last_Move` | `last_move` in each object record |
| 16 | `DBV_Threaded` | Thread mode in a saved activation |
| 17 | `DBV_Bool` | `BOOL`, `true`, and `false` variables, and boolean values |

A version above 17 logs `READ_DB_FILE: Unknown DB version number: N` and the
load fails (`read_db_file()` in `db_file.cc`, `check_db_version()` in
`version.cc`).

The version is also a language version. `parse_program()` in `parser.y` parses
each verb program with the version of the file, and each saved activation with
the version on its own `language version` line, or the file's version before
version 3. A program parsed at an older version has only the names that version
had:

- A type name or constant added later, such as `MAP` in a version 4 file, is an
  ordinary variable with no value, and reading it raises `E_VARNF`
  (`new_builtin_names()` in `sym_table.cc`).
- A keyword added later, such as `E_EXEC` in a version 4 file, is an ordinary
  identifier. The parser warns `Renaming old use of new keyword: E_EXEC`, and a
  local variable with such a name gets underscores appended until it is unique
  (`E_EXEC_`).

`disassemble()` shows the version as `Language version number`. Toast writes
program text only, under the version 17 header, so after one dump and load every
verb program is parsed at version 17.

## 2. Section order

From version 13 the sections are:

1. player count, then one object number per line;
2. `<N> values pending finalization`, then N tagged values;
3. `<N> clocks`, then N lines of three integers, which are ignored;
4. `<N> queued tasks`, then the records of section 6;
5. `<N> suspended tasks`, then the records of section 6;
6. `<N> interrupted tasks`, then the records of section 6;
7. `<N> active connections with listeners`, then N lines `<player> <listener>`;
8. a count, then that many object records, covering every permanent object
   number from 0;
9. zero or more further counts, each followed by that many anonymous-object
   records, then a count of `0`;
10. verb-program count; and
11. the verb programs. Anything after the last one is ignored.

Before version 13 the order is:

1. four numbers: object count, verb-program count, an ignored number, and player
   count;
2. player object numbers;
3. object records;
4. verb programs;
5. clocks, queued tasks, suspended tasks and, from version 10, interrupted
   tasks; and
6. active connections.

A reader of the older order accepts end of file in place of the suspended-task
header, the interrupted-task header, or the active-connection header, and treats
that section as empty.

Toast always writes `0 clocks`.

**Values pending finalization** are the anonymous objects and WAIFs that lost
their last reference but have not yet been recycled. After the load their
`:recycle` verbs are called. A value of any other type in this section is ignored
(`write_values_pending_finalization()` and `main_loop()` in `server.cc`).

**Order of first reference.** An anonymous object must be referred to somewhere
before its record: by a pending value, a task, or an object in an earlier batch
or earlier in the same batch. A record for a number that nothing has referred to
crashes the server while it loads.

**Active connections** are the players connected at the dump and the object each
was listening on. An older form of the header, `<N> active connections`, is
followed by player numbers alone, and the listener is `#0`. After the load Toast
uses the list to report each of these connections as disconnected
(`read_active_connections()` in `server.cc`; the hook is described in
[login.md](login.md) section 4.3).

### 2.1 Dump files

`dump_database()` in `db_file.cc` writes to `<output>.#<G>#`, where `<output>`
is the output database named on the command line and `<G>` is a number that
starts at 1 and grows by one at every dump. Before it writes, it removes the file
with the previous number, if there is one. When the new file is complete it is
synced, `<output>` is removed, and the new file is renamed to `<output>`. A panic
dump is written to `<output>.PANIC` and is not renamed.

The log line begins with `CHECKPOINTING` for a checkpoint, `DUMPING` for the
dump at shutdown, and `PANIC-DUMPING` for a panic dump.

A checkpoint is written by a forked child process. Defining the compile option
`UNFORKED_CHECKPOINTS` (not defined by default) makes the server write it
itself. A dump that fails while writing removes its unfinished file. A failed
checkpoint is then abandoned. A failed shutdown or panic dump is tried again
every 60 seconds, a shutdown dump under the next number. A file that cannot be
opened is not tried again.

## 3. Tagged values

A tagged value is a type number on one line, followed by the payload. Lists and
maps contain tagged values (`dbio_read_var()` and `dbio_write_var()` in
`db_io.cc`).

| Code | Type | Payload |
|---:|---|---|
| 0 | INT | integer line |
| 1 | OBJ | object-number line, without `#` |
| 2 | STR | one line of bytes |
| 3 | ERR | error-number line |
| 4 | LIST | length line, then that many tagged values |
| 5 | CLEAR | none |
| 6 | NONE | none |
| 7 | CATCH | integer line; an operand-stack marker |
| 8 | FINALLY | integer line; an operand-stack marker |
| 9 | FLOAT | floating-point line |
| 10 | MAP | pair count, then a tagged key and a tagged value for each pair |
| 11 | ITER | read as the tagged value that follows; never written |
| 12 | ANON | anonymous-object number line |
| 13 | WAIF | WAIF record |
| 14 | BOOL | `0` or `1` |

- An ITER operand is written as the iterator's current key, or as CLEAR when the
  iterator is finished.
- In a version 0 file, type number -1 is read as NONE.
- An unknown type number is logged as `DBIO_READ_VAR: Unknown type` and read as
  the integer 0. The load continues.
- A number line that is not a whole number is logged as `DBIO_READ_NUM: Bad
  number`, and a floating-point line as `DBIO_READ_FLOAT: Bad number`. The value
  is the number the line begins with, or 0 if it begins with none (`12x` is 12,
  `abc` is 0). The load continues.
- Only the low 32 bits of the number after an ERR are used.
- A BOOL number other than 0 is true.
- Floats are written with `DBL_DIG + 4` (19) significant digits
  (`dbio_write_float()`).
- A map's pairs are written in key order and inserted one by one on load.
- A string loses only its terminating newline. A carriage return before the
  newline stays in the value (`dbio_read_string()`).

**Anonymous objects.** The number of an anonymous object exists only in the
file. The first reference written gives the object the next number above every
permanent object, and later references reuse it. A reference to an invalid
anonymous object is written as `-1` and loads as an invalid anonymous object
(`db_anonymous_to_id()` and `db_anonymous_from_id()` in `db_objects.cc`).

**WAIFs.** The first time a WAIF is written it has a creation record:

```text
c <index>
<class>
<owner>
<property-definition count>
<property index>           repeated for each property that is not clear
<tagged value>
-1
.
```

`<index>` counts creation records in file order from 0, and a property index
counts from 0. Every later occurrence is a reference record:

```text
r <index>
.
```

All references to one index load as the same WAIF, so a change made through one
is visible through the others. A creation record with the wrong index or a
reference to an index not yet created panics the server (`write_waif()` and
`read_waif()` in `waif.cc`). After the load, WAIFs that refer to themselves
through their own properties are made invalid and counted in a log line.

The command-line option `--waif-type N` (`-w N`) makes the loader read type
number N as WAIF.

## 4. Object records

### 4.1 Version 5 and later

```text
#<object number>
name
flags
owner
<tagged location>
<tagged last_move>                       from version 15
<tagged contents>
<tagged parents>
<tagged children>
verb count
<verb definitions>
property-definition count
<property names, one per line>
property-value count
<property values>
```

- A verb definition is four lines: names, owner, permissions, and preposition.
  The permissions number holds r 1, w 2, x 4, and d 8, plus the direct-object
  specifier times 16 and the indirect-object specifier times 64. A specifier is
  0 for `none`, 1 for `any`, and 2 for `this`. The preposition is -1 for `none`,
  -2 for `any`, or an index into the preposition table.
- A property value is a tagged value, an owner line, and a permissions line
  (r 1, w 2, c 4). CLEAR marks a value inherited from the parent.
- Property values cover the object's own definitions first, in order, and then
  those of its ancestors. Only names defined on the object itself are listed.
- Parents is an OBJ when the object has one parent or none (`#-1`), and a LIST
  when it has several.
- Names and property names are string lines. A property name `tail` followed by a
  carriage return loads as five characters and is written back unchanged
  (`server/startup_propdef_trailing_cr.yaml`).
- A property defined with the name of a built-in property loads with the log
  line `DB_WARNING: Property #N.name has a reserved name`.

`last_move` is an ordinary tagged value, so an anonymous object referenced only
there is saved and loaded like any other (`server/last_move_anon_checkpoint.yaml`).
Before version 15 the field is absent and loads as an empty map. The
command-line option `--clear-move` (`-m`) reads the field, discards it, and sets
`last_move` to 0; an object from a file before version 15 still gets the empty
map. While the option is on, new objects also get 0 and moves are not recorded.

A recycled object number has a one-line record. Toast writes it with a space
before the number, and its reader accepts it with or without the space:

```text
# 9 recycled
```

A recycled record still uses up its number. Recycled numbers above the highest
valid object survive a load: `max_object()` counts them and `create()` continues
after them (`dbpriv_new_recycled_object()` and `db_last_used_objid()` in
`db_objects.cc`).

**Placement.** A permanent object takes the next number by position. The number
on its `#` line is read and ignored, so a record labelled `#9` in position 2
loads as `#2` (`server/startup_object_label_v5.yaml`). A record in an anonymous
batch is placed by its label (`ng_read_object()` in `db_file.cc`).

### 4.2 Version 4 and earlier

```text
#<object number>
name
<ignored string line>
flags
owner
location
first object in contents
next object in the same contents
parent
first child
next sibling
verb count
<verb definitions>
property-definition count
<property names, one per line>
property-value count
<property values>
```

Location, contents, next, parent, child, and sibling are plain object-number
lines; -1 ends a chain. The loader turns the chains into the lists of section
4.1 (`v4_read_object()` and `v4_upgrade_objects()` in `db_file.cc`). Verb
definitions and property values have the same form as in section 4.1, and a
recycled number has the same one-line record.

The number on the `#` line must be the next object number. Any other number
fails the load with `READ_DB_FILE: Bad object #I.`, where `I` is the record's
zero-based position (`server/startup_object_label_v4.yaml`).

### 4.3 Flags

| Bit | Flag |
|---:|---|
| 0 | USER |
| 1 | PROGRAMMER |
| 2 | WIZARD |
| 3 | obsolete |
| 4 | READ |
| 5 | WRITE |
| 6 | obsolete |
| 7 | FERTILE |
| 8 | ANONYMOUS: the `a` property, which lets others create anonymous children; it does not mark an anonymous object |
| 9 | INVALID: an anonymous object that is no longer valid; never in a file, because a reference to such an object is written as `-1` |
| 10 | RECYCLED: an anonymous object whose `:recycle` has been called but whose storage is not yet free |

These are the `FLAG_` values of `db.h`. A recycled permanent object is the
one-line record above, not a flag.

### 4.4 Validation

After the object records are read, the loader checks the hierarchy
(`db_file.cc`):

- A location, contents entry, parent, or child that names an object that does
  not exist is logged on a `VALIDATE:` line and replaced by `#-1` or removed
  from its list.
- A location, contents, parents, or children value of the wrong type fails the
  load.
- A cycle among parents, children, or locations fails the load.
- Parents and children, or location and contents, that disagree fail the load.

A failure logs `READ_DB_FILE: Errors in object hierarchies.`

## 5. Anonymous batches and verb programs

Writing an object can give numbers to anonymous objects that it refers to. After
the permanent objects the writer therefore writes a count and the records of the
objects numbered since, and repeats until a batch gives out no new numbers. It
then writes `0`. Objects numbered while the earlier sections were written are in
the first of these batches.

Each verb program is a header, the source, and a line holding only `.`:

```text
#<object number>:<verb index>
<source lines>
.
```

The verb index counts the object's verb definitions from 0. Programs of
permanent and anonymous objects are in the same section. A verb whose program
was never set has a definition and no entry here. A header for an object or verb
that does not exist, or source that does not parse, fails the load.

Every program in the file, including saved activations and queued forks, is the
output of `unparse_program()` with full parentheses and no indentation, followed
by `.` (`dbio_write_program()` and `dbio_write_forked_program()` in `db_io.cc`).
An empty program is the `.` line alone. Float literals are spelled with 15
significant digits, so a literal that needs more is rounded by a dump and load.

On read, a `.` at the start of any line ends the program, and the character after
it, normally the newline, is skipped (`my_getc()` in `db_io.cc`).
Toast never writes a source line that starts with `.`, because unparsed code
cannot begin with one.

A call to a builtin the server does not have still loads, in verb programs,
saved activations, and queued forks alike. The parser replaces it with
`call_function("name", @args)` and warns. The loader logs
`PARSER: Warning in #N:verb:` and then `Line L:  Unknown built-in function: name`.
`verb_code()` shows the `call_function(...)` form, and running the call raises
`{E_INVARG, "Unknown built-in function", "name"}`. `set_verb_code()` rejects the
same call (`server/startup_unknown_builtin_load.yaml`).

## 6. Task persistence

`write_task_queue()` in `tasks.cc` writes each section in two parts: first the
waiting tasks in order of start time, then the tasks already in a background
queue. On load a task is placed after every task with the same start time
(`enqueue_waiting()`), so file order is the run order of tasks due at the same
moment. The behavior of restored tasks is described in [tasks.md](tasks.md)
section 11.4.

Start times are whole seconds since 1970. A fraction above half a second is
rounded up (`ROUND` in `tasks.cc`).

A header line, program, or VM that cannot be read fails the whole load.

### 6.1 Queued fork

```text
0 <first line> <start time> <task ID>
<activation header>
<environment>
<fork body, ended by .>
```

- `<first line>` is the line of the verb on which the fork body starts.
- The body is the unparsed fork vector alone. No text is cut from the verb's
  source. An empty `fork ... endfork` body is the `.` line alone, and the empty
  task survives repeated dumps and restarts
  (`server/empty_fork_checkpoint_restart.yaml`). Bodies that end in a block
  statement, and bodies whose `try` has computed except codes, load and run
  completely (`server/fork_trailing_block_checkpoint_restart.yaml`,
  `server/fork_try_computed_codes_checkpoint_restart.yaml`).
- For `fork name (...)` the environment already binds `name` to the child's own
  task ID, because `enqueue_forked_task2()` stores the ID before it copies the
  environment (`server/fork_variable_checkpoint_restart.yaml`).
- The thread mode in the header is always the default, `DEFAULT_THREAD_MODE`
  (true), whatever mode the parent had. It is set to the default again when the
  fork starts, so the saved number has no effect.
- On load the variables are matched by name to the newly compiled body, and line
  numbers count from `<first line>`. They count the lines of the unparsed
  program, as `verb_code()` returns them. Nothing else in a file carries a first line.
  A restored fork that suspends and is saved again is written as a suspended
  task, and after the next load its line numbers count from 1.

### 6.2 Suspended and interrupted tasks

```text
<start time> <task ID> <tagged resume value>
<VM>
```

The type number of the resume value is on the same line as the task ID. If the
line ends after the task ID, the resume value is 0. A task suspended without a
time limit has start time 9223372036854775807. A negative start time means the
same.

An interrupted task was waiting for something that does not survive a restart:

```text
<task ID> <status>
<VM>
```

`<status>` is the rest of the line and is ignored on load. Toast writes the
command for a task in `exec()`, `waiting on thread <N>` for a task in a
background thread, and `interrupted reading task` for a task in `read()` or
`read_http()`. On load each becomes a suspended task that is due at once and
resumes by raising `E_INTRPT`.

### 6.3 VM

```text
<tagged task-local value>                from version 6
<top> <root vector> <function ID> <maximum stack size>
<activations 0 through top>
```

Activation 0 is the one that started the task. `<root vector>` is the code
vector it runs: -1 for the main vector or the index of a fork body. All other
activations run the main vector. `<function ID>` is always 0. The maximum stack
size may be absent and is then `DEFAULT_MAX_STACK_DEPTH` (50). Before version 6
the task-local value is an empty map (`write_vm()` and `read_vm()` in
`eval_vm.cc`).

### 6.4 Activation

```text
language version <n>                     from version 3
<program, ended by .>
<environment>
<N> rt_stack slots in use
<N tagged operands, bottom first>
<activation header>
<tagged temporary value>
<pc> <builtin pc> <error pc>
<builtin name>                           only when builtin pc is not 0
<builtin state>                          only for some builtins
```

The program is the whole verb, even when the activation runs a fork body. The
error pc may be absent and is then equal to the pc.

The pc must be just after an instruction that can call a verb: `OP_CALL_VERB`,
`OP_BI_FUNC_CALL`, or, for a WAIF's `:_index` and `:_set_index`, `OP_REF`,
`OP_PUSH_REF`, or `OP_INDEXSET` (`check_pc_validity()` in `execute.cc`).

The environment is:

```text
<N> variables
<name>                                   repeated N times
<tagged value>
```

It includes the built-in variables. A variable with no value is NONE.

### 6.5 Activation header

`write_activ_as_pi()` in `execute.cc` writes:

```text
0
-111
<tagged this>                            from version 11
<tagged verb location>                   from version 13
<thread mode, 0 or 1>                    from version 16
<recv> -7 -8 <player> -9 <programmer> <verb location> -10 <debug>
No
More
Parse
Infos
<verb name as called>
<all names of the verb>
```

`<recv>` is the object whose verb was called: the object itself, the class of a
WAIF, or the prototype object of a value such as a string. It is -1 for a verb
called on an anonymous object. Before version 11 it is also
`this`, and before version 13 the verb location in the numeric row is the one
used. The first value and the four fixed words are ignored on load.

Toast does not save the debug flag. The writer passes the verb location to
`printf` as a whole value rather than as an object number, so the number in the
`<debug>` position is the type number of the verb location: 1 for an ordinary
object. Every type a verb location can have is nonzero, so every task loaded from
a checkpoint runs with debug on, whatever the `d` flag of its verbs
(`server/fork_debug_flag.yaml`, `server/suspended_debug_flag.yaml`).

### 6.6 Builtin continuations

A builtin that calls a verb or runs `eval()` code continues when that activation
returns. The builtin's name, pc, and state are saved on the activation it
called, not on the caller.

| Builtin | Builtin pc | State line |
|---|---|---|
| `eval` | 2 | none |
| `move` | 2 during `:accept`, 3 during `:exitfunc`, 4 during `:enterfunc` | `bf_move data: what = <N>, where = <N>, position = <N>` |
| `create` | 2 during `:initialize` | `bf_create data: oid = <N>` |
| `recreate` | 2 during `:initialize` | `bf_create data: oid = <N>` |
| `recycle` | 2 during `:recycle` or `:exitfunc` | `bf_recycle data: oid = <N>, cont = 0` |
| `call_function` | the pc of the builtin it called | `bf_call_function data: fname = <name>`, then the state of that builtin |

In the `create`, `recreate`, and `recycle` lines an anonymous object with file
number N is written as -1000 - (N + 1). `pass()` hands its call over completely
and saves no continuation. An unknown builtin name or a malformed state line
fails the load.

### 6.7 Operand stack

The saved operands are the ones on the stack at the call. Their layout follows
from the compiled code ([vm.md](vm.md) sections 3 and 5):

- **A `finally` body runs above two operands**: the reason it was entered and a
  value. The reasons are 0 fell through, 1 raise, 2 uncaught error, 3 return, and
  5 loop exit. For an uncaught error the value is 0. The arguments for
  `#0:handle_uncaught_error` are held outside the task and are cleared whenever
  the interpreter starts or resumes a task, so a task that suspends inside a
  `finally` body entered for an uncaught error ends without calling the handler,
  with or without a restart.
- **The lower bound of a range loop** is an ordinary operand while the upper
  bound is evaluated.
- **Except codes** are operands below the CATCH marker. A task suspended inside
  a `try` or catch expression whose codes were computed keeps the computed codes
  (`server/suspended_computed_codes_checkpoint_restart.yaml`). A task suspended
  in a catch expression's handler resumes with the operands that were below the
  catch (`server/catch_handler_suspend_checkpoint_restart.yaml`).

## 7. Verification boundary

Loading and dumping are checked with the managed conformance suite against the
Toast oracle, which works on a disposable copy of each database. A test of any
other reader or writer does not establish the format.
