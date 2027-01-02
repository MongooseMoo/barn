# MOO Statements Specification

## Overview

This document describes what each MOO statement does in ToastStunt. The syntax is in [grammar.md](grammar.md).

---

## 1. Statement Order

The statements of a program run from top to bottom.

---

## 2. Expression Statements

```moo
expression;
;
```

- An expression statement evaluates its expression and discards the value
- An empty statement (`;` alone) does nothing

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

1. The `if` condition and then each `elseif` condition is evaluated, in order, until one is true
2. The body that belongs to the true condition runs, and no other body runs
3. If no condition is true, the `else` body runs, if there is one

Any of the bodies may be empty.

### 3.3 Example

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
`valid(obj)`. `while`, `!`, `&&`, `||` and `? |` use the same rule.

---

## 4. For Loops

### 4.1 List and String Iteration

```moo
for variable in (expression)
  statements
endfor
```

- `expression` is evaluated once, before the first iteration. It must be a
  LIST, a STR or a MAP (Section 4.3)
- For each element, in order, `variable` is assigned the element and the body
  runs. The elements of a string are its one-character strings
- Later changes to the variable that held the list do not affect the iteration
- Any other type raises E_TYPE, "Type mismatch (expected string, list or map;
  got integer)", before the body runs. The message names the actual type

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
- The loop variable must be a plain variable name; a scatter list or a property is a syntax error

The body may be empty. The variable is still assigned for each element.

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

- `value` receives the element, and `index` its position, counted from 1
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

- A single variable receives the *value* of each entry, not its key
- With two variables, the first receives the value and the second the key
- The map expression is evaluated once, before the first iteration. Later changes to the map do not affect the iteration
- The entries come in key order, as defined in [types.md](types.md) Section 2.7, not in insertion order
- The variables keep their last values after the loop, and an empty map leaves them untouched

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

- `start` and `end` must both be INT or both be OBJ. `for o in [#0..max_object()]`
  assigns each object number in turn, whether or not the object is valid
- Each bound is evaluated once, `start` first, before the first iteration
- The loop runs from `start` to `end` inclusive, upward by 1
- If `start > end`, the body never runs and the variable is not touched
- Negative bounds are allowed (`[-5..-1]`, `[#-1..#1]`)
- Assigning to the variable in the body does not change the iteration

**Type checking:** if the bounds are not both INT or both OBJ, E_TYPE is raised
before the body runs, with the message "Type mismatch (expected integer or
object; got string)". The type named is that of `end` if `end` is neither INT
nor OBJ, and otherwise that of `start`; for `[1..#5]` the message therefore says
"got integer".

`^` and `$` are not legal in a for-range: `for i in [1..$]` is a compile error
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
error. `break` and `continue` name a `for` loop by its loop variable or its
index or key variable:

```moo
for x in ({1, 2})
  for y in ({3, 4})
    if (y == 4)
      continue x;
    endif
  endfor
  /* never reached */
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

- The condition is evaluated before each iteration, including the first. When it
  is false (Section 3.4), the loop ends
- Leaving out the condition is a syntax error
- The body may be empty; the condition is then evaluated again and again until it is false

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

- `break name` and `continue name` refer to the loop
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

- Without a name, `break` ends the innermost loop; with one, it ends the named loop
- Outside a loop it is a compile error, ``No enclosing loop for `break' statement``
- A name that no enclosing loop has is a compile error,
  ``Invalid loop name in `break' statement: NAME``
- It may stand in a `try`, `except` or `finally` block inside the loop
- It runs the finally blocks it leaves before the loop ends
- A `break` in a finally block discards the error, return or other exit that was
  in progress
- In a fork body it cannot name or end a loop outside the fork; that is a compile
  error. Loops inside the fork body work normally
- The loop variable keeps its current value

### 6.2 Continue

```moo
continue;
continue loop_name;
```

- Without a name, `continue` starts the next iteration of the innermost loop;
  with one, that of the named loop
- Outside a loop it is a compile error, ``No enclosing loop for `continue' statement``
- A name that no enclosing loop has is a compile error,
  ``Invalid loop name in `continue' statement: NAME``
- It may stand in a `try`, `except` or `finally` block inside the loop
- It runs the finally blocks it leaves before the next iteration
- In a finally block it discards the exit that was in progress, and in a fork body it cannot
  reach a loop outside the fork, as for `break`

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

- It queues a new task and goes on with the next statement
- The new task runs `statements` after the delay, with a copy of the verb's
  variables as they were when `fork` ran. Neither task sees the other's later
  assignments
- The forked task has the same `this`, `player`, `caller` and programmer as the
  verb. It gets the background limits `bg_ticks` and `bg_seconds` (tasks.md)
- `return` in the body ends the forked task
- `fork` raises E_QUOTA if the programmer already has as many queued tasks as
  `queued_task_limit` allows (tasks.md)

**Example:**
```moo
notify(player, "Starting...");
fork (1)
  notify(player, "1 second later!");
endfork
notify(player, "This prints immediately");
```

### 7.2 Fork with Task ID

```moo
fork task_id (delay)
  statements
endfork
```

- The variable receives the new task's ID. The forked body sees the same
  value in its copy of the variable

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
| INT or FLOAT, 0 or more | The body starts that many seconds later; a FLOAT can give a fraction of a second |
| Less than 0 | E_INVARG, "Invalid argument" |
| Any other type | E_TYPE, "Type mismatch (expected integer or float; got string)" |

With a delay of 0 the body still does not start before the current task ends or suspends.

---

## 8. Return Statement

```moo
return;
return expression;
```

- Without an expression, the verb returns `0`
- With one, it returns the expression's value
- `return` runs the finally blocks it leaves, then ends the verb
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

1. The `try` block runs
2. If it raises an error that matches `error_codes`, the rest of the block is skipped and the handler runs
3. If the error does not match, it goes to the next enclosing handler, in this
   verb or a caller

An error raised inside a handler is not caught by the other clauses of the same
`try`. In a verb without the `d` flag the verb's own errors are not raised, so
`except` does not see them (errors.md Section 3.0).

The `try`, `except` and `finally` blocks may be empty.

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

- The first clause that matches handles the error
- A clause after an `ANY` clause is a compile error ("Unreachable EXCEPT clause")

### 9.3 Error Codes

| Form | Matches |
|------|---------|
| `E_TYPE` | That error |
| `E_TYPE, E_RANGE` | Each of those errors |
| `ANY` | Every raised value (a keyword, in any letter case; it must be the only code) |
| `@list_var` | Each error in the list |
| `"E_CUSTOM"`, `x + 1`, ... | Any expression; matches a raised value equal to it |

The codes other than `ANY` are an ordinary argument list: any expressions,
mixed with `@` splices. There must be at least one. They are evaluated when the
`try` statement is entered, left to right, whether or not the body fails; an
error in a code expression propagates out of the `try`. Strings are compared
without regard to letter case.

### 9.4 Error Variable

```moo
except variable (codes)
```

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

The `finally` block runs when the `try` block ends by:

- normal completion
- an error, caught further out or not caught at all
- `return`
- `break` or `continue`

When the `finally` block completes normally, the interrupted exit continues:
the error is raised on, the verb returns, or the loop is left or continued.

It does **not** run when the task is aborted because it ran out of ticks or
seconds, or is killed with `kill_task()`.

- A `return` value is computed before the `finally` block runs: `x = 1; try
  return x; finally x = 2; endtry` returns 1
- A `return`, `break`, `continue` or error in the `finally` block replaces the
  exit in progress. An error replaced in this way is lost
- If no handler exists for an error, every enclosing `finally` block runs before the error is
  reported. The reported traceback is that of the original error. The error is not
  reported at all if a `finally` block replaced the exit or suspended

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
both. `try ... except (...) ... finally ... endtry` is a syntax error. Nest the
statements instead:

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

---

## 11. Scattering Assignment

### 11.1 Syntax

```moo
{target, target, ...} = list_expression;
```

### 11.2 Target Types

| Syntax | Type | Behavior |
|--------|------|----------|
| `var` | Required | Must have a value |
| `?var` | Optional | Left unchanged, or undefined, if no value is left for it |
| `?var = expr` | Optional with default | Assigned `expr` if no value is left for it |
| `@var` | Rest | Collects the remaining elements in a list |

A target must be a plain variable name.
There may be at most 255 targets.
Only one may be an `@` target.
`{} = ...` is a compile error.
A scatter assignment is an expression whose value is the right-hand list, so it
can be a loop condition: `while ({?x, @todo} = todo) ... endwhile`.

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

1. The right side is evaluated once. If it is not a list, or has fewer elements
   than there are required targets, or has more elements than there are targets
   and there is no rest target, the error is raised, no target is
   assigned and no default runs
2. One left-to-right pass binds every target that receives an element. The
   spare elements (length minus the number of required targets) go to the
   optional targets from the left, wherever they stand among the required
   and rest targets; the rest target takes whatever is left after that, possibly
   `{}`. So `{?a, @r, ?b} = {1, 2}` gives `a = 1`, `r = {}`, `b = 2`
3. Only then are the defaults of the optional targets that received nothing
   evaluated, left to right, each assigned as soon as it is computed. A default
   therefore sees every target bound in step 2, including targets to its right,
   and the defaults already assigned to its left. The default of an optional
   that received a value is not evaluated. If a default raises, the targets
   bound in step 2 and the defaults already assigned keep their values and the
   later defaults do not run

A name may appear more than once; later bindings in step 2 overwrite earlier
ones, and step 3 defaults overwrite step 2 bindings: after `{?a = 7, a} = {1}`,
`a` is 7.

### 11.5 Errors

| Condition | Error | Message |
|-----------|-------|---------|
| Right side not a list | E_TYPE | `Type mismatch (expected list; got string)`, naming the actual type |
| Fewer elements than required targets | E_ARGS | `Incorrect number of arguments` |
| More elements than targets, no rest target | E_ARGS | `Incorrect number of arguments` |

In a verb without the `d` flag nothing is assigned and the value of the scatter
expression is the error.
