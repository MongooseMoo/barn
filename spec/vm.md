# MOO compiler and virtual machine

This document describes how ToastStunt compiles and runs MOO code: what
`disassemble()` shows, what costs a tick, and what a saved task depends on
([database.md](database.md) section 6).

The commit of the stock Toast oracle is recorded in
`profiles/toast/stock-wsl-testdb.json`.

## 1. Compiled program

`disassemble()` prints the language version ([database.md](database.md) section
1), the number of the first line, the main code vector, and one code vector for
each `fork` body. The fork vectors are in the order the bodies finish compiling,
so a nested body comes before the one that contains it. Each vector is printed
with its operand widths, its maximum operand-stack height, and one line per
instruction. An asterisk marks an instruction that costs a tick.

Two literals share one entry when they have the same type and are equal, with
strings compared case-sensitively.

The variable table starts with the built-in variables. At the current language
version there are 24: `NUM`, `OBJ`, `STR`, `LIST`, `ERR`, `player`, `this`,
`caller`, `verb`, `args`, `argstr`, `dobj`, `dobjstr`, `prepstr`, `iobj`,
`iobjstr`, `INT`, `FLOAT`, `MAP`, `ANON`, `WAIF`, `BOOL`, `true`, and `false`.
Variables of the program follow in order of first appearance.

### 1.1 Operand widths

Operands are big-endian. Most have a width chosen for the whole vector:

| Operand | 1 byte | 2 bytes | 4 bytes |
|---|---|---|---|
| Literal | up to 256 literals | up to 65,536 | more |
| Fork vector | up to 256 fork bodies | up to 65,536 | more |
| Variable | up to 256 references | up to 65,536 | more |
| Label | vector of up to 256 bytes | up to 65,536 bytes | longer |

The stack operand has one byte when the maximum height is at most 256, and two
bytes above that.

The literal width uses the number of entries in the program so far, not the
number this vector uses. The variable width uses the number of operands so far
that name a variable after the first 32, however few variables they name. It also
depends on the highest variable number used. The label width is the smallest with
which the vector, its labels counted at that width, is within the limit.

A verb or `eval()` program with more than 256 distinct literals compiles and runs
(`language/literal_count_boundary.yaml`), and so does a verb with 65,600 distinct
variables.

The 257th variable, number 256, does not fit in one byte, but the one-byte width
is still chosen when it is the last variable and the program has no more than 256
such operands. Its number is then stored as 0, which is `NUM`. A verb that assigns
`v1` through `v233` once each, in order, really assigns `NUM` in its last
statement, and `verb_code()` shows that statement as `NUM = 233;`. One more
variable, or one more such operand than 256, avoids this.

These have a fixed width of one byte:

- a builtin's number in `CALL_FUNC`;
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

Each instruction starts with a one-byte opcode. Opcode 145 is followed by a second
byte that names an extended opcode. The names are the ones `disassemble()` prints.

Opcodes that cost one tick:

| Group | Opcodes |
|---|---|
| Control | `IF`, `ELSEIF`, `WHILE`, `WHILE_ID`, `EXIT`, `EXIT_ID`, `FORK`, `FORK_NAMED`, `FOR_RANGE`, `FOR_LIST_1`, `FOR_LIST_2` |
| Errors | `CATCH`, `TRY_EXCEPT`, `TRY_FINALLY` |
| Properties, verbs, builtins | `PUSH_GET_PROP`, `GET_PROP`, `PUT_PROP`, `CALL_VERB`, `CALL_FUNC` |
| Indexing | `INDEX`, `RANGE`, `INDEXSET` |
| Conditional and logical | `IF_EXPR`, `AND`, `OR`, `NOT` |
| Lists | `MAKE_SINGLETON_LIST`, `CHECK_LIST_FOR_SPLICE` |
| Arithmetic | `ADD`, `SUBTRACT`, `MULTIPLY`, `DIVIDE`, `MOD`, `EXPONENT`, `NEGATE` |
| Bitwise | `BITOR`, `BITAND`, `BITXOR`, `BITSHL`, `BITSHR`, `COMPLEMENT` |
| Comparison | `EQ`, `NE`, `LT`, `LE`, `GT`, `GE`, `IN` |
| Assignment | `PUT`, `SCATTER` |

Opcodes that cost nothing:

| Group | Opcodes |
|---|---|
| Variables | `PUSH`, `PUSH_CLEAR` |
| Literals | `PUSH_LITERAL`, and `NUM` for each integer from -10 through 97 |
| Lists and maps | `MAKE_EMPTY_LIST`, `LIST_ADD_TAIL`, `LIST_APPEND`, `MAP_CREATE`, `MAP_INSERT` |
| Indexing | `FIRST`, `LAST`, `RANGESET`, `PUSH_INDEX`, `PUT_TEMP`, `PUSH_TEMP` |
| Errors | `PUSH_LABEL`, `END_CATCH`, `END_EXCEPT`, `END_FINALLY`, `CONTINUE` |
| Control | `JUMP`, `RETURN`, `RETURN 0`, `DONE`, `POP` |

`PUT`, `PUSH`, and `PUSH_CLEAR` address the first 32 variables in the opcode
itself. Variables after that take a variable operand.

`PUSH_CLEAR` pushes a variable and leaves it without a value. The compiler uses
it where the same straight run of code later overwrites the variable, or ends
the verb, before reading it. A variable cleared this way is missing from the
variables shown in a stack list while the activation waits in a call. With the
compile option `BYTECODE_REDUCE_REF` (defined by default) undefined, the compiler
uses `PUSH` instead.

Every `break` and `continue` compiles to `EXIT`, or to `EXIT_ID` when it names a
loop.

**Charging.** Before an opcode that costs a tick runs, the interpreter takes one
from the remaining ticks. If none are left, the task is aborted for ticks. The
opcode does not run, so a limit of N allows N - 1 charged opcodes. After those,
opcodes that cost nothing still run. A task whose time has run out is aborted for
seconds at the next opcode that costs a tick. Limits and their defaults are in
[tasks.md](tasks.md) section 4.

## 3. Code for statements and expressions

Operands are evaluated left to right and pushed. These layouts matter because a
suspended task saves its operand stack and its position in the code.

| Source | Code |
|---|---|
| Expression statement | the expression, `POP` |
| `while` | condition, `WHILE end`, body, `JUMP` to the condition |
| `for x in [a..b]` | `a`, `b`, `FOR_RANGE x end`, body, `JUMP` to `FOR_RANGE` |
| `for x in (c)` | `c`, `PUSH_LITERAL` of no value, `FOR_LIST_1 x end`, body, `JUMP` to `FOR_LIST_1` |
| `for x, k in (c)` | the same with `FOR_LIST_2 x k end` |
| `fork (d)` | `d`, `FORK f`; with a name, `FORK_NAMED f name` |
| `try` ... `except` | for each clause its codes and `PUSH_LABEL handler`; `TRY_EXCEPT n`, body, `END_EXCEPT done`; then each handler |
| `try` ... `finally` | `TRY_FINALLY handler`, body, `END_FINALLY`; handler body, `CONTINUE` |
| `` `e ! codes => d' `` | codes, `PUSH_LABEL handler`, `CATCH`, `e`, `END_CATCH done`; handler: `POP`, `d` |
| `` `e ! codes' `` | the same, with handler `NUM 1`, `INDEX` |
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
  string, or the key of a map's next pair. A loop over a map that is restored from
  a checkpoint goes on at that key.
- A program ends with `DONE`, which returns 0.

## 4. Stack depth

Each verb call and each `eval()` adds one activation to the task. A task can have
as many as `$server_options.max_stack_depth`, and 50 when that is unset or lower.
A suspended task keeps the value it started with.

## 5. Errors and unwinding

Unwinding for a raise, an uncaught error, a return, or a loop exit stops at each
enclosing `finally` and runs its body. The body runs above two operands, the
reason and a value:

| Number | Reason | Value |
|---:|---|---|
| 0 | the guarded code ended normally | 0 |
| 1 | a raised error that has a handler | the exception |
| 2 | an uncaught error | 0 |
| 3 | `return` | the returned value |
| 5 | `break` or `continue` | `{stack height, pc}` of the destination |

`CONTINUE` at the end of the body resumes unwinding for the same reason, or goes
on with the next statement for reason 0. If the body itself returns, raises, or
leaves a loop, that replaces the original reason.

A task that suspends in a `finally` body during an uncaught error ends without
calling `#0:handle_uncaught_error`, also when it is restored from a checkpoint in
between.

A task that runs out of ticks in the `:recycle` verb called by `recycle()` still
recycles the object, without calling `:exitfunc` on its location.
