# MOO Statements Specification

## Overview

This document describes what each MOO statement does in ToastStunt (`parser.y`, `code_gen.cc`, `execute.cc`). The syntax is in grammar.md.

---

## 1. Statement Types

| Statement | Purpose |
|-----------|---------|
| Expression | Execute expression for side effects |
| Empty (`;`) | Nothing |
| If/ElseIf/Else | Conditional branching |
| For | Iteration over collections/ranges |
| While | Condition-based looping |
| Fork | Asynchronous task creation |
| Try/Except | Exception handling |
| Try/Finally | Guaranteed cleanup |
| Return/Break/Continue | Flow control |

---

## 2. Expression Statements

```moo
expression;
;
```

**Semantics:**
- Evaluate expression, discard result
- Empty statement (`;` alone) is valid

**Examples:**
```moo
x = 5;                  /* assignment */
obj:method();           /* verb call, result discarded */
notify(player, "hi");   /* builtin call */
;                       /* does nothing */
```

---

## 3. Conditional Statements (if/elseif/else)

### 3.1 Syntax

```moo
if (condition)
  statements
[elseif (condition)
  statements]*
[else
  statements]
endif
```

### 3.2 Semantics

1. Evaluate first `if` condition
2. If truthy, execute its body and skip to `endif`
3. Otherwise, evaluate each `elseif` condition in order
4. If an `elseif` is truthy, execute its body and skip to `endif`
5. If no conditions matched and `else` present, execute `else` body

**Empty bodies:**
- If, elseif, and else bodies may be empty (contain zero statements)
- Empty bodies are no-ops

### 3.3 Examples

```moo
if (x > 0)
  return "positive";
elseif (x < 0)
  return "negative";
else
  return "zero";
endif
```

### 3.4 Truthiness

These values are true:
- a non-zero INT or a non-zero FLOAT
- a non-empty STR, LIST or MAP
- the BOOL `true`

Every other value is false: `0`, `0.0`, `-0.0`, `""`, `{}`, `[]`, `false`, and
**every** object number, anonymous object, waif and error value, valid or not.
So `if (#0)` and `if (E_TYPE)` do not run their bodies; test an object with
`valid(obj)` (`utils.cc` `is_true`). `while`, `!`, `&&`, `||` and `? |` use the
same rule.

---

## 4. For Loops

### 4.1 List and String Iteration

```moo
for variable in (expression)
  statements
endfor
```

**Semantics:**
- `expression` is evaluated once, before the first iteration. It must be a
  LIST, a STR or a MAP (Section 4.3)
- For each element, in order, `variable` is assigned the element and the body
  runs. The elements of a string are its one-character strings
- Later changes to the variable that held the list do not affect the iteration
- Any other type raises E_TYPE, "Type mismatch (expected string, list or map;
  got integer)", before the body runs

**Loop variable:**
- The loop variable is an ordinary variable of the verb; a loop creates no scope
- After the loop, however it ended, it holds the last element assigned to it, or
  whatever the body assigned to it after that
- If the collection was empty, the variable is not touched: it keeps its earlier
  value, or stays undefined
- Assigning to the variable in the body does not change the iteration
- A nested loop may use the same variable. The outer loop still runs all its
  iterations and assigns the variable again at the start of each one; only the
  rest of the current outer body sees the value the inner loop left
- Loop variables must be simple identifiers; a scatter list is a syntax error

**Empty bodies:** the body may be empty. The variable is still assigned for each
element.

**Example:**
```moo
for item in ({1, 2, 3})
  notify(player, tostr(item));
endfor
/* item is 3 */

items = {1, 2, 3};
for x in (items)
  items = {};           /* the loop still runs three times */
endfor

r = {};
for i in ({1, 2})
  for i in ({10, 20})
  endfor
  r = {@r, i};
endfor
/* r is {20, 20} */
```

### 4.2 List and String Iteration with Index

```moo
for value, index in (expression)
  statements
endfor
```

**Semantics:**
- `value` receives the element
- `index` receives its 1-based position
- After the loop both variables keep their last values, as in Section 4.1
- If the collection was empty, both variables are untouched
- If both names are the same variable, it holds the index

**Example:**
```moo
for name, i in ({"Alice", "Bob"})
  notify(player, tostr(i) + ": " + name);
endfor
/* Output: "1: Alice", "2: Bob" */
/* name is "Bob", i is 2 */
```

### 4.3 Map Iteration

```moo
for value in (map_expression)
  statements
endfor

for value, key in (map_expression)
  statements
endfor
```

**Semantics:**
- Iterates over map entries
- **Single variable:** receives the *value* only (not keys, not [key, value] pairs)
- **Two variables:** first receives value, second receives key (value, key order)
- The map expression is evaluated once before iteration begins. Later changes to the map do not affect the iteration
- **Iteration order:** Key order, as defined in [types.md](types.md) Section 2.7 (not insertion order)

**Post-loop variable state:**
- Loop variables retain values from last iteration
- If map was empty, variables remain unchanged

**Example:**
```moo
ages = ["Bob" -> 25, "Alice" -> 30];

for age, name in (ages)
  notify(player, name + " is " + tostr(age));
endfor
/* Output: "Alice is 30", "Bob is 25" */
/* age is 25, name is "Bob" */

for age in (ages)
  notify(player, tostr(age));
endfor
/* Output: 30, 25 */
```

### 4.4 Range Iteration

```moo
for variable in [start..end]
  statements
endfor
```

**Semantics:**
- `start` and `end` must both be INT or both be OBJ. `for o in [#0..max_object()]`
  assigns each object number in turn, whether or not the object is valid
- Each bound is evaluated once, before the first iteration
- Iterates from `start` to `end` inclusive, upward by 1
- If `start > end`, the body never runs and the variable is not touched
- Negative bounds are allowed (`[-5..-1]`, `[#-1..#1]`)
- Assigning to the variable in the body does not change the iteration

**Type checking:** if the bounds are not both INT or both OBJ, E_TYPE is raised
before the body runs, with the message "Type mismatch (expected integer or
object; got string)". The type named is that of `end` if `end` is neither INT
nor OBJ, and otherwise that of `start`; for `[1..#5]` the message therefore says
"got integer".

**Special markers:**
- `^` and `$` are not legal in a for-range: `for i in [1..$]` is a compile error
  ("Illegal context for `$' expression."). They are legal only inside index or
  range brackets, such as `for x in (mylist[2..$])`.

**Example:**
```moo
for i in [1..5]
  notify(player, tostr(i));
endfor
/* Output: 1, 2, 3, 4, 5 */

/* Negative range */
for i in [-3..0]
  notify(player, tostr(i));
endfor
/* Output: -3, -2, -1, 0 */

/* Empty range */
for i in [5..1]
  /* never runs */
endfor
/* i is unchanged */
```

### 4.5 Naming a For Loop

A `for` loop has no separate label: `for name variable in (...)` is a syntax
error (conformance `language/parser_for_loop_label.yaml`). `break` and
`continue` name a `for` loop by its loop variable or its index/key variable:

```moo
for x in ({1, 2})
  for y in ({3, 4})
    if (y == 4)
      continue x;
    endif
  endfor
endfor
```

Names are compared without regard to letter case. If several enclosing loops use
the name, the innermost one is chosen.

---

## 5. While Loops

### 5.1 Basic While

```moo
while (condition)
  statements
endwhile
```

**Semantics:**
1. Evaluate `condition`
2. If false (Section 3.4), exit loop
3. Execute body
4. Go to step 1

**Condition evaluation:**
- The condition is evaluated before each iteration, including the first
- If the condition is initially false, the body never executes
- Omitting the condition or providing an empty expression is a syntax error

**Empty bodies:**
- While loop bodies may be empty (contain zero statements)
- An empty body causes the loop to repeatedly evaluate the condition until it becomes false

**Example:**
```moo
i = 0;
while (i < 5)
  notify(player, tostr(i));
  i = i + 1;
endwhile

/* empty body: the condition does the work */
while ((i = i - 1) > 0)
endwhile
```

### 5.2 Named While

```moo
while name (condition)
  statements
endwhile
```

**Semantics:**
- `name` labels the loop for break/continue targeting
- `name` is also an ordinary variable. Every test of the condition assigns the
  condition's value to it, so the body can read that value, and after a normal
  exit it holds the false value that ended the loop. Assigning to it in the body
  does not affect the loop

**Example:**
```moo
while outer (x > 0)
  while (y > 0)
    if (done)
      break outer;  /* leaves both loops */
    endif
    y = y - 1;
  endwhile
  x = x - 1;
endwhile
```

---

## 6. Break and Continue

### 6.1 Break

```moo
break;
break loop_name;
```

**Semantics:**
- Without name: exits innermost loop
- With name: exits the named loop
- Invalid outside loop: compile error ``No enclosing loop for `break' statement``
- Referencing a non-existent loop label is a compile-time error:
  ``Invalid loop name in `break' statement: NAME``
- A `for` loop is named by its loop variable (or its index variable); a
  `while` loop by its optional name

**Context restrictions:**
- Break is valid inside try/except/finally blocks when enclosed by a loop
- Break runs the finally blocks it leaves before exiting the loop
- A break in a finally block discards the error, return or other exit that was
  in progress
- Break inside a fork body cannot target a loop outside the fork; that is a
  compile error. Loops inside the fork body work normally
- The loop variable keeps its current value

### 6.2 Continue

```moo
continue;
continue loop_name;
```

**Semantics:**
- Without name: skips to next iteration of innermost loop
- With name: skips to next iteration of named loop
- Invalid outside loop: compile error ``No enclosing loop for `continue' statement``
- Referencing a non-existent loop label is a compile-time error:
  ``Invalid loop name in `continue' statement: NAME``

**Context restrictions:**
- Continue is valid inside try/except/finally blocks when enclosed by a loop
- Continue runs the finally blocks it leaves before the next iteration
- Continue in a finally block, and inside a fork body, follows the same rules as
  break

**Example:**
```moo
for i in [1..10]
  if (i % 2 == 0)
    continue;  /* skip even numbers */
  endif
  if (i > 7)
    break;     /* stop after 7 */
  endif
  notify(player, tostr(i));
endfor
/* Output: 1, 3, 5, 7 */
```

---

## 7. Fork Statement

### 7.1 Basic Fork

```moo
fork (delay)
  statements
endfork
```

**Semantics:**
- `delay` is seconds (INT or FLOAT) before execution
- Queues a new background task and continues with the next statement
- The new task runs `statements` after the delay, with a copy of the verb's
  variables as they were when `fork` ran. Neither task sees the other's later
  assignments
- The forked task has the same `this`, `player`, `caller` and programmer as the
  verb. It gets the background limits `bg_ticks` and `bg_seconds` (tasks.md)
- `return` in the body ends the forked task
- Raises E_QUOTA if the programmer already has as many queued tasks as
  `queued_task_limit` allows (tasks.md)

**Example:**
```moo
notify(player, "Starting...");
fork (5)
  notify(player, "5 seconds later!");
endfork
notify(player, "This prints immediately");
```

### 7.2 Fork with Task ID

```moo
fork task_id (delay)
  statements
endfork
```

**Semantics:**
- `task_id` variable receives the new task's ID. The forked body sees the same
  value in its copy of the variable
- Can use for `kill_task(task_id)`

**Example:**
```moo
fork tid (10)
  this:expensive_operation();
endfork
if (cancelled)
  kill_task(tid);
endif
```

### 7.3 Fork Delay Values

| Delay | Behavior |
|-------|----------|
| `0` | Execute as soon as possible |
| `> 0` | Execute after N seconds |
| `< 0` | E_INVARG |
| FLOAT | Sub-second precision |
| Any other type | E_TYPE, "Type mismatch (expected integer or float; got string)" |

---

## 8. Return Statement

```moo
return;
return expression;
```

**Semantics:**
- Without expression: returns `0`
- With expression: returns evaluated value
- Runs the finally blocks it leaves, then exits the verb
- A verb that reaches its end without `return` returns `0`

**Example:**
```moo
if (!valid(obj))
  return E_INVARG;
endif
result = this:do_work(obj);
return result;
```

---

## 9. Try/Except Statement

### 9.1 Basic Try/Except

```moo
try
  statements
except (error_codes)
  handler_statements
endtry
```

**Semantics:**
1. Execute `try` block
2. If an error is raised and matches `error_codes`, execute the handler
3. If it does not match, it propagates to the next enclosing handler, in this
   verb or a caller

An error raised inside a handler is not caught by the other clauses of the same
`try`. In a verb without the `d` flag the verb's own errors are not raised, so
`except` does not see them (errors.md Section 3.0).

**Empty bodies:**
- Try, except, and finally blocks may be empty (contain zero statements)
- An empty try block is a no-op

### 9.2 Multiple Except Clauses

```moo
try
  this:risky_operation();
except e (E_TYPE)
  /* e[1] is E_TYPE */
except e (E_RANGE, E_INVIND)
  /* e[1] is E_RANGE or E_INVIND */
except (ANY)
  /* every other error */
endtry
```

**Matching order:**
- First matching clause handles the error
- Maximum 255 except clauses (grammar.md Section 3.1)
- A clause after an `ANY` clause can never match and is a compile error ("Unreachable EXCEPT clause")

### 9.3 Error Codes

| Form | Meaning |
|------|---------|
| `E_TYPE` | Specific error |
| `E_TYPE, E_RANGE` | Multiple specific errors |
| `ANY` | All errors (keyword, any letter case; must be the only code) |
| `@list_var` | Dynamic list of errors |
| `"E_CUSTOM"`, `x + 1`, ... | Any expression; matched against the raised value |

The codes other than `ANY` are an ordinary argument list: any expressions,
mixed with `@` splices. There must be at least one. They are evaluated when the
`try` statement is entered, left to right, whether or not the body fails; an
error in a code expression propagates out of the `try`. Strings are compared
without regard to letter case. The raised value matches a clause when it is a
member of the clause's list. So `except ("E_CUSTOM")` catches
`raise("E_CUSTOM")` (conformance
`language/expression_codes_and_defaults.yaml`; Toast `execute.cc`
`find_handler_activ` uses `ismember`). `ANY` combined with other codes, such as
`except (E_INVARG, ANY)`, is a syntax error (conformance
`language/keyword_case.yaml`).

### 9.4 Error Variable

```moo
except variable (codes)
```

**Semantics:**
- `variable` is assigned a four-element list, `{code, message, value, traceback}`:
  the raised code, its message (STR), the extra value (`0` if none was given),
  and the list of stack frames (errors.md Section 3.4)
- It is assigned only when the clause is chosen; otherwise it is not touched

**Example:**
```moo
try
  result = obj.property;
except e (E_PROPNF, E_INVIND)
  if (e[1] == E_PROPNF)
    result = "default";
  else
    raise(@e[1..3]);  /* raise the same error again */
  endif
endtry
```

---

## 10. Try/Finally Statement

```moo
try
  statements
finally
  cleanup_statements
endtry
```

**Semantics:**
- Execute the `try` block, then the `finally` block
- The `finally` block runs when the `try` block ends by:
  - normal completion
  - an error, caught further out or not caught at all
  - `return`
  - `break` or `continue`
- When the `finally` block completes normally, the interrupted exit continues:
  the error is raised on, the verb returns, or the loop is left
- It does **not** run when the task is aborted because it ran out of ticks or
  seconds, or is killed with `kill_task()` (`execute.cc` `unwind_stack`,
  `abort_task`)

**Control flow precedence:**
- A `return` value is computed before the `finally` block runs: `x = 1; try
  return x; finally x = 2; endtry` returns 1
- A `return`, `break`, `continue` or error in the `finally` block replaces the
  exit in progress. An error replaced in this way is lost
- If no handler exists for an error, its traceback is recorded first and the
  `finally` blocks run next. The error is then reported, unless a `finally`
  block replaced the exit or suspended (conformance `vm/leaving_blocks.yaml`)

**Example:**
```moo
file = file_open("data.txt", "r-tn");
try
  this:process_file(file);
finally
  file_close(file);
endtry
```

### 10.1 No Combined Try/Except/Finally

A single `try` statement has either except clauses or a finally clause, never
both. `try ... except (...) ... finally ... endtry` is a syntax error (Toast
`parser.y` has only `tTRY statements excepts tENDTRY` and
`tTRY statements tFINALLY statements tENDTRY`; conformance
`language/parser_try_except_finally.yaml`). Nest the statements instead:

```moo
try
  try
    statements
  except (codes)
    handler
  endtry
finally
  cleanup
endtry
```

**Execution order of the nested form:**
1. Try block
2. If error, matching except handler
3. Finally block, as described above
4. If the error was not handled, propagate

---

## 11. Scattering Assignment

### 11.1 Syntax

```moo
{target, target, ...} = list_expression;
```

### 11.2 Target Types

| Syntax | Type | Behavior |
|--------|------|----------|
| `var` | Required | Must have value |
| `?var` | Optional | Left unchanged (or undefined) if no value is left for it |
| `?var = expr` | Optional with default | Assigned `expr` if no value is left for it |
| `@var` | Rest | Collects remaining elements |

Targets must be plain variable names. At most 255 targets and one `@` target are allowed, and
`{} = ...` is not a scatter; these are compile errors (see grammar.md Section
5). A scatter assignment is an expression whose value is the right-hand list,
so it can be a loop condition: `while ({?x, @todo} = todo) ... endwhile`.

### 11.3 Examples

```moo
{a, b, c} = {1, 2, 3};
/* a is 1, b is 2, c is 3 */

b = "old";
{a, ?b} = {1};
/* a is 1, b is still "old" */

{a, ?b = "default"} = {1};
/* a is 1, b is "default" */

{first, @rest} = {1, 2, 3, 4};
/* first is 1, rest is {2, 3, 4} */

{a, ?b = 0, @rest} = {1};
/* a is 1, b is 0, rest is {} */
```

### 11.4 Binding Order

Toast's `EOP_SCATTER` (`execute.cc`) and its code generator (`code_gen.cc`,
`EXPR_SCATTER`) give this order (conformance
`language/scatter_binding_order.yaml`):

1. The right side is evaluated once. If it is not a list, or has fewer elements
   than there are required targets, or has more elements than there are targets
   and there is no rest target, the error is raised and **no** target is
   assigned and no default runs.
2. One left-to-right pass binds every target that receives an element. The
   spare elements (length minus the number of required targets) go to the
   optional targets from the left, wherever they sit relative to the required
   and rest targets; the rest target takes whatever is left after that, possibly
   `{}`. So `{?a, @r, ?b} = {1, 2}` gives `a = 1`, `r = {}`, `b = 2`.
3. Only then are the defaults of the optional targets that received nothing
   evaluated, left to right, each assigned as soon as it is computed. A default
   therefore sees every target bound in step 2, including targets to its right,
   and the defaults already assigned to its left. The default of an optional
   that received a value is not evaluated. If a default raises, the targets
   bound in step 2 and the defaults already assigned keep their values and the
   later defaults do not run.

A name may appear more than once; later bindings in step 2 overwrite earlier
ones, and step 3 defaults overwrite step 2 bindings: after `{?a = 7, a} = {1}`,
`a` is 7.

### 11.5 Errors

| Condition | Error | Message |
|-----------|-------|---------|
| Right side not a list | E_TYPE | `Type mismatch (expected list; got string)` (names the actual type) |
| Fewer elements than required targets | E_ARGS | `Incorrect number of arguments` |
| More elements than targets, no rest target | E_ARGS | `Incorrect number of arguments` |

The messages are the errors' default messages, not scatter-specific text
(conformance `language/scatter_error_messages.yaml`). In a verb without the `d`
flag nothing is assigned and the value of the scatter expression is the error.

---

## 12. Statement Execution Order

### 12.1 Sequential Execution

Statements execute top-to-bottom unless control flow changes.

### 12.2 Control Flow Priority

| Statement | Effect |
|-----------|--------|
| `return` | Exit the verb, running enclosing finally blocks |
| `break` | Exit the loop, running the finally blocks left |
| `continue` | Start the loop's next iteration, running the finally blocks left |
| `raise()` | Propagate the error |

### 12.3 Error Propagation

1. Error raised in statement
2. Look for a matching `except` clause or catch expression, innermost first, in
   this verb and then in its callers
3. If one is found, run the finally blocks in between, innermost first, then the
   handler
4. If none is found, record the traceback, run every finally block on the stack,
   and abort the task. `#0:handle_uncaught_error` is then called, or the
   traceback is printed to the player (tasks.md Sections 10 and 12)
