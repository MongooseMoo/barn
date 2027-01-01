# MOO Verb Built-ins

## Overview

Functions for managing object verbs (methods/code).

A wrong number of arguments is `E_ARGS`. An `info`, `args` or `code` argument
that is not a list is `E_TYPE`. Both are checked before anything in the error
lists below.

Source: Toast `verbs.cc`, `db_verbs.cc`, `execute.cc`, `unparse.cc` and
`disassemble.cc`.

---

## 1. Verb Calling

### 1.1 Direct Call

```moo
obj:verb_name(args...)       // Call verb
obj:(expr)(args...)          // Dynamic name call
```

**Examples:**
```moo
player:tell("Hello");
verb = "tell";
player:(verb)("Hello");
```

A call on an INT, FLOAT, STR, ERR, LIST or MAP calls the verb on the object in
`#0.int_proto`, `#0.float_proto`, `#0.str_proto`, `#0.err_proto`,
`#0.list_proto` or `#0.map_proto`, with the value as `this`. A call on an invalid
numbered object uses `#0.obj_proto` the same way.

**Errors (in the order checked):**
- E_TYPE: The verb name is not a string
- E_INVIND: Invalid object, and `#0.obj_proto` is not a valid object
- E_TYPE: The value called on is not an object, and the `#0` property for its
  type is not a valid object
- E_VERBNF: No verb of that name with the `x` flag on the object or its
  ancestors (§9.1)
- E_MAXREC: Too many nested verb calls

---

### 1.2 pass

**Signature:** `pass(args...) → VALUE`

**Description:** Calls the same verb on a parent object and returns its result.

**Semantics:**
- Looks up the verb on the parent(s) of the object that *defines* the
  running verb (not on the parents of `this`). With several parents, the
  first parent (in order) on which a callable verb is found is used.
- The name looked up is the name the running verb was called by (`verb`),
  matched case-insensitively and with `*` wildcards in the parent verb's
  names. A parent verb named
  `gr*eet` or `GREET` answers `pass()` from a verb called as `greet`, and
  `verb` in the parent verb is still `"greet"`.
- Assigning to the variable `verb` or `this` does not change what `pass()`
  calls.
- `this` is unchanged, `caller` in the parent verb is `this`, and the task
  permissions are those of the parent verb's owner, as for any verb call.
- The arguments are exactly those given to `pass()`; `pass()` passes an empty
  list.

Conformance: `builtins/pass_parent_verb_matching.yaml`,
`language/pass_no_parent.yaml`.

**Examples:**
```moo
// In child:describe(), called as child:describe("brief")
pass();              // parent:describe()
pass("detailed");    // parent:describe("detailed")
pass(@args);         // parent:describe("brief")
```

**Errors:**
- E_INVIND: The defining object is invalid (recycled while the verb runs; in
  `eval()` code there is none), or it has no parent
- E_VERBNF: No parent has a callable verb of that name. The message and value
  name `this`, not the parent: `"Verb not found: #10:t()"`, `{#10, "t"}`
  (`#-1` when `this` is an anonymous object).
- E_MAXREC: Too many nested verb calls

---

## 2. Verb Listing

### 2.1 verbs

**Signature:** `verbs(object) → LIST`

**Description:** Returns the names strings of the verbs defined on the object
itself (not inherited), in definition order. Each element is the verb's whole
names string, such as `"th*row g*et t*ake"`.
Anonymous objects are accepted.

**Examples:**
```moo
verbs($thing)   => {"tell", "look l*"}
```

**Errors:**
- E_TYPE: Argument is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PERM: Object not readable (the caller is not the object's owner, not a
  wizard, and the object lacks `r`)

---

### 2.2 Verb Descriptors

The verb builtins other than `verbs()`, `add_verb()` and `respond_to()` name a
verb on an object with a *descriptor*:

- A STR is a verb name. It is matched against the verbs **defined on the
  object itself**. A verb that the object only inherits is `E_VERBNF`, and the
  ancestor's verb is unchanged.
- The names string is split on **spaces only** (a tab is part of a name), and
  each name is compared case-insensitively. A leading `:` is part of the name,
  so a verb named `":greet"` is not found by `"greet"`. The first verb in
  definition order whose names match is used.
- A `*` in a name marks the shortest abbreviation. `"gr*eet"` is matched by `gr`, `gre`, `gree` and
  `greet`, and by nothing shorter or longer. A `*` at the end of a name
  matches any continuation: `"foo*"` is matched by `foo` and by every string
  that starts with it, and `"*"` by every string. `"*foo"` is matched by `""`,
  `f`, `fo` and `foo`. With several `*`, the first one marks the shortest
  abbreviation: `"a*b*c"` is matched by `a`, `ab` and `abc`.
- The names string itself, as `verbs()` or `verb_info()` returns it, also
  finds its own verb when passed back. A literal with the same text does not:
  `verb_info(o, "s es")` is `E_VERBNF` for a verb named `"s es"`. Neither does
  a copy made by `tostr()` or string concatenation.
- An INT is a 1-based index into the object's own verbs in definition order.
  An index of 0 or less raises `E_INVARG`; an index past the last verb
  raises `E_VERBNF`. Only the low 32 bits of a positive index are used, so
  4294967297 finds the first verb.
- Any other type raises `E_TYPE`.
- When `$server_options.support_numeric_verbname_strings` is true (default
  false; a change takes effect without `load_server_options()`), a STR
  that is entirely a decimal number is also a **0-based** index: `"0"` is the
  first verb. A sign and leading zeros are accepted (`"+1"`, `"01"`), leading
  and trailing spaces are not, and `""` counts as 0. The first verb in
  definition order that either has that index or matches the string as a name
  is used. While the option is false, such a string is only a name.

Conformance: `builtins/verb_descriptor_full_names.yaml`.

**Object argument:** `verbs`, `verb_info`, `verb_code` and `disassemble`
accept any object, anonymous included. `add_verb`, `delete_verb`,
`set_verb_info`, `set_verb_args`, `set_verb_code` and `verb_args` require a
numbered object: an anonymous object (or a WAIF, or a non-object) is
`E_TYPE`. An invalid numbered object is `E_INVARG`. A WAIF given to `verbs`,
`verb_info`, `verb_code`, `disassemble` or `respond_to` is also `E_INVARG`.

---

## 3. Verb Information

### 3.1 verb_info

**Signature:** `verb_info(object, name_or_index) → LIST`

**Parameters:**
- `name_or_index`: Verb descriptor (§2.2)

**Returns:** `{owner, perms, names}`
- `owner`: Object that owns the verb
- `perms`: Permission string
- `names`: The verb's names, separated by spaces. A call by any of them runs the
  same code: `"get take grab"` is one verb with three names.

**Permission characters:**
| Char | Meaning |
|------|---------|
| r | Anyone may use `verb_info()`, `verb_args()`, `verb_code()` and `disassemble()` on it |
| w | Anyone may change it (§9.3) |
| x | Can be called from code (§9.1) |
| d | Errors are raised (below) |

Without `d`, an error raised by an operator or a builtin in the verb's own
code is not raised: the expression's value is the error code and execution
continues (`x = 1/0;` assigns `E_DIV`), so `try` and `` `...!...' `` in that
verb do not see it. An error that leaves a verb called from it, or `eval()`
code run from it, still propagates as a raised error.

The returned `perms` string is always lowercase in the order `r`, `w`, `x`,
`d`, whatever case or order it was set with.

**Examples:**
```moo
verb_info($thing, "tell")   => {#3, "rxd", "tell"}
```

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object, or a WAIF
- E_VERBNF: Verb not found
- E_PERM: Verb not readable (§9.2)

---

### 3.2 set_verb_info

**Signature:** `set_verb_info(object, desc, info) → 0`

**Description:** Changes the owner, perms and names of a verb. Returns 0.

**Parameters:**
- `desc`: Verb descriptor (§2.2)
- `info`: `{owner, perms, names}`, validated as in §3.3

**Examples:**
```moo
set_verb_info(obj, "secret", {player, "x", "secret"});
```

**Errors (in the order checked):**
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_TYPE / E_INVARG: Bad `info` (§3.3), checked before the verb is looked up
- E_VERBNF: Verb not defined on `object`
- E_PERM: Verb not writable (§9.3), or a non-wizard names an owner different from the
  verb's current owner. The `w` flag lets a non-owner change perms and
  names, but never the owner.

---

### 3.3 Verb Info Validation

`add_verb()` and `set_verb_info()` validate `info` the same way:

1. It must be a list of exactly three elements `{OBJ, STR, STR}`; any other
   shape or element type is `E_TYPE`. An anonymous object as owner is
   `E_TYPE`.
2. The owner must be valid, else `E_INVARG`.
3. Each perms character must be one of `r`, `w`, `x`, `d` in either case,
   in any order; any other character is `E_INVARG`.
4. Leading spaces are stripped from the names string (trailing and repeated
   inner spaces are kept); if nothing remains
   (`""` or only spaces) it is `E_INVARG` and nothing changes.

Conformance: `builtins/verb_info_empty_names.yaml`,
`builtins/verb_setter_error_precedence.yaml`,
`builtins/verb_flags_descriptors_write_flag.yaml`.

---

## 4. Verb Arguments

### 4.1 verb_args

**Signature:** `verb_args(object, name_or_index) → LIST`

**Description:** Returns the verb's argument specification, which decides the
commands the verb answers.

**Parameters:**
- `name_or_index`: Verb descriptor (§2.2)

**Returns:** `{dobj, prep, iobj}`, the specs of the direct object, the
preposition and the indirect object.

**Object specs:**
| Value | The command's object must be |
|-------|---------|
| "this" | The object the verb is on |
| "none" | Absent |
| "any" | Anything, or absent |

**Preposition specs:**

`verb_args()` returns the full spec of one of fifteen prepositions, which have
these numbers:

| # | Spec returned by `verb_args()` |
|---|-------------------------------|
| 0 | "with/using" |
| 1 | "at/to" |
| 2 | "in front of" |
| 3 | "in/inside/into" |
| 4 | "on top of/on/onto/upon" |
| 5 | "out of/from inside/from" |
| 6 | "over" |
| 7 | "through" |
| 8 | "under/underneath/beneath" |
| 9 | "behind" |
| 10 | "beside" |
| 11 | "for/about" |
| 12 | "is" |
| 13 | "as" |
| 14 | "off/off of" |

The spec can also be `"none"` (the command must have no preposition) or `"any"`
(any preposition, or none).

**Args validation** (`add_verb()` and `set_verb_args()`):
- `args` must be a list of exactly three strings, else `E_TYPE`.
- `dobj` and `iobj` must be `"none"`, `"any"` or `"this"`, compared
  case-insensitively, else `E_INVARG`.
- `prep` may be `"none"` or `"any"` (case-insensitive), or a preposition
  given as:
  - any one of its alternatives, e.g. `"with"`, `"using"`, `"on top of"`,
    compared case-insensitively and with any number of spaces around the
    words; a leading `#` is ignored. The string is split into words as a command
    is, so `"\"with\""` and `"w\\ith"` are `with`, and `"\"on top\" of"` is
    `E_INVARG`;
  - a full spec such as `"with/using"` (only the text before the first `/`
    is matched);
  - its number as decimal digits, optionally after `#`: a string whose first
    character (after an optional `#`) is a digit and that is entirely a
    number from 0 to 14, so `"01"` is preposition 1. `"15"`, `"00015"`,
    `"-1"`, `"+1"`, `" 1"`, `"1 "` and `""` are `E_INVARG`. Only the low 32
    bits of the number are used, so `"4294967297"` is preposition 1.
- Any other `prep` string is `E_INVARG`.

Conformance: `builtins/numeric_preposition_range.yaml`,
`builtins/numeric_preposition_lexical.yaml`.

**Examples:**
```moo
verb_args($thing, "put")   => {"this", "in/inside/into", "any"}
// The command "put thing in box" calls it
```

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object
- E_VERBNF: Verb not found
- E_PERM: Verb not readable (§9.2)

---

### 4.2 set_verb_args

**Signature:** `set_verb_args(object, desc, args) → 0`

**Description:** Changes the verb's argument specification. Returns 0.

**Examples:**
```moo
set_verb_args(obj, "put", {"this", "in", "any"});
```

**Errors (in the order checked):**
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_TYPE / E_INVARG: Bad `args` (§4.1), checked before the verb is looked up
- E_VERBNF: Verb not defined on `object`
- E_PERM: Verb not writable (§9.3)

---

## 5. Verb Code

### 5.1 verb_code

**Signature:** `verb_code(object, name_or_index [, fully_paren [, indent]]) → LIST`

**Description:** Returns the verb's source code as a list of lines. A verb that has
never been programmed has no lines (`{}`).

**Parameters:**
- `name_or_index`: Verb descriptor (§2.2)
- `fully_paren`: If true, put parentheses around every operator expression that
  is an operand of another operator, except the right side of an assignment
  and the part of `a ? b | c` between `?` and `|` (default: false). Property
  references, calls, index expressions and list constructors get no
  parentheses; a map constructor does. If false, only
  the parentheses the grammar needs are written.
- `indent`: If true, indent nested blocks by two spaces per level (default:
  **true**)

Both flags may be of any type and are tested for truth. Anonymous objects are
accepted.

**Layout:** `verb_code()` does not return the text given to `set_verb_code()`:
each statement is on its own line, with standard spacing. Comments, blank lines,
redundant parentheses and the original line breaks are not kept, and `#0.foo`
and `#0:foo()` are shown as `$foo` and `$foo()`:

```moo
set_verb_code(o, "x", {"/* hi */ if (a+b*c) x=(1+2)+3; else return; endif"});
verb_code(o, "x")
  => {"if (a + b * c)", "  x = 1 + 2 + 3;", "else", "  return;", "endif"}
verb_code(o, "x", 1, 0)
  => {"if (a + (b * c))", "x = (1 + 2) + 3;", "else", "return;", "endif"}
```

**Float literals:** A float literal is printed with 15 significant digits
(`%.15g`), with `.0` appended when the result has neither `.` nor `e`. After
`set_verb_code(o, "fv", {"return {18.46744073709553614, 1.0000000000000002};"})`,
`verb_code(o, "fv")` is `{"return {18.4674407370955, 1.0};"}`.

Conformance: `builtins/set_verb_code_float_literal_precision.yaml`.

**Examples:**
```moo
verb_code($thing, "tell")
  => {"if (valid(this))", "  notify(this, @args);", "endif"}
```

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object, or a WAIF
- E_VERBNF: Verb not found
- E_PERM: Verb not readable (§9.2)

---

### 5.2 set_verb_code

**Signature:** `set_verb_code(object, desc, code) → LIST`

**Description:** Compiles `code` and makes it the verb's program.

**Parameters:**
- `desc`: Verb descriptor (§2.2)
- `code`: List of source lines. `{}` is an empty program.

**Returns:** `{}` on success, or a list of error strings when `code` does not
compile.

**Error format:** Each string is `"Line N:  message"` (two spaces after the
colon), where `N` counts from 1 through `code`. Compilation stops at the first
syntax error; other errors, such as an unknown builtin name or a `break`
outside a loop, are all collected, in order.

**Examples:**
```moo
errors = set_verb_code(obj, "greet", {"notify(player, \"Hello!\");"});
if (errors)
    notify(player, "Compile errors: " + toliteral(errors));
endif

set_verb_code(obj, "greet", {"return 5"})
  => {"Line 2:  syntax error"}
set_verb_code(obj, "greet", {"bar(1);", "foo(2);", "break;"})
  => {"Line 1:  Unknown built-in function: bar",
      "Line 2:  Unknown built-in function: foo",
      "Line 3:  No enclosing loop for `break' statement"}
```

A failed compile leaves the verb's existing program unchanged. A verb that is
already running continues with the program it started with; the next call uses
the new one.

With the compile-time option `LOG_CODE_CHANGES` (`options.h`, defined by
default), each successful change is logged as
`CODE_CHANGE: <programmer name> (#<programmer>) set verb #<object>:<names>`.

**Float literals:** The running verb sees the full double a float literal
denotes: after the `set_verb_code()` call in §5.1, `o:fv()` returns
`{18.46744073709553614, 1.0000000000000002}`, which is not equal to
`{18.4674407370955, 1.0}`. After the database is saved and loaded again, `o:fv()`
returns the 15-digit values that `verb_code()` shows. Float values in
properties are the same after loading as before saving.

**Errors (in the order checked):**
- E_TYPE: Any element of `code` is not a string (checked before anything
  else, including the object and the descriptor)
- E_TYPE: `object` is not a numbered object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object
- E_VERBNF: Verb not defined on `object`
- E_PERM: The task's permissions lack the programmer flag (a wizard without it
  is refused too), or the verb is not writable (§9.3)

---

## 6. Verb Management

### 6.1 add_verb

**Signature:** `add_verb(object, info, args) → INT`

**Description:** Adds a new verb to the end of the object's verb list and
returns its 1-based index. Names are not checked for uniqueness: adding
`"foo bar"` to an object that already has `"foo"` succeeds and creates a
second, separate verb. The new verb has no program: `verb_code()` returns
`{}`, and calling it returns 0. The caller does not need the programmer flag
for this builtin, only for `set_verb_code()`.

**Parameters:**
- `object`: Target object (numbered; anonymous is `E_TYPE`)
- `info`: `{owner, perms, names}`, validated as in §3.3
- `args`: `{dobj, prep, iobj}`, validated as in §4.1

**Examples:**
```moo
add_verb(obj, {player, "rxd", "greet"}, {"none", "none", "none"});  => 1
```

**Errors (in the order checked):**
- E_TYPE / E_INVARG: Bad `info` (§3.3)
- E_TYPE / E_INVARG: Bad `args` (§4.1)
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Object not writable by the caller, or a non-wizard names an owner
  other than itself

---

### 6.2 delete_verb

**Signature:** `delete_verb(object, desc) → 0`

**Description:** Removes a verb defined on the object. Returns 0.

**Examples:**
```moo
delete_verb(obj, "obsolete");
```

**Errors (in the order checked):**
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_TYPE: `object` is not a numbered object
- E_INVARG: Invalid object
- E_PERM: Object not writable by the caller. Permission is the object's `w`
  flag (or ownership of the object, or wizard), not the verb's owner or
  flags, and it is checked before the verb is looked up, so a missing verb
  on an unwritable object is `E_PERM`.
- E_VERBNF: Verb not defined on `object`

---

## 7. Verb Dispatch

### 7.1 call_function

**Signature:** `call_function(name, args...) → VALUE`

**Description:** Calls the built-in function named `name` (matched
case-insensitively) with the remaining arguments and returns its result. The
call is checked and behaves as a direct call would, including `E_ARGS` and
`E_TYPE` for that function's arguments and the `protect_<name>` redirection
(`spec/builtins/server.md` §2.4).

**Examples:**
```moo
call_function("length", "hello")   => 5
call_function("max", 1, 2, 3)      => 3
```

**Errors:**
- E_ARGS: No arguments
- E_TYPE: `name` is not a string
- E_INVARG: Unknown function (message `"Unknown built-in function"`, value
  `name`)
- Any error of the called function

---

### 7.2 respond_to

**Signature:** `respond_to(object, name) → LIST or INT`

**Description:** Tells whether `object:name()` would find a verb. The object and
its ancestors are searched, names match as in §2.2, and only verbs with the `x`
flag are found.

**Returns:**
- `{definer, names}` if a verb is found and the object is readable by the
  caller (the caller owns it, is a wizard, or it has the `r` flag): the object
  that defines the verb, and the verb's whole names string
- `1` if a verb is found but the object is not readable
- `0` if no verb is found

Anonymous objects are accepted.

**Examples:**
```moo
// parent #10 defines "x*yz w" with perms "xd"; #11 is its child
respond_to(#11, "xy")     => {#10, "x*yz w"}
respond_to(#11, "nope")   => 0
```

**Errors (in the order checked):**
- E_TYPE: `name` is not a string, or `object` is not an object
- E_INVARG: Invalid object, or a WAIF

---

## 8. Verb Context

Inside a verb, these variables are set automatically:

| Variable | Type | Description |
|----------|------|-------------|
| `this` | any | The value the verb was called on: an object, a WAIF, or for a verb on a `#0.<type>_proto` handler the value itself |
| `player` | OBJ | Initiating player |
| `caller` | any | `this` of the calling verb; the player for a command, `#-1` for a verb the server calls |
| `verb` | STR | Verb name as called |
| `args` | LIST | Arguments passed |
| `argstr` | STR | Original arg string |
| `dobj` | OBJ | Direct object: `#-1` if none was given, `#-2` if the text matches several objects, `#-3` if it matches none |
| `dobjstr` | STR | Direct object text |
| `iobj` | OBJ | Indirect object, as for `dobj` |
| `iobjstr` | STR | Indirect object text |
| `prepstr` | STR | Preposition text |

A verb call gives the called verb copies of the caller's current `argstr`,
`dobj`, `dobjstr`, `prepstr`, `iobj` and `iobjstr`. `player` is the caller's
`player` variable if the calling verb runs with wizard permissions; otherwise
it is the player the calling verb was itself given, whatever that verb has
assigned to the variable since.

---

## 9. Verb Permissions

### 9.1 Execution

A verb is found by a programmed call (`obj:verb()`, `pass()`) only if it has
the `x` flag; there is no owner or wizard bypass, and a verb without `x` is
skipped as if absent. Commands call verbs without `x` too (see `spec/objects.md` §5.4).

### 9.2 Read

`verb_info()`, `verb_args()`, `verb_code()` and `disassemble()` are allowed if:
- Caller owns the verb
- Caller is wizard
- Verb has 'r' permission

### 9.3 Write

`set_verb_info()`, `set_verb_args()` and `set_verb_code()` are allowed if:
- Caller owns the verb
- Caller is wizard
- Verb has 'w' permission

In every permission check in this file the caller is the task's permissions, as
`set_task_perms()` sets them.

---

## 10. Eval and Dynamic Execution

### 10.1 eval

**Signature:** `eval(line, ...) → LIST`

**Description:** Compiles its arguments, one or more strings taken as the lines
of one program, and runs the program inside the calling task.

**Returns:**
- `{1, value}` when the program finishes: the value of its `return` statement,
  or 0 if it ends without one. The value of a last expression is not returned.
- `{0, errors}` when it does not compile; nothing is run. `errors` is the list
  of strings `set_verb_code()` would return (§5.2).

An error raised while the program runs is not turned into a `{0, ...}` result.
It propagates to the caller of `eval()`.

**Environment:** In the program `player` is the player the calling verb was
given, `caller` is the calling verb's `this`, `this`, `dobj` and `iobj` are
`#-1`, `args` is `{}`, and
`verb`, `argstr`, `dobjstr`, `prepstr` and `iobjstr` are `""`. The caller's
variables are not visible. The program has the caller's task permissions, runs
as if its `d` flag were set, and uses the calling task's ticks and seconds
(`spec/builtins/tasks.md` §4.1). `pass()` in it is `E_INVIND`.

**Examples:**
```moo
eval("return 2 + 2;")              => {1, 4}
eval("x = 1;", "return x + 1;")    => {1, 2}
eval("2 + 2;")                     => {1, 0}
eval("syntax error")               => {0, {"Line 1:  syntax error"}}
eval("return undefined;")          // raises E_VARNF
```

**Errors (in the order checked):**
- E_ARGS: No arguments
- E_TYPE: The first argument is not a string
- E_PERM: The task's permissions lack the programmer flag
- E_TYPE: Another argument is not a string
- E_MAXREC: Too many nested verb calls

---

## 11. Disassembly

### 11.1 disassemble

**Signature:** `disassemble(object, name_or_index) → LIST`

**Description:** Returns a listing of the verb's compiled bytecode, as a list
of strings.

**Parameters:**
- `name_or_index`: Verb descriptor (§2.2)

**Format:** A verb whose code is `return length("hi");` gives:

```
Language version number: 17
First line number: 1

Main code vector:
=================
[Bytes for labels = 1, literals = 1, forks = 1, variables = 1, stack refs = 1]
[Maximum stack size = 1]
  0: 133 000               PUSH_LITERAL "hi"
  2: 016                 * MAKE_SINGLETON_LIST
  3: 012 026             * CALL_FUNC length
  5: 141                   RETURN
  6: 143                   DONE
```

- The first line gives the database format version the program was compiled
  with: 17 for `set_verb_code()`, and the version of the database file for a
  verb loaded from one. The second line is `First line number: 1`.
- Each code vector follows, after an empty string: the main one, then one per
  `fork` statement, headed `Forked code vector N:` with `N` counting from 0. A
  `fork` nested in another is numbered before the one that contains it.
  The heading is underlined, and two bracketed lines give the operand sizes in
  bytes and the maximum stack size.
- An instruction line has the offset of the instruction in its vector, its
  bytes in decimal (five to a line; further bytes go on continuation lines
  indented by four spaces, with the mnemonic on the last), `*` if the
  instruction costs a tick, the mnemonic, and its operands. Byte 145 introduces
  an extended opcode, whose number is the next byte.
- Variables, builtins and literals are shown by name or value. The
  literal that starts a `for` loop over a list is shown as
  `<literal type = 6>`.
- A verb that has never been programmed lists the single instruction `DONE`.

**Errors (in the order checked):**
- E_TYPE: `object` is not an object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object, or a WAIF
- E_VERBNF: Verb not found
- E_PERM: Verb not readable (§9.2)

Conformance: `builtins/verb_prop_builtin_precedence.yaml`.

---

## 12. Verb Cache

### 12.1 verb_cache_stats

**Signature:** `verb_cache_stats() → LIST`

**Description:** Returns statistics for the verb cache.

**Returns:** `{hits, negative_hits, misses, generation, histogram}`
- `hits`: Lookups answered from the cache with a verb, since server start
- `negative_hits`: Lookups answered from the cache with "no such verb"
- `misses`: Lookups not found in the cache
- `generation`: Number of times the cache has been emptied. Adding or deleting
  a verb, changing its names, flags or argument specification, recycling an
  object, and changing the parents of an object that has verbs or children
  each empty it. Changes made before the first verb call after the server starts
  are not counted.
- `histogram`: List of 17 counts of the cache's buckets by number of entries:
  element 1 counts the empty buckets, element 17 those with 16 or more entries.
  They add up to the number of buckets, 7507, or 0 before the first verb call
  after the server starts.

**Errors:**
- E_PERM: Caller is not a wizard

---

### 12.2 log_cache_stats

**Signature:** `log_cache_stats() → 0`

**Description:** Writes the hit, miss and generation counts and the histogram of
§12.1 to the server log, beginning with the line
`Verb cache stat summary: H hits, M misses, G generations`, and returns 0.

**Errors:**
- E_PERM: Caller is not a wizard
