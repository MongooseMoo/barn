# MOO Error Codes Specification

## Overview

ToastStunt has 19 error codes (`structures.h` `enum error`). Each error has a numeric value, a symbolic name, a default message, and specific conditions that trigger it.

---

## 1. Error Code Table

The default message is the text Toast's `unparse_error()` (`unparse.cc`) gives
the error; it is the second element of a caught error when no more specific
message was supplied (for example, scatter E_ARGS reports `Incorrect number of
arguments`; conformance `language/scatter_error_messages.yaml`).

| Code | Name | Value | Category | Default message |
|------|------|-------|----------|-----------------|
| E_NONE | No error | 0 | Success | `No error` |
| E_TYPE | Type mismatch | 1 | Type | `Type mismatch` |
| E_DIV | Division by zero | 2 | Arithmetic | `Division by zero` |
| E_PERM | Permission denied | 3 | Security | `Permission denied` |
| E_PROPNF | Property not found | 4 | Object | `Property not found` |
| E_VERBNF | Verb not found | 5 | Object | `Verb not found` |
| E_VARNF | Variable not found | 6 | Runtime | `Variable not found` |
| E_INVIND | Invalid indirection | 7 | Object | `Invalid indirection` |
| E_RECMOVE | Recursive move | 8 | Object | `Recursive move` |
| E_MAXREC | Too many verb calls | 9 | Runtime | `Too many verb calls` |
| E_RANGE | Range error | 10 | Collection | `Range error` |
| E_ARGS | Wrong argument count | 11 | Call | `Incorrect number of arguments` |
| E_NACC | Move refused by destination | 12 | Security | `Move refused by destination` |
| E_INVARG | Invalid argument | 13 | Call | `Invalid argument` |
| E_QUOTA | Resource limit exceeded | 14 | Resource | `Resource limit exceeded` |
| E_FLOAT | Float error | 15 | Arithmetic | `Floating-point arithmetic error` |
| E_FILE | File error | 16 | I/O | `File error` |
| E_EXEC | Exec error | 17 | I/O | `Exec error` |
| E_INTRPT | Interrupted | 18 | Task | `Interrupted` |

The server supplies a more specific message, and often a value, for these errors
(`execute.cc`, `functions.cc` `call_bi_func`); the value is 0 where none is
given:

| Error | Message | Value |
|-------|---------|-------|
| Wrong operand type | `Type mismatch (expected list; got string)` | `{{expected type codes}, actual type code}` |
| Wrong builtin argument type | `Type mismatch (args[2] of raise() expected string; got integer)` | 0 |
| Wrong number of builtin arguments | `Incorrect number of arguments (expected 1; got 0)`; a range prints as `expected 1-3`, and a builtin with no maximum as `expected 1--1` | 0 |
| Missing property | `Property not found: #0.nosuch` | `{#0, "nosuch"}` |
| Missing verb | `Verb not found: #0:nosuch()` | `{#0, "nosuch"}` |
| Unset variable | `Variable not found: x` | `{#-1, "x"}` |

Some operations raise E_TYPE with only the default message, for example
`{1}["a"]` and `length(5)`.

**Error names in source** are keywords matched in any letter case, as whole
identifiers only: `e_type` and `E_Type` are `E_TYPE`, while `E_TYPEx` and
`E_IN3ARG` are ordinary variables (grammar.md Section 9.1; conformance
`language/error_name_case.yaml`).

---

## 2. Detailed Error Specifications

### 2.1 E_NONE (0) - No Error

**Description:** An ordinary error value that names success. The operators never
raise it, but `raise(E_NONE)` does, and it can be caught like any other error.
`sqlite_open()` raises it when `sqlite3_open` fails (builtins/sqlite.md).

---

### 2.2 E_TYPE (1) - Type Mismatch

**Description:** An operation received the wrong type of value.

| Context | Example | Trigger |
|---------|---------|---------|
| Arithmetic | `"a" + 1`, `{} - 1` | Operand types do not fit the operator |
| Arithmetic | `1 + 1.5`, `1e308 * 10` | INT mixed with FLOAT |
| Bitwise | `1.5 \|. 2` | FLOAT operand |
| Comparison | `"a" < 1`, `1 < 1.5` | `<`, `<=`, `>`, `>=` between different types |
| Comparison | `{} < {}` | Lists and maps have no order |
| Index | `{1, 2}["k"]` | Non-INT index into a list or string |
| Map key | `[{1} -> 2]` | LIST or MAP as a key |
| Property | `(5).name` | Property of a value that is not an object or waif |
| Verb call | `"str":verb()` | Value has no prototype object (`#0.str_proto` and the like) |
| Loop | `for x in (5)`, `for i in [1..#5]` | Wrong collection or bound type |
| Fork | `fork ("x")` | Delay not INT or FLOAT |
| Scatter | `{a} = "x"` | Right side not a list |
| Builtin | `length(42)` | Wrong argument type |

`123.name` without parentheses is a syntax error.

---

### 2.3 E_DIV (2) - Division by Zero

| Operation | Example |
|-----------|---------|
| INT division and modulo | `5 / 0`, `5 % 0` |
| FLOAT division and modulo | `5.0 / 0.0`, `5.0 % 0.0`, `0.0 / 0.0` |
| INT zero to a negative power | `0 ^ -1` |

---

### 2.4 E_PERM (3) - Permission Denied

**Description:** The permissions the verb runs with (its programmer, or the
object named by `set_task_perms()`) do not allow the operation.

| Context | Condition |
|---------|-----------|
| Property read | Property lacks `r`; caller is neither its owner nor a wizard |
| Property write | Property lacks `w`; caller is neither its owner nor a wizard |
| Built-in property write | For example `.name` by someone other than the object's owner or a wizard, or `.wizard` by a non-wizard |
| `create()`, `chparent()` | Parent lacks the `f` flag and is not owned by the caller |
| `recycle()`, `move()` | Object not owned by the caller |
| Adding or changing verbs and properties | Object, verb or property neither owned by the caller nor writable |
| `eval()`, `set_verb_code()` | Caller is not a programmer |
| `set_task_perms()` | Non-wizard naming another object |
| Wizard-only builtins | `shutdown()`, `exec()`, `file_open()` and others |
| Protected builtins | `$server_options.protect_NAME` is true, no `#0:bf_NAME` verb exists, the caller is not `#0` and the programmer is not a wizard |

Wizards pass all of these checks. Calling a verb that lacks the `x` flag raises
E_VERBNF, not E_PERM.

---

### 2.5 E_PROPNF (4) - Property Not Found

| Context | Example |
|---------|---------|
| Property read | `obj.nonexistent` |
| Property write | `obj.nonexistent = 1`; assignment never creates a property |
| Property builtins | `property_info(obj, "missing")`, `delete_property(obj, "missing")` |

Reading and writing search the object and its ancestors.

---

### 2.6 E_VERBNF (5) - Verb Not Found

| Context | Example |
|---------|---------|
| Verb call | `obj:nonexistent()` |
| Verb call | The matching verbs all lack the `x` flag |
| `pass()` | No ancestor defines the verb |
| Verb builtins | `verb_info(obj, "missing")`, `verb_code(obj, "missing")` |

A verb call searches the object and its ancestors. The verb builtins look only
at the object itself.

---

### 2.7 E_VARNF (6) - Variable Not Found

**Description:** A variable was read before it was assigned. This is always a
run-time error; a program that reads a variable it never assigns compiles.

| Context | Example |
|---------|---------|
| Variable read | `return undefined_var;` |
| Indexed assignment | `x[1] = 5;` when `x` is unset |
| Optional scatter target | `{a, ?b} = {1}; return b;` when `b` was unset |
| `eval()` | `eval("return undefined_var;")` raises E_VARNF in the caller |

---

### 2.8 E_INVIND (7) - Invalid Indirection

**Description:** A property or verb was looked up on an invalid object (never
created, recycled, or negative).

| Context | Example |
|---------|---------|
| Property access | `#99999.name`, `#-1.name` |
| Verb call | `#99999:verb()`, unless `#0.obj_proto` is a valid object, which then receives the call |
| `pass()` | The object that defines the running verb has no parent |
| Waif | Property access when the waif's class is invalid |
| Some builtins | `object_bytes(#99999)`, `locations(#99999)`, `owned_objects(#99999)` |

Most builtins raise E_INVARG for an invalid object, among them `parent()`,
`children()`, `properties()` and `move()`. `valid(#99999)` returns 0.

---

### 2.9 E_RECMOVE (8) - Recursive Move

| Context | Example |
|---------|---------|
| `move()` | Into itself, or into an object that it contains at any depth |
| `chparent()`, `chparents()` | To itself or to one of its descendants |
| Waif property write | The new value is, or contains, the waif itself |

---

### 2.10 E_MAXREC (9) - Too Many Verb Calls

**Description:** A verb call, `pass()` or `eval()` would exceed the task's
maximum stack depth. The limit is `$server_options.max_stack_depth`; the default
is 50 (`DEFAULT_MAX_STACK_DEPTH`), and a smaller setting has no effect. A change
applies to tasks that start after `load_server_options()`, not to the running one.

`pcre_match()` raises it with the message "Too many iterations of matching loop:
N" when a global match passes `$server_options.pcre_match_max_iterations`.

---

### 2.11 E_RANGE (10) - Range Error

| Context | Example |
|---------|---------|
| List or string index | `{1, 2, 3}[0]`, `{1, 2, 3}[4]`, `"abc"[0]` |
| Range | `{1, 2, 3}[1..5]`, `{1, 2, 3}[0..2]` |
| Map lookup | `["a" -> 1]["b"]` |
| `^` or `$` on an empty map | `[][$]` |
| Indexed assignment | `x = {}; x[1] = 5;` |
| Builtins | `listdelete({}, 1)`, `listset({1}, 2, 5)`, `mapdelete([1 -> 2], 3)` |

A range whose end is before its start is empty, not an error:
`{1, 2, 3}[5..3]` is `{}`. `random(0)` and `random(-1)` raise E_INVARG.

---

### 2.12 E_ARGS (11) - Incorrect Number of Arguments

| Context | Example |
|---------|---------|
| Builtin, too few or too many | `length()`, `length("a", "b")` |
| Scatter assignment | `{a, b} = {1}`, `{a} = {1, 2}` |

Verbs have no declared argument count. A verb call never raises E_ARGS itself;
the scatter on `args` inside the verb does.

---

### 2.13 E_NACC (12) - Move Refused by Destination

| Context | Condition |
|---------|-----------|
| `move()` | The programmer is not a wizard and the destination's `:accept` verb returned a false value or does not exist (`objects.cc` `do_move`) |
| `memory_usage()` | `/proc/self/statm` cannot be parsed (`server.cc`) |

---

### 2.14 E_INVARG (13) - Invalid Argument

**Description:** An argument has the right type but not an acceptable value.

| Context | Example |
|---------|---------|
| Invalid object | `parent(#99999)`, `create(#99999)` |
| Fork delay | `fork (-1)` |
| Shift count | `1 << 65`, or a negative count |
| String element assignment | `s[1] = "ab"`; the new value must be one character |
| File mode | `file_open(path, "r")` |
| Parsing | `parse_json("not json")` |
| Math domain | `sqrt(-1.0)`, `asin(2.0)`, `acos(1.5)` |
| `random()` | `random(0)` |
| `exec()` | `exec({"no_such_program"})`, message "Does not exist" |

`create(#-1)` is valid: it makes an object without a parent.

---

### 2.15 E_QUOTA (14) - Resource Limit Exceeded

| Context | Condition |
|---------|-----------|
| `fork`, `suspend()` | The programmer has `queued_task_limit` queued tasks (tasks.md) |
| String, list and map building | The result would exceed `$server_options.max_string_concat`, `max_list_value_bytes` or `max_map_value_bytes`, and `$server_options.max_concat_catchable` is true. When it is false, the default, the task is aborted as out of seconds instead |
| `file_open()` | Too many files open |
| `sqlite_open()` | Too many connections open |
| `exec()` | 256 processes already running (`EXEC_MAX_PROCESSES`) |
| Builtins run in background threads | `$server_options.max_background_threads` (default 20) calls are already queued |
| `listen()` | The address cannot be bound |
| `create()`, `recreate()` | The owner's `ownership_quota` is used up; only in a server compiled with `OWNERSHIP_QUOTA`, which is off by default |

---

### 2.16 E_FLOAT (15) - Floating-Point Arithmetic Error

**Description:** The result of a FLOAT operation is not a finite number. Infinity
and NaN are never returned by arithmetic.

| Context | Example |
|---------|---------|
| Overflow | `1e308 * 10.0`, `2.0 ^ 5000`, `exp(1000.0)` |
| Undefined result | `-8.0 ^ 0.5` |
| Infinite result | `0.0 ^ -1`, `log(0.0)` |

`0.0 / 0.0` raises E_DIV, and `asin(2.0)` raises E_INVARG.

---

### 2.17 E_FILE (16) - File Error

**Description:** A file operation failed in the operating system. The message is
the system's error text, and the value names the builtin: `file_open("missing.txt",
"r-tn")` raises `{E_FILE, "No such file or directory", "file_open"}`. See
builtins/fileio.md. `memory_usage()` raises it when `/proc/self/statm` cannot be
read.

---

### 2.18 E_EXEC (17) - Exec Error

**Description:** `exec()` could not create the process or its pipes, or could not
write the given input to it, for example because the input does not fit in the
pipe and the program has not read it (`exec.cc` `exec_waiter_suspender`). A missing
program raises E_INVARG. There is no time limit.

---

### 2.19 E_INTRPT (18) - Interrupted

| Context | Behavior |
|---------|----------|
| Interrupted task restored from a database | A task that was waiting in `read()`, `read_http()`, `exec()` or a background thread when the database was written resumes after the restart, and the call raises `E_INTRPT` (`tasks.cc` `write_task_queue`, `read_task_queue`; `execute.cc` `resume_from_previous_vm`) |
| `curl()` aborted by server shutdown | Returns an `E_INTRPT` error map, "Transfer aborted: server is shutting down" (`curl.cc`) |

---

## 3. Error Handling

### 3.0 Raising Versus Returning

Whether an error raised by an operation unwinds the task depends on the
running verb's `d` (debug) flag. In a verb with the flag, the error is raised:
it propagates to the nearest matching handler or aborts the task. In a verb
without the flag, the error code is pushed as the value of the failing
operation and execution continues with the next operation (Toast
`execute.cc` `PUSH_ERROR` / `RAISE_ERROR`, gated on the activation's `debug`
field set from `VF_DEBUG`).

Only the failing operation is replaced; the surrounding expression is intact.
In a non-debug verb, `return {99, this.no_such_prop["k"], 77};` returns
`{99, E_TYPE, 77}`: the missing property yields `E_PROPNF` as a value, indexing
that error value yields `E_TYPE`, and the list is still built. A caller of that
verb receives the list as an ordinary return value (conformance
`language/nondebug_keyed_property_error.yaml`).

Further consequences in a non-debug verb:
- `try`/`except` and catch expressions do not see the verb's own errors:
  `` `1/0 ! ANY => 5' `` is `E_DIV`, not 5.
- `raise()` and other builtins return the error code as their value.
- A `for` loop over a wrong type, and a `fork` with a bad delay, are skipped.
- A failed scatter assigns nothing. A failed indexed assignment puts the error in
  the variable: after `x = {1}; y = (x[5] = 3);`, `x` is `E_RANGE` and `y` is 3.
- An error raised in a verb that has the flag still propagates through the
  non-debug verb that called it, and can be caught there.

Code run by `eval()` always has the flag on.

### 3.1 Try/Except

```moo
try
  this:risky_operation();
except e (E_TYPE, E_RANGE)
  /* e is {code, message, value, traceback} */
except (ANY)
  /* every other error */
endtry
```

See statements.md Section 9.

### 3.2 Catch Expression

```moo
result = `this:risky() ! E_TYPE => default_value';
```

Without `=> default_value` the result is the error code. See operators.md.

### 3.3 Error Propagation

A raised error goes to the innermost handler whose codes contain it, in the
running verb first and then in its callers. Finally blocks between the error and
the handler run first, innermost first. If there is no handler, all pending
finally blocks run and the task is aborted:

1. `#0:handle_uncaught_error(code, message, value, stack, traceback)` is called.
   `traceback` is the printed text below as a list of strings.
2. If that verb does not exist, or returns a false value, the traceback is
   printed to the task's player.

A task that runs out of ticks or seconds cannot catch that, and its finally
blocks do not run. `#0:handle_task_timeout("ticks" or "seconds", stack,
traceback)` is called in the same way. tasks.md Sections 10.3 and 12 describe
both hooks.

### 3.4 Caught Errors and Stack Frames

The `except` variable is `{code, message, value, traceback}`. `traceback` is a
list of frames, from the frame where the error was raised to the frame that
handles it; the `stack` argument of the hooks has the same form and covers the
whole stack (`execute.cc` `make_stack_list`).

- A verb frame is `{this, verb name, programmer, verb location, player, line}`.
- A builtin that called a verb or `eval()` has its own frame, `{#-1, builtin
  name, #-1, #-1, player, n}`, where `n` is an internal position, not a line.
- If `$server_options.include_rt_vars` is true (default false), each frame has a
  seventh element, a map of the frame's variables.

Line numbers refer to the program as `verb_code()` lists it, which can differ
from the text that was compiled (conformance
`language/traceback_line_numbering.yaml`).

The printed form has one line per frame (`execute.cc` `print_error_backtrace`):

```
#15:inner, line 2:  Division by zero
... called from #-1:Input to EVAL (this == #-1), line 1
... called from built-in function eval()
... called from #16:mid (this == #16), line 1
... called from #12:test (this == #12), line 2
(End of traceback)
```

`(this == X)` is printed when `this` equals the object that defines the verb.
Code run by `eval()` appears as the verb `Input to EVAL` on `#-1`. Aborted tasks
use the same form with the message `Task ran out of ticks` or `Task ran out of
seconds`.

### 3.5 Raising Errors

`raise(code [, message [, value]])` raises any value as an error, not only ERR
values: `raise("foo")` is caught by `except ("foo")`. The default message is
`tostr(code)` and the default value is 0. See builtins/tasks.md.
