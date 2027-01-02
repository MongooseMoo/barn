# MOO Error Codes Specification

## Overview

The error values of ToastStunt are numbered 0 to 18.

---

## 1. Error Code Table

`toint()` gives an error's value and `tostr()` its default message. The default
message is also the second element of a caught error when the operation supplied no
other message.

| Code | Value | Default message |
|------|-------|-----------------|
| E_NONE | 0 | `No error` |
| E_TYPE | 1 | `Type mismatch` |
| E_DIV | 2 | `Division by zero` |
| E_PERM | 3 | `Permission denied` |
| E_PROPNF | 4 | `Property not found` |
| E_VERBNF | 5 | `Verb not found` |
| E_VARNF | 6 | `Variable not found` |
| E_INVIND | 7 | `Invalid indirection` |
| E_RECMOVE | 8 | `Recursive move` |
| E_MAXREC | 9 | `Too many verb calls` |
| E_RANGE | 10 | `Range error` |
| E_ARGS | 11 | `Incorrect number of arguments` |
| E_NACC | 12 | `Move refused by destination` |
| E_INVARG | 13 | `Invalid argument` |
| E_QUOTA | 14 | `Resource limit exceeded` |
| E_FLOAT | 15 | `Floating-point arithmetic error` |
| E_FILE | 16 | `File error` |
| E_EXEC | 17 | `Exec error` |
| E_INTRPT | 18 | `Interrupted` |

These errors have a more specific message, and some have a value:

| Error | Message | Value |
|-------|---------|-------|
| Wrong operand type | `Type mismatch (expected list; got string)` | `{{expected type codes}, actual type code}` |
| Wrong builtin argument type | `Type mismatch (args[2] of raise() expected string; got integer)` | 0 |
| Wrong number of builtin arguments | `Incorrect number of arguments (expected 1; got 0)`; a range prints as `expected 1-3`, and a builtin with no maximum as `expected 1--1` | 0 |
| Missing property | `Property not found: #0.nosuch` | `{#0, "nosuch"}` |
| Missing verb | `Verb not found: #0:nosuch()` | `{#0, "nosuch"}` |
| Unset variable | `Variable not found: x` | `{#-1, "x"}` |

In the expected codes, STR, LIST, MAP, ANON and WAIF are their `typeof()` values
plus 128. The actual code is the `typeof()` value.

Some operations raise E_TYPE with only the default message, for example
`{1}["a"]` and `length(5)`.

---

## 2. Detailed Error Specifications

### 2.1 E_NONE (0) - No Error

`raise(E_NONE)` raises it, and it can be caught like any other error. `sqlite_open()` raises it when the database file cannot
be opened (builtins/sqlite.md).

---

### 2.2 E_TYPE (1) - Type Mismatch

An operation received the wrong type of value.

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

The permissions the verb runs with (its programmer, or the
object named by `set_task_perms()`) do not allow the operation.

| Context | Condition |
|---------|-----------|
| Property read | The property lacks `r`; the programmer is neither its owner nor a wizard |
| Property write | The property lacks `w`; the programmer is neither its owner nor a wizard |
| Built-in property write | `.name` by someone other than the object's owner or a wizard; `.wizard` by a non-wizard |
| `create()`, `chparent()` | The new parent lacks the `f` flag and is not owned by the programmer |
| `recycle()`, `move()` | The object is not owned by the programmer |
| Adding a verb or property | The programmer does not own the object, and the object lacks the `w` flag |
| Changing a verb or property | The programmer does not own the verb or property, and it lacks the `w` flag; `set_property_info()` also needs ownership when the owner changes |
| `eval()`, `set_verb_code()` | The programmer's `programmer` flag is false, even if it is a wizard |
| `set_task_perms()` | A non-wizard names another object |
| `shutdown()`, `exec()`, `file_open()` | The programmer is not a wizard |
| Protected builtins | `$server_options.protect_NAME` is true, no `#0:bf_NAME` verb exists, the caller is not `#0` and the programmer is not a wizard |

A wizard passes every check in this table except that of the `programmer` flag.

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

A verb call searches the object and its ancestors. `verb_info()` and `verb_code()` look only
at the object itself.

---

### 2.7 E_VARNF (6) - Variable Not Found

A variable was read before it was assigned. This is always a
run-time error; a program that reads a variable it never assigns compiles.

| Context | Example |
|---------|---------|
| Variable read | `return undefined_var;` |
| Indexed assignment | `x[1] = 5;` when `x` is unset |
| Optional scatter target | `{a, ?b} = {1}; return b;` when `b` was unset |
| `eval()` | `eval("return undefined_var;")` raises E_VARNF in the caller |

---

### 2.8 E_INVIND (7) - Invalid Indirection

A property or verb was looked up on an invalid object (never
created, recycled, or negative).

| Context | Example |
|---------|---------|
| Property access | `#99999.name`, `#-1.name` |
| Verb call | `#99999:verb()`, unless `#0.obj_proto` is a valid object, which then receives the call |
| `pass()` | The object that defines the running verb has no parent |
| Waif | The waif's class is invalid, and the property is not `owner`, `class`, `wizard` or `programmer` |
| Some builtins | `object_bytes(#99999)`, `locations(#99999)`, `owned_objects(#99999)` |

`parent(#99999)`, `children(#99999)`, `properties(#99999)` and
`move(#99999, #0)` raise E_INVARG instead. `valid(#99999)` returns 0.

---

### 2.9 E_RECMOVE (8) - Recursive Move

| Context | Example |
|---------|---------|
| `move()` | Into itself, or into an object that it contains at any depth |
| `chparent()`, `chparents()` | To itself or to one of its descendants |
| Waif property write | The new value is, or contains, the waif itself |

---

### 2.10 E_MAXREC (9) - Too Many Verb Calls

A verb call, `pass()` or `eval()` would exceed the task's
maximum stack depth. The limit is `$server_options.max_stack_depth`; the default
is 50, and a smaller setting has no effect. A change
applies to tasks that start after `load_server_options()`, not to the running one.

`pcre_match()` raises it when a global match reaches
`$server_options.pcre_match_max_iterations` matches. With that option at 100, the message is
`Too many iterations of matching loop: 100`.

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
`{1, 2, 3}[5..3]` is `{}`.

---

### 2.12 E_ARGS (11) - Incorrect Number of Arguments

| Context | Example |
|---------|---------|
| Builtin, too few or too many | `length()`, `length("a", "b")` |
| Scatter assignment | `{a, b} = {1}`, `{a} = {1, 2}` |

A verb call never raises E_ARGS itself, whatever the number of arguments;
the scatter on `args` inside the verb does.

---

### 2.13 E_NACC (12) - Move Refused by Destination

| Context | Condition |
|---------|-----------|
| `move()` | The programmer is not a wizard and the destination's `:accept` verb returned a false value or does not exist |
| `memory_usage()` | `/proc/self/statm` cannot be parsed |

---

### 2.14 E_INVARG (13) - Invalid Argument

An argument has the right type but not an acceptable value.

| Context | Example |
|---------|---------|
| Invalid object | `parent(#99999)`, `create(#99999)` |
| Fork delay | `fork (-1)` |
| Shift count | `1 << 65`, or a negative count |
| String element assignment | `s[1] = "ab"`; the new value must be one character |
| File mode | `file_open(path, "r")` |
| Parsing | `parse_json("not json")` |
| Math domain | `sqrt(-1.0)`, `asin(2.0)`, `acos(1.5)` |
| `random()` | `random(0)`, `random(-1)` |
| `exec()` | `exec({"no_such_program"})`, message "Does not exist" |

`create(#-1)` is valid: it makes an object without a parent.

---

### 2.15 E_QUOTA (14) - Resource Limit Exceeded

| Context | Condition |
|---------|-----------|
| `fork`, `suspend()` | The programmer already has as many queued tasks as `queued_task_limit` allows (tasks.md) |
| String, list and map building | The result would exceed `$server_options.max_string_concat`, `max_list_value_bytes` or `max_map_value_bytes`, and `$server_options.max_concat_catchable` is true |
| `file_open()` | As many files are open as `$server_options.file_io_max_files` allows (default 256); message "Too many files open" |
| `sqlite_open()` | As many databases are open as `$server_options.sqlite_max_handles` allows (default 20); message "Too many database connections open." |
| `exec()` | 256 processes are already running |
| Builtins run in background threads | As many calls are queued as `$server_options.max_background_threads` allows (default 20) |
| `listen()` | The address cannot be bound |
| `create()`, `recreate()` | The owner's `ownership_quota` is used up; only in a server compiled with `OWNERSHIP_QUOTA`, which is off by default |

When `max_concat_catchable` is false, the default, building too large a string, list or map aborts
the task as out of seconds instead.

---

### 2.16 E_FLOAT (15) - Floating-Point Arithmetic Error

The result of a FLOAT operation is not a finite number.

| Context | Example |
|---------|---------|
| Overflow | `1e308 * 10.0`, `2.0 ^ 5000`, `exp(1000.0)` |
| Undefined result | `-8.0 ^ 0.5` |
| Infinite result | `0.0 ^ -1`, `log(0.0)` |

---

### 2.17 E_FILE (16) - File Error

A file operation failed in the operating system. The message is the system's error
text: `file_open("missing.txt", "r-tn")` raises `{E_FILE, "No such file or directory",
"file_open"}` and `file_remove("missing.txt")` raises `{E_FILE, "No such file or directory",
"missing.txt"}` (builtins/fileio.md). `memory_usage()` raises E_FILE when
`/proc/self/statm` cannot be opened.

---

### 2.18 E_EXEC (17) - Exec Error

`exec()` could not create the process or its pipes, or could not
write the given input to it, for example because the input does not fit in the
pipe and the program has not read it.

---

### 2.19 E_INTRPT (18) - Interrupted

| Context | Behavior |
|---------|----------|
| Interrupted task restored from a database | A task that was waiting in `read()`, `read_http()`, `exec()` or a background thread when the database was written resumes after the restart, and the call raises `E_INTRPT` |
| `curl()` aborted by server shutdown | Returns an `E_INTRPT` error map, "Transfer aborted: server is shutting down" |

---

## 3. Error Handling

### 3.0 Raising Versus Returning

Whether an operation's error is raised depends on the
running verb's `d` (debug) flag. In a verb with the flag, the error is raised:
it goes to the nearest matching handler or aborts the task (Section 3.3). In a verb
without the flag, the error code becomes the value of the failing
operation and the verb goes on with the next operation.

Only the failing operation is replaced; the surrounding expression is intact.
In a non-debug verb, `return {99, this.no_such_prop["k"], 77};` returns
`{99, E_TYPE, 77}`: the missing property yields `E_PROPNF` as a value, indexing
that error value yields `E_TYPE`, and the list is still built.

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

Without `=> default_value` the result is the error code.

See [operators.md](operators.md).

### 3.3 Error Propagation

A raised error goes to the innermost handler whose codes contain it, in the
running verb first and then in its callers. Finally blocks between the error and
the handler run first, innermost first.

If there is no handler, all pending finally blocks run (statements.md Section 10) and the task is aborted:

1. `#0:handle_uncaught_error(code, message, value, stack, traceback)` is called.
   `traceback` is the printed text below as a list of strings.
2. If that verb does not exist, or returns a false value, the traceback is
   printed to the task's player.

A task that runs out of ticks or seconds cannot catch that.
`#0:handle_task_timeout("ticks" or "seconds", stack,
traceback)` is called in the same way.

### 3.4 Caught Errors and Stack Frames

The `except` variable is `{code, message, value, traceback}`. `traceback` is a
list of frames, from the frame where the error was raised to the frame that
handles it; the `stack` argument of the hooks has the same form and covers the
whole stack.

- A verb frame is `{this, verb name, programmer, verb location, player, line}`.
- A builtin that called a verb or `eval()` has its own frame, `{#-1, builtin
  name, #-1, #-1, player, n}`, where `n` is not a line number.
- If `$server_options.include_rt_vars` is true (default false), each frame has a
  seventh element, a map of the frame's variables.

Line numbers refer to the program as `verb_code()` lists it, which can differ
from the text that was compiled.

The printed form has one line per frame:

```
#14:inner, line 2:  Division by zero
... called from #-1:Input to EVAL (this == #-1), line 1
... called from built-in function eval()
... called from #15:mid (this == #15), line 1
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
`tostr(code)` and the default value is 0 (builtins/tasks.md).
