# MOO database file format

This document describes the file ToastStunt reads at startup and writes at every
checkpoint.

The commit of the stock Toast oracle is recorded in
`profiles/toast/stock-wsl-testdb.json`.

The file is a sequence of lines, each ending in a newline. Strings are bytes:
bytes that are not valid UTF-8 load and are written back unchanged, and
`length()` counts bytes.

## 1. Versions

The header line is:

```text
** LambdaMOO Database, Format Version <N> **
```

Toast reads versions 0 through 17 and writes 17.

| Version | Change |
|---:|---|
| 0 | No header line; a file whose first line does not match the header is read as this version |
| 1 | `try`, `except`, `finally`, `endtry` |
| 2 | `break`, `continue` |
| 3 | `FLOAT` and `INT` variables, `E_FLOAT`, and the `language version` line on each saved activation |
| 4 | No layout change; a builtin's saved state is no longer repaired on load, as it is from version 3, with the log line ``patching bogus return to `length()'`` |
| 5 | Object records carry tagged lists for location, contents, parents, and children |
| 6 | Task-local value in a saved VM |
| 7 | `MAP` variable |
| 8 | `E_FILE` |
| 9 | `E_EXEC` |
| 10 | `E_INTRPT` and the interrupted-task section |
| 11 | Tagged `this` in a saved activation |
| 12 | Same layout and names as version 11 |
| 13 | `ANON` variable, anonymous-object batches, values pending finalization, tagged verb location in a saved activation, and the version 13 section order |
| 14 | `WAIF` variable |
| 15 | `last_move` in each object record |
| 16 | Thread mode in a saved activation |
| 17 | `BOOL`, `true`, and `false` variables |

A version above 17 logs `READ_DB_FILE: Unknown DB version number: N` and the
load fails.

The version is also a language version. Each verb program is parsed with the
version of the file, and each saved activation with the version on its own
`language version` line. A program parsed at an older version has only the names
that version had:

- A type name or constant added later, such as `MAP` in a version 4 file, is an
  ordinary variable with no value, and reading it raises `E_VARNF`.
- A keyword added later, such as `E_EXEC` in a version 4 file, is an ordinary
  identifier. The parser warns `Renaming old use of new keyword: E_EXEC`, and a
  local variable with such a name gets underscores appended until it is unique:
  `E_EXEC` becomes `E_EXEC__` in a verb that also uses `E_EXEC_`.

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
`:recycle` verbs are called. A value of any other type in this section is ignored.

**Order of first reference.** An anonymous object must be referred to somewhere
before its record: by a pending value, a task, or an object in an earlier batch
or earlier in the same batch. A record for a number that nothing has referred to
crashes the server while it loads.

**Active connections** are the connections open at the dump and the object each
was listening on. A connection that has not logged in has a negative number. An
older form of the header, `<N> active connections`, is followed by player numbers
alone, and the listener is `#0`. After the load Toast calls `:user_disconnected`
on the listener for each of these connections.

### 2.1 Dump files

Toast writes a dump to `<output>.#<G>#`, where `<output>` is the output database
named on the command line and `<G>` is a number that starts at 1 and grows by one
at every dump. Before it writes, it removes the file with the previous number, if
there is one. When the new file is complete it is synced, `<output>` is removed,
and the new file is renamed to `<output>`. A panic dump is written to
`<output>.PANIC` and is not renamed.

The log line begins with `CHECKPOINTING` for a checkpoint, `DUMPING` for the
dump at shutdown, and `PANIC-DUMPING` for a panic dump.

A checkpoint is written by a forked child process. With the compile option
`UNFORKED_CHECKPOINTS` (not defined by default) the server writes it itself. A
checkpoint that fails while writing removes its unfinished file and is abandoned.
A shutdown or panic dump that fails while writing is tried again after 60 seconds,
a shutdown dump under the next number and a panic dump under the same name. A
file that cannot be opened is not tried again.

## 3. Tagged values

A tagged value is a type number on one line, followed by the payload. Lists and
maps contain tagged values.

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
| 11 | ITER | read as the tagged value that follows |
| 12 | ANON | anonymous-object number line |
| 13 | WAIF | WAIF record |
| 14 | BOOL | `0` or `1` |

- The position of a loop over a map is written as the key of the next pair, or as
  CLEAR when no pair is left.
- In a version 0 file, type number -1 is read as NONE.
- An unknown type number is logged as `DBIO_READ_VAR: Unknown type` and read as
  the integer 0. The load continues.
- A number line that is not a whole number is logged as `DBIO_READ_NUM: Bad
  number`, and a floating-point line as `DBIO_READ_FLOAT: Bad number`. The value
  is the number the line begins with, or 0 if it begins with none (`12x` is 12,
  `abc` is 0). The load continues.
- Only the low 32 bits of the number after an ERR are used.
- A BOOL number other than 0 is true.
- Floats are written with at most 19 significant digits and no trailing zeros:
  0.1 is `0.1000000000000000056` and 1.0 is `1`.
- A map's pairs are written in key order. On load a later pair replaces an earlier
  one with an equal key.
- A carriage return before the newline of a string stays in the value.

**Anonymous objects.** The first reference written gives the object the next
number above every permanent object, and later references reuse it. A reference
to an invalid anonymous object is written as `-1` and loads as an invalid
anonymous object.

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
reference to an index not yet created panics the server. After the load, WAIFs
that refer to themselves through their own properties are made invalid and counted
in a log line.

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
  -2 for `any`, or an index that counts the prepositions from 0 for `with/using`.
- A property value is a tagged value, an owner line, and a permissions line
  (r 1, w 2, c 4). CLEAR marks a value inherited from the parent.
- Property values cover the object's own definitions first, in order, and then
  those of its ancestors. Only names defined on the object itself are listed.
- Parents is an OBJ when the object has one parent or none (`#-1`), and a LIST
  when it has several.
- A property name `tail` followed by a carriage return loads as five characters
  and is written back unchanged (`server/startup_propdef_trailing_cr.yaml`).
- A property defined with the name of a built-in property loads with the log
  line `DB_WARNING: Property #N.name has a reserved name`.

An anonymous object referenced only from a `last_move` value is loaded like any
other (`server/last_move_anon_checkpoint.yaml`). In a file before version 15 the
field is absent and loads as an empty map. The command-line option `--clear-move`
(`-m`) reads the field, discards it, and sets `last_move` to 0; an object from a
file before version 15 still gets the empty map. While the option is on, new
objects also get 0 and moves are not recorded.

A recycled object number has a one-line record. Toast writes it with a space
before the number, and its reader accepts it with or without the space:

```text
# 9 recycled
```

Recycled numbers above the highest valid object survive a load: `max_object()`
counts them and `create()` continues after them.

**Placement.** A permanent object takes the next number by position. The number
on its `#` line is read and ignored, so a record labelled `#9` in position 2
loads as `#2` (`server/startup_object_label_v5.yaml`). A record in an anonymous
batch is placed by its label.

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
lines; -1 ends a chain. Verb definitions and property values have the same form as
in section 4.1, and a recycled number has the same one-line record.

The number on the `#` line must be the next object number. Any other number
fails the load with `READ_DB_FILE: Bad object #I.`, where `I` is the record's
zero-based position (`server/startup_object_label_v4.yaml`).

### 4.3 Flags

| Bit | Meaning |
|---:|---|
| 0 | player |
| 1 | programmer |
| 2 | wizard |
| 3 | no effect; kept |
| 4 | `r` |
| 5 | `w` |
| 6 | no effect; kept |
| 7 | `f` |
| 8 | `a` |
| 10 | an anonymous object whose `:recycle` verb has been called and is not finished |

### 4.4 Validation

After the object records are read, the loader checks the hierarchy:

- A location, contents entry, parent, or child that names an object that does
  not exist is logged on a `VALIDATE:` line and replaced by `#-1` or removed
  from its list.
- A location, contents, parents, or children value of the wrong type fails the
  load.
- A cycle among parents or locations fails the load.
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

The verb index counts the object's verb definitions from 0. A verb whose program
was never set has a definition and no entry here. A header for an object or verb
that does not exist, or source that does not parse, fails the load.

Every program in the file, including saved activations and queued forks, is
written with one statement to a line, no indentation, and parentheses around every
operator expression inside another. An empty program is the `.` line alone. Float
literals are spelled with 15 significant digits, so a literal that needs more is
rounded by a dump and load. A literal entered as `.5` is written `0.5`.

On read, a `.` at the start of any line ends the program, and the character after
it, normally the newline, is skipped.

A call to a builtin the server does not have still loads, in verb programs,
saved activations, and queued forks alike. The parser replaces it with
`call_function("name", @args)`. The loader logs
`PARSER: Warning in #N:verb:` and then `Line L:  Unknown built-in function: name`.
`verb_code()` shows the `call_function(...)` form, and running the call raises
`{E_INVARG, "Unknown built-in function", "name"}`. `set_verb_code()` rejects the
same call (`server/startup_unknown_builtin_load.yaml`).

## 6. Task persistence

Each section has two parts: first the waiting tasks in order of start time, then
the tasks that were already due. Tasks with the same start time run in file order
after a load, queued forks before suspended tasks. The behavior of restored tasks
is described in [tasks.md](tasks.md) section 11.3.

Start times are whole seconds since 1970. A fraction above half a second is
rounded up.

A header line, program, or VM that cannot be read fails the whole load.

### 6.1 Queued fork

```text
0 <first line> <start time> <task ID>
<activation header>
<environment>
<fork body, ended by .>
```

- `<first line>` is the line of the verb on which the fork body starts. It counts
  the lines of the unparsed program, as `verb_code()` returns them. It is 1 for
  a fork that was loaded from a file and is saved again before it runs.
- The body is the unparsed fork body alone. An empty `fork ... endfork` body is the
  `.` line alone, and the empty task survives repeated dumps and restarts
  (`server/empty_fork_checkpoint_restart.yaml`). Bodies that end in a block
  statement, and bodies whose `try` has computed except codes, load and run
  completely (`server/fork_trailing_block_checkpoint_restart.yaml`,
  `server/fork_try_computed_codes_checkpoint_restart.yaml`).
- For `fork name (...)` the environment already binds `name` to the child's own
  task ID (`server/fork_variable_checkpoint_restart.yaml`).
- The thread mode in the header is always 1, whatever mode the parent had. A
  header with thread mode 0 loads, and the fork still runs in mode 1.
- On load the variables are matched by name to the newly compiled body, and line
  numbers count from `<first line>`. A restored fork that suspends and is saved
  again is written as a suspended task, and after the next load its line numbers
  count from 1.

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
resumes by raising `E_INTRPT`. A task in `read()` on the connection of the player
with whose permissions the task that calls `dump_database()` is running is not
written.

### 6.3 VM

```text
<tagged task-local value>                from version 6
<top> <root vector> <function ID> <maximum stack size>
<activations 0 through top>
```

Activation 0 is the one that started the task. `<root vector>` is the code
vector it runs: -1 for the main vector or the index of a fork body. All other
activations run the main vector. `<function ID>` is written as 0 and ignored on
load. The maximum stack size may be absent and is then 50. Before version 6 the
task-local value is an empty map.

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
error pc may be absent.

The pc must be just after an instruction that can call a verb: `CALL_VERB`,
`CALL_FUNC`, or, for a WAIF's `:_index` and `:_set_index`, `INDEX`, `PUSH_INDEX`,
or `INDEXSET`. Any other pc fails the load, and a pc below 2 crashes
the server while it loads.

The environment is:

```text
<N> variables
<name>                                   repeated N times
<tagged value>
```

It includes the built-in variables. A variable with no value is NONE.

### 6.5 Activation header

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
called on an anonymous object. Before version 11 it is also `this`, and before
version 13 the verb location in the numeric row is the one used. The first value,
the numbers -111, -7, -8, -9, and -10, and the four fixed words are ignored on
load.

Toast does not save the debug flag. The `<debug>` number is 1 even when the verb
has no `d` flag, so every task loaded from a checkpoint runs with debug on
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
number N is written as -1000 - (N + 1). `pass()` saves no continuation. An unknown
builtin name or a malformed state line fails the load.

### 6.7 Operand stack

The saved operands are the ones on the stack at the call. Their layout follows
from the compiled code ([vm.md](vm.md) sections 3 and 5):

- **A `finally` body runs above two operands**: the reason it was entered and a
  value.
- **The lower bound of a range loop** is an ordinary operand while the upper
  bound is evaluated.
- **Except codes** are operands below the CATCH marker. A task suspended inside
  a `try` or catch expression whose codes were computed keeps the computed codes
  (`server/suspended_computed_codes_checkpoint_restart.yaml`). A task suspended
  in a catch expression's handler resumes with the operands that were below the
  catch (`server/catch_handler_suspend_checkpoint_restart.yaml`).
