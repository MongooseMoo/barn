# MOO compiler and virtual machine

This document describes how ToastStunt compiles and runs MOO code. It covers
what MOO code can observe (limits, tick charges, error unwinding, suspension,
`disassemble()` output) and what a saved task depends on
([database.md](database.md) section 6).

The source files are:

- `src/parser.y`: parses source into a syntax tree;
- `src/code_gen.cc`: compiles the tree;
- `src/include/program.h` and `src/program.cc`: the compiled program;
- `src/include/opcode.h`: opcode numbers and which opcodes cost a tick;
- `src/include/execute.h` and `src/execute.cc`: activations, the interpreter
  loop, errors, limits, and suspension;
- `src/eval_env.cc` and `src/sym_table.cc`: the built-in variables;
- `src/decompile.cc` and `src/unparse.cc`: bytecode back to source; and
- `src/disassemble.cc`: `disassemble()`.

The commit of the stock Toast oracle is recorded in
`profiles/toast/stock-wsl-testdb.json`.

## 1. Compiled program

A `Program` has:

- a language version ([database.md](database.md) section 1);
- the number of its first line, 1 except in a queued fork restored from a
  checkpoint;
- a main code vector;
- one code vector for each `fork` body, in the order the bodies finish compiling,
  so a nested body comes before the one that contains it;
- one table of literals; and
- one table of variable names.

The main vector and all fork vectors share the literals and the variable names.
Two literals share one entry when they have the same type and are equal, with
strings compared case-sensitively.

The variable table starts with the built-in variables. At the current language
version there are 24: `NUM`, `OBJ`, `STR`, `LIST`, `ERR`, `player`, `this`,
`caller`, `verb`, `args`, `argstr`, `dobj`, `dobjstr`, `prepstr`, `iobj`,
`iobjstr`, `INT`, `FLOAT`, `MAP`, `ANON`, `WAIF`, `BOOL`, `true`, and `false`.
Variables of the program follow in order of first appearance.

A code vector records its maximum operand-stack height. The stack of an
activation is allocated at that size.

### 1.1 Operand widths

Operands are big-endian. Most have a width chosen for the whole vector
(`ref_size()` and `stmt_to_code()` in `code_gen.cc`):

| Operand | 1 byte | 2 bytes | 4 bytes |
|---|---|---|---|
| Literal or fork vector | up to 256 entries | up to 65,536 | more |
| Variable | up to 256 references | up to 65,536 | more |
| Stack height | maximum height up to 256 | up to 65,536 | more |
| Label | vector of up to 256 bytes | up to 65,536 bytes | longer |

The literal and fork widths use the number of entries in the program so far, not
the number this vector uses. The variable width uses the number of operands so
far that name a variable after the first 32, however few variables they name
(`total_var_refs`). It also depends on the highest variable number used. The
label width is chosen after the others, from the size the vector has with
one-byte labels; the two-byte limit also counts one extra byte for each label.

There is no limit on the number of literals, variables, or fork vectors. A verb
or `eval()` program with more than 256 distinct literals compiles and runs
(`language/literal_count_boundary.yaml`), and so does a verb with 65,600 distinct
variables.

The 257th variable, number 256, does not fit in one byte, but the one-byte width
is still chosen when it is the last variable and the program has no more than 256
such operands. Its number is then stored as 0, which is `NUM`. A verb that assigns
`v1` through `v233` once each, in order, really assigns `NUM` in its last
statement, and `verb_code()` shows that statement as `NUM = 233;`. One more
variable, or enough more operands, avoids this.

These have a fixed width of one byte:

- a builtin's number in `CALL_FUNC`, so there are at most 256 builtins;
- the clause count of `TRY_EXCEPT`; and
- the three counts of `SCATTER` (targets, required targets, and the position of
  the `@` target). A scattering assignment with more than 255 targets is a
  compile error, `Too many targets in scattering assignment.`

The parser refuses the 257th `except` clause of one statement with
`Too many EXCEPT clauses (max. 255)`. A statement with exactly 256 clauses is
accepted but its count is stored as 0. Decompiling such a program panics the
server with `EXCEPTS end in wrong place in DECOMPILE!`. Listing the verb, an
error raised in it, and a database dump all decompile it.

## 2. Opcodes and ticks

Each instruction starts with a one-byte opcode. `EXTENDED` is followed by a
second byte naming an extended opcode. The names below are the ones in
`opcode.h`; `disassemble()` prints slightly different names.

Ordinary opcodes that cost one tick:

| Group | Opcodes |
|---|---|
| Control | `IF`, `WHILE`, `EIF`, `FORK`, `FORK_WITH_ID`, `FOR_RANGE` |
| Properties, verbs, builtins | `PUSH_GET_PROP`, `GET_PROP`, `PUT_PROP`, `CALL_VERB`, `BI_FUNC_CALL` |
| Indexing | `REF`, `RANGE_REF`, `INDEXSET` |
| Conditional and logical | `IF_QUES`, `AND`, `OR`, `NOT` |
| Argument lists | `MAKE_SINGLETON_LIST`, `CHECK_LIST_FOR_SPLICE` |
| Arithmetic | `MULT`, `DIV`, `MOD`, `ADD`, `MINUS`, `UNARY_MINUS` |
| Comparison | `EQ`, `NE`, `LT`, `LE`, `GT`, `GE`, `IN` |
| Assignment | `PUT_0` through `PUT_31`, `G_PUT` |

Ordinary opcodes that cost nothing:

| Group | Opcodes |
|---|---|
| Variables | `PUSH_0` through `PUSH_31`, `G_PUSH`, `PUSH_CLEAR_0` through `PUSH_CLEAR_31`, `G_PUSH_CLEAR` |
| Literals | `IMM`, and one opcode for each integer from -10 through 97 |
| Lists and maps | `MAKE_EMPTY_LIST`, `LIST_ADD_TAIL`, `LIST_APPEND`, `MAP_CREATE`, `MAP_INSERT` |
| Indexed assignment | `PUSH_REF`, `PUT_TEMP`, `PUSH_TEMP` |
| Control | `JUMP`, `RETURN`, `RETURN0`, `DONE`, `POP` |

Extended opcodes that cost one tick: `CATCH`, `TRY_EXCEPT`, `TRY_FINALLY`,
`WHILE_ID`, `EXIT`, `EXIT_ID`, `SCATTER`, `EXP`, `FOR_LIST_1`, `FOR_LIST_2`,
`BITOR`, `BITAND`, `BITXOR`, `BITSHL`, `BITSHR`, and `COMPLEMENT`.

Extended opcodes that cost nothing: `RANGESET`, `FIRST`, `LAST`, `PUSH_LABEL`,
`END_CATCH`, `END_EXCEPT`, `END_FINALLY`, and `CONTINUE`.

`FOR_LIST` and the extended opcode `LENGTH` are retired: they keep their numbers
and the compiler does not use them.

The numbered forms of `PUT`, `PUSH`, and `PUSH_CLEAR` address the first 32
variables in one byte. Variables after that use the `G_` form and a variable
operand.

`PUSH_CLEAR` pushes a variable and leaves it without a value. The compiler uses
it where the same straight run of code later overwrites the variable, or ends
the verb, before reading it. A variable cleared this way is missing from the
variables shown in a stack list while the activation waits in a call. The
compile option `BYTECODE_REDUCE_REF` (defined by default) turns this on.

Every `break` and `continue` compiles to `EXIT`, or to `EXIT_ID` when it names a
loop. Both unwind the operand stack to the loop's height first, which runs any
`finally` bodies between the statement and the loop.

**Charging.** Before an opcode that costs a tick runs, the interpreter takes one
from the remaining ticks. If none are left, the task is aborted for ticks.
Otherwise, if its time has run out, it is aborted for seconds. The opcode does
not run in either case, so a limit of N allows N - 1 charged opcodes. Code that
runs only free opcodes is never interrupted, but every loop contains a charged
one. The charge for each MOO construct is pinned by `vm/tick_accounting.yaml`.
Limits and their defaults are in [tasks.md](tasks.md) section 4.

## 3. Code for statements and expressions

Operands are evaluated left to right and pushed. These layouts matter because a
suspended task saves its operand stack and its position in the code.

| Source | Code |
|---|---|
| Expression statement | the expression, `POP` |
| `while` | condition, `WHILE end`, body, `JUMP` to the condition |
| `for x in [a..b]` | `a`, `b`, `FOR_RANGE x end`, body, `JUMP` to `FOR_RANGE` |
| `for x in (c)` | `c`, `IMM` of no value, `FOR_LIST_1 x end`, body, `JUMP` to `FOR_LIST_1` |
| `for x, k in (c)` | the same with `FOR_LIST_2 x k end` |
| `fork (d)` | `d`, `FORK f`; with a name, `FORK_WITH_ID f name` |
| `try` ... `except` | for each clause its codes and `PUSH_LABEL handler`; `TRY_EXCEPT n`, body, `END_EXCEPT done`; then each handler |
| `try` ... `finally` | `TRY_FINALLY handler`, body, `END_FINALLY`; handler body, `CONTINUE` |
| `` `e ! codes => d' `` | codes, `PUSH_LABEL handler`, `CATCH`, `e`, `END_CATCH done`; handler: `POP`, `d` |
| `` `e ! codes' `` | the same, with handler `1`, `REF` |
| `a[i] = v` | `a`, `i`, `v`, `PUT_TEMP`, `INDEXSET`, `PUT a`, `POP`, `PUSH_TEMP` |
| `a[i..j] = v` | the same with `i`, `j` and `RANGESET` |
| Map literal | `MAP_CREATE`, then for each pair the value, the key, and `MAP_INSERT` |

- The codes of an `except` or catch are a list, or the integer 0 for `ANY`. They
  are evaluated once, before the guarded code.
- An `except` handler starts with the exception on the stack and stores it in the
  named variable or discards it.
- In a map literal the value of each pair is evaluated before its key.
- The operand below the top in a collection loop is the collection. The top one
  is the position: no value at the start, then the next index of a list or
  string, or an iterator over a map. A loop over a map that is restored from a
  checkpoint finds its place again by key.
- A program ends with `DONE`, which returns 0.

`disassemble()` prints the language version, the first line number, and each
vector with its operand widths, its maximum stack size, and one line per
instruction. An asterisk marks an instruction that costs a tick.

## 4. Activations

The stack of a task is an array of activations, numbered from 0. Each holds
(`activation` in `execute.h`):

- the program, its variables, and its operand stack;
- the pc, and the error pc, which is the start of the instruction being run and
  gives the line number in tracebacks;
- a temporary value, used by indexed assignment;
- `this`, the player, the programmer, the receiver's object number, and the
  object the verb is defined on;
- the verb name as called and all names of the verb;
- the debug flag and the thread mode; and
- the number, pc, and data of the builtin that made the call, when a builtin did.

**Builtins that call MOO code.** A builtin such as `move()` or `eval()` returns
to the interpreter after pushing an activation. Its number, pc, and data are
kept on the pushed activation. When that activation returns, the builtin is
called again with the returned value and the saved pc. A builtin can suspend the
task or end it in the same way.

**Depth.** A task can have as many activations as the maximum stack size. That is
`$server_options.max_stack_depth`, with `DEFAULT_MAX_STACK_DEPTH` (50) as both
the default and the minimum. It is read when a task starts, and a suspended task
keeps the value it had. A verb call or `eval()` that would exceed it raises
`E_MAXREC`.

**Debug flag.** When the verb of an activation has no `d` flag, an error in an
opcode or builtin becomes the value of the expression instead of being raised.

**Starting values.** Variables of the program start with no value, and reading
one raises `E_VARNF`. An `eval()` activation has `this`, `dobj`, and `iobj`
`#-1`, the string variables empty, `caller` the `this` of the calling activation,
the debug flag on, an empty verb name, and the default thread mode. Its full verb
name is `Input to EVAL`.

## 5. Errors and unwinding

`TRY_EXCEPT` and `CATCH` leave a marker on the operand stack above the codes and
labels. `TRY_FINALLY` leaves a marker with the handler's label. `unwind_stack()`
in `execute.cc` looks for these markers from the top operand down, and then in
each calling activation.

**Raising.** `raise_error()` first looks through all activations for a clause
that accepts the error code.

- If one exists, the stack is unwound to it. The handler receives
  `{code, message, value, traceback}`. The traceback runs from the activation
  that raised the error to the one with the handler. The first matching clause
  wins.
- If none exists, the error is uncaught. The arguments for
  `#0:handle_uncaught_error`, which are those four values for the whole stack
  and a formatted traceback, are set aside before the stack is unwound.

**`finally`.** Unwinding for a raise, an uncaught error, a return, or a loop exit
stops at each `finally` marker and runs its body. The body runs above two
operands, the reason and a value:

| Number | Reason | Value |
|---:|---|---|
| 0 | the guarded code ended normally | 0 |
| 1 | a raised error that has a handler | the exception |
| 2 | an uncaught error | 0 |
| 3 | `return` | the returned value |
| 4 | abort | never reaches a `finally` body |
| 5 | `break` or `continue` | `{stack height, pc}` of the destination |

`CONTINUE` at the end of the body resumes unwinding for the same reason, or goes
on with the next statement for reason 0. If the body itself returns, raises, or
leaves a loop, that replaces the original reason.

A task that runs out of ticks or seconds, or is killed, is aborted: no
`except`, catch expression, or `finally` body runs.

**Through a builtin.** When an error or abort unwinds past an activation that a
builtin called, the builtin is called again with 0 so that it can finish its
work. Any verb it then calls is not run, and its own errors are discarded. A
`recycle()` whose `:recycle` verb raises or runs out of ticks therefore still
recycles the object, without calling `:exitfunc` on its location.

## 6. Suspension

A builtin that suspends the task hands over the whole stack: the activations,
the maximum stack size, the task-local value, and the vector that activation 0
runs. On resumption the value is pushed as the result of the call, or, when it is
an error, is raised there. A resumed task gets a new background allowance of
ticks and seconds.

The set-aside arguments for `#0:handle_uncaught_error` are not part of the stack.
They are cleared whenever a task starts or resumes, so a task that suspends in a
`finally` body during an uncaught error ends without calling the handler.

A forked task starts with one activation that runs the fork vector with a copy of
the parent's variables. When the `fork` statement has a name, that variable holds
the new task's ID in both tasks.

[database.md](database.md) section 6 gives the saved form of each of these.

## 7. Verification boundary

Language, tick, error, and persistence behavior is checked with the managed
conformance suite against the Toast oracle. Tests of any other compiler or VM do
not establish Toast's behavior.
