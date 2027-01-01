# MOO Verb Built-ins

## Overview

Functions for managing object verbs (methods/code).

A wrong number of arguments is `E_ARGS`. An `info`, `args` or `code` argument
that is not a list is `E_TYPE`. Both are checked before anything in the error
lists below (Toast `verbs.cc` `register_verbs()`).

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

**Errors (in the order checked; Toast `execute.cc`, `OP_CALL_VERB`):**
- E_TYPE: The verb name is not a string
- E_INVIND: Invalid object
- E_TYPE: The value called on is not an object, and `#0` has no valid handler
  object for its type (`#0.int_proto`, `obj_proto`, `float_proto`,
  `str_proto`, `err_proto`, `list_proto` or `map_proto`)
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
  first parent (in order) on which a callable verb is found wins.
- The name looked up is the name the running verb was called by (`verb`),
  matched the same way an ordinary verb call matches: case-insensitively and
  with `*` wildcards in the parent verb's names. A parent verb named
  `gr*eet` or `GREET` answers `pass()` from a verb called as `greet`, and
  `verb` in the parent verb is still `"greet"`.
- Assigning to the variable `verb` or `this` does not change what `pass()`
  calls.
- `this` is unchanged, `caller` in the parent verb is `this`, and the task
  permissions are those of the parent verb's owner, as for any verb call.
- The arguments are exactly those given to `pass()`; `pass()` passes an empty
  list. Use `pass(@args)` to forward the caller's arguments.
- Common for inheritance chains

(Toast `execute.cc` `call_verb2()` with `do_pass`, `bf_pass()`; conformance
`builtins/pass_parent_verb_matching.yaml`, `language/pass_no_parent.yaml`.)

**Examples:**
```moo
// In child:describe()
result = pass();              // Call parent:describe()
result = pass("detailed");    // Call with different args
return result + " (extended)";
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
names string, e.g. `"th*row g*et t*ake"` for a verb with three names.
Anonymous objects are accepted.

**Examples:**
```moo
verbs($thing)   => {"tell", "look", "describe", ...}
```

**Errors:**
- E_TYPE: Argument is not an object
- E_INVARG: Invalid object, or a WAIF
- E_PERM: Object not readable (caller is not the object's owner, not a wizard,
  and the object lacks `r`)

---

### 2.2 Verb Descriptors

The verb builtins other than `verbs()`, `add_verb()` and `respond_to()` name a
verb on an object with a *descriptor*:

- A STR is a verb name. It is matched against the verbs **defined on the
  object itself**; inherited verbs are never found, so a verb that the
  object only inherits is `E_VERBNF` (including for `set_verb_info`,
  `set_verb_args`, `set_verb_code`, `delete_verb` and `disassemble`, which
  leave the ancestor's verb unchanged).
- Matching is the ordinary verb-name match: the names string is split on
  **spaces only** (a tab is part of a name, so a names string of one tab is
  one name), each name is compared case-insensitively, and `*` in a name
  marks the abbreviation point. A leading `:` is part of the name, so a verb
  named `":greet"` is not found by `"greet"`. The first verb in definition
  order whose names match wins; verbs whose first names are equal (`"foo"`
  and `"foo bar"`) stay separate verbs.
- `*` works as follows. `"gr*eet"` is matched by `gr`, `gre`, `gree` and
  `greet`, and by nothing shorter or longer. A `*` at the end of a name
  matches any continuation: `"foo*"` is matched by `foo` and by every string
  that starts with it, and `"*"` by every string. `"*foo"` is matched by `""`,
  `f`, `fo` and `foo`. With several `*`, the first one marks the shortest
  abbreviation (`"a*b*c"`: `a`, `ab`, `abc`).
- The names string itself, as `verbs()` or `verb_info()` returns it, also
  finds its own verb when passed back, because Toast compares the descriptor
  to the stored names string by identity before matching. A typed literal
  with the same text is not that string: `verb_info(o, "s es")` is
  `E_VERBNF` unless `"s es"` matches as a name. Neither is a copy made by
  `tostr()` or string concatenation. (Toast `utils.cc`
  `verbcasecmp()`; conformance `builtins/verb_descriptor_full_names.yaml`.)
- An INT is a 1-based index into the object's own verbs in definition order.
  An index of 0 or less raises `E_INVARG`; an index past the last verb
  raises `E_VERBNF`. Only the low 32 bits of a positive index are used, so
  4294967297 finds the first verb.
- Any other type raises `E_TYPE`.
- When `$server_options.support_numeric_verbname_strings` is true (default
  false; read on every call, so no `load_server_options()` is needed), a STR
  that is entirely a decimal number is also a **0-based** index: `"0"` is the
  first verb. A sign and leading zeros are accepted (`"+1"`, `"01"`), leading
  and trailing spaces are not, and `""` counts as 0. The first verb in
  definition order that either has that index or matches the string as a name
  wins. While the option is false, `"1"` is only ever a name.

(Toast `verbs.cc` `validate_verb_descriptor()`, `find_described_verb()`;
`db_verbs.cc` `db_find_defined_verb()`, `db_find_indexed_verb()`.)

**Object argument:** `verbs`, `verb_info`, `verb_code` and `disassemble`
accept any object, anonymous included. `add_verb`, `delete_verb`,
`set_verb_info`, `set_verb_args`, `set_verb_code` and `verb_args` require a
numbered object: an anonymous object (or a WAIF, or a non-object) is
`E_TYPE`, raised at the same point a non-object would be. An invalid
numbered object is `E_INVARG`, never `E_INVIND`. A WAIF given to `verbs`,
`verb_info`, `verb_code`, `disassemble` or `respond_to` is also `E_INVARG`, at
the point where an invalid object would be.

---

## 3. Verb Information

### 3.1 verb_info

**Signature:** `verb_info(object, name_or_index) → LIST`

**Description:** Returns verb metadata.

**Parameters:**
- `name_or_index`: Either a verb name (STR) or 1-based integer index (INT)

**Returns:** `{owner, perms, names}`
- `owner`: Object that owns the verb
- `perms`: Permission string
- `names`: Verb name(s) as space-separated string

**Verb aliases:**
- The `names` field contains all verb aliases separated by spaces
- Example: `"get take grab"` defines three aliases for the same verb
- All aliases invoke the same verb code
- Names need not be unique: an object may define several verbs with the same
  or overlapping names, and lookup takes the first in definition order

**Permission characters:**
| Char | Meaning |
|------|---------|
| r | Anyone may use `verb_info()`, `verb_args()`, `verb_code()` and `disassemble()` on it |
| w | Anyone may change it (§9.3) |
| x | Can be called from code (§9.1) |
| d | Errors are raised |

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
- E_PERM: Verb not readable (caller is not the verb owner, not a wizard, and
  the verb lacks `r`)

---

### 3.2 set_verb_info

**Signature:** `set_verb_info(object, desc, info) → 0`

**Description:** Changes verb metadata. Returns 0.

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
- E_PERM: Verb not writable (caller is not the verb owner, not a wizard, and
  the verb lacks `w`), or a non-wizard names an owner different from the
  verb's current owner. The `w` flag lets a non-owner change perms and
  names, but never the owner.

---

### 3.3 Verb Info Validation

`add_verb()` and `set_verb_info()` validate `info` the same way (Toast
`verbs.cc` `validate_verb_info()`):

1. It must be a list of exactly three elements `{OBJ, STR, STR}`; any other
   shape or element type is `E_TYPE`. An anonymous object as owner is
   `E_TYPE`.
2. The owner must be valid, else `E_INVARG`.
3. Each perms character must be one of `r`, `w`, `x`, `d` in either case,
   in any order; any other character is `E_INVARG`.
4. Leading spaces are stripped from the names string (trailing and repeated
   inner spaces are kept); if nothing remains
   (`""` or only spaces) it is `E_INVARG` and nothing changes.

(Conformance `builtins/verb_info_empty_names.yaml`,
`builtins/verb_setter_error_precedence.yaml`,
`builtins/verb_flags_descriptors_write_flag.yaml`.)

---

## 4. Verb Arguments

### 4.1 verb_args

**Signature:** `verb_args(object, name_or_index) → LIST`

**Description:** Returns verb argument specification.

**Parameters:**
- `name_or_index`: Either a verb name (STR) or 1-based integer index (INT)

**Returns:** `{dobj, prep, iobj}`
- `dobj`: Direct object spec
- `prep`: Preposition spec
- `iobj`: Indirect object spec

**Object specs:**
| Value | Meaning |
|-------|---------|
| "this" | This object |
| "none" | No object |
| "any" | Any object |

**Preposition specs:**

The preposition field in `verb_args()` returns the full slash-separated spec
(e.g., `"with/using"`). Toast's fifteen prepositions, by number:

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

Plus `"none"` (no preposition) and `"any"` (any preposition).

**Args validation** (`add_verb()` and `set_verb_args()`, Toast `verbs.cc`
`validate_verb_args()`, `db_verbs.cc` `db_match_prep()`):
- `args` must be a list of exactly three strings, else `E_TYPE` (an object
  or integer element is `E_TYPE`).
- `dobj` and `iobj` must be `"none"`, `"any"` or `"this"`, compared
  case-insensitively, else `E_INVARG`.
- `prep` may be `"none"` or `"any"` (case-insensitive), or a preposition
  given as:
  - any one of its alternatives, e.g. `"with"`, `"using"`, `"on top of"`,
    compared case-insensitively and with any number of spaces around the
    words; a leading `#` is ignored;
  - a full spec such as `"with/using"` (only the text before the first `/`
    is matched);
  - its number as decimal digits, optionally after `#`: a string whose first
    character (after an optional `#`) is a digit and that is entirely a
    number from 0 to 14, so `"01"` is preposition 1. `"15"`, `"00015"`,
    `"-1"`, `"+1"`, `" 1"`, `"1 "` and `""` are `E_INVARG`. Only the low 32
    bits of the number are used, so `"4294967297"` is preposition 1.
  Anything else is `E_INVARG`.
- The stored preposition is the number; `verb_args()` always returns the
  full spec from the table above.

(Conformance `builtins/numeric_preposition_range.yaml`,
`builtins/numeric_preposition_lexical.yaml`.)

**Examples:**
```moo
verb_args($thing, "put")   => {"this", "in/inside/into", "any"}
// Matches: "put thing in box"
```

**Errors (in the order checked):**
- E_TYPE: `object` is not a numbered object (checked before the descriptor;
  an anonymous object is `E_TYPE` even with a descriptor of 0)
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object
- E_VERBNF: Verb not found
- E_PERM: Verb not readable

---

### 4.2 set_verb_args

**Signature:** `set_verb_args(object, desc, args) → 0`

**Description:** Changes verb argument specification. Returns 0.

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
- E_PERM: Verb not writable (not the verb owner, not a wizard, and no `w`
  flag)

---

## 5. Verb Code

### 5.1 verb_code

**Signature:** `verb_code(object, name_or_index [, fully_paren [, indent]]) → LIST`

**Description:** Returns verb source code as list of lines. A verb that has
never been programmed has no lines (`{}`).

**Parameters:**
- `name_or_index`: Verb descriptor (§2.2)
- `fully_paren`: If true, put parentheses around every operator expression that
  is an operand of another operator, except the right side of an assignment
  and the part of `a ? b | c` between `?` and `|` (default: false). If false,
  only the parentheses the grammar needs are written.
- `indent`: If true, indent nested blocks by two spaces per level (default:
  **true**; Toast `verbs.cc` `bf_verb_code()`)

Both flags may be of any type and are tested for truth. Anonymous objects are
accepted.

**Layout:** The lines are generated from the compiled program (Toast
`unparse.cc` `unparse_program()`), one statement to a line with standard
spacing. Comments, blank lines, redundant parentheses and the original line
breaks are not kept, and `#0.foo` and `#0:foo()` are shown as `$foo` and
`$foo()`:

```moo
set_verb_code(o, "x", {"/* hi */ if (a+b*c) x=(1+2)+3; else return; endif"});
verb_code(o, "x")
  => {"if (a + b * c)", "  x = 1 + 2 + 3;", "else", "  return;", "endif"}
verb_code(o, "x", 1, 0)
  => {"if (a + (b * c))", "x = (1 + 2) + 3;", "else", "return;", "endif"}
```

**Float literals:** `verb_code()` decompiles the stored program; it does not
return the source text given to `set_verb_code()`. A float literal is
printed with `%.15g` (15 significant digits), with `.0` appended when the
result has neither `.` nor `e` (Toast `list.cc` `unparse_value()`, called
from `unparse.cc` for `EXPR_VAR`). So after
`set_verb_code(o, "fv", {"return {18.46744073709553614, 1.0000000000000002};"})`,
`verb_code(o, "fv")` is `{"return {18.4674407370955, 1.0};"}` (conformance
`builtins/set_verb_code_float_literal_precision.yaml`). The program itself
keeps the exact doubles (see §5.2).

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
- E_PERM: Verb not readable

---

### 5.2 set_verb_code

**Signature:** `set_verb_code(object, desc, code) → LIST`

**Description:** Compiles `code` and makes it the verb's program.

**Parameters:**
- `desc`: Verb descriptor (§2.2)
- `code`: List of source lines. `{}` is an empty program.

**Returns:** Empty list `{}` on success, or list of error strings on compile failure.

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

**Float literals:** A float literal is compiled to the full double its
spelling denotes, and the running verb sees that exact value: after the
`set_verb_code()` call in §5.1, `o:fv()` returns
`{18.46744073709553614, 1.0000000000000002}`, which is not equal to
`{18.4674407370955, 1.0}`, even though `verb_code()` shows 15 digits
(conformance `builtins/set_verb_code_float_literal_precision.yaml`). In
Toast this lasts as long as the program stays in memory: the database stores
verb programs as their decompiled text (`db_io.cc` `dbio_write_program()`
calls `unparse_program()`), so after a restart such a literal is the 15-digit
value. (Float *values* in properties are written with `%.19g`, `db_io.cc`
`dbio_write_float()`.)

**Errors (in the order checked):**
- E_TYPE: Any element of `code` is not a string (checked before anything
  else, including the object and the descriptor)
- E_TYPE: `object` is not a numbered object
- E_TYPE / E_INVARG: Bad descriptor (§2.2)
- E_INVARG: Invalid object
- E_VERBNF: Verb not defined on `object`
- E_PERM: The task's permissions lack the programmer flag (a wizard without it
  is refused too), or the verb is not
  writable (not the verb owner, not a wizard, and no `w` flag). A verb with
  `w` can be reprogrammed by any programmer.

---

## 6. Verb Management

### 6.1 add_verb

**Signature:** `add_verb(object, info, args) → INT`

**Description:** Adds a new verb to the end of the object's verb list and
returns its 1-based index (Toast `verbs.cc` `bf_add_verb()` returns
`db_add_verb()`'s result). Names are not checked for uniqueness: adding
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

(Toast `execute.cc` `bf_call_function()`.)

---

### 7.2 respond_to

**Signature:** `respond_to(object, name) → LIST or INT`

**Description:** Tells whether `object:name()` would find a verb. The lookup is
that of a verb call: the object and its ancestors, matching names as in §2.2,
and only verbs with the `x` flag.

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

(Toast `verbs.cc` `bf_respond_to()`.)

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
assigned to the variable since. (Toast
`execute.cc` `call_verb2()`.)

---

## 9. Verb Permissions

### 9.1 Execution

A verb is found by a programmed call (`obj:verb()`, `pass()`) only if it has
the `x` flag; there is no owner or wizard bypass, and a verb without `x` is
skipped as if absent (Toast `db_verbs.cc` `find_verbdef_by_name()` with
`check_x_bit`). Command dispatch ignores `x` (see `spec/objects.md` §5.4).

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

`set_verb_info()` by a non-wizard must also keep the verb's owner (§3.2), and
`set_verb_code()` also needs the programmer flag (§5.2). Adding and deleting
verbs depends on the object, not the verb (§6). In every check the caller is
the task's permissions, `task_perms()`.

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

(Toast `verbs.cc` `bf_eval()`, `execute.cc` `setup_activ_for_eval()`.)

---

## 11. Disassembly (ToastStunt)

### 11.1 disassemble

**Signature:** `disassemble(object, name_or_index) → LIST`

**Description:** Returns a listing of the verb's compiled bytecode, as a list
of strings.

**Parameters:**
- `name_or_index`: Either a verb name (STR) or 1-based integer index (INT)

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

- The first two lines give the database format version the program was compiled
  for and the number of its first line.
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
- Variables, builtins and literals are shown by name or value. Literals other
  than INT, FLOAT, OBJ, STR and ERR are shown as `<literal type = N>`.
- A verb that has never been programmed lists the single instruction `DONE`.

Byte values, builtin numbers and the choice of instructions depend on the
server version.

The verb is found as in §2.2 (defined on the object itself; an inherited verb
is `E_VERBNF`). Anonymous objects are accepted. Not wizard-only: errors are,
in order, E_TYPE (not an object), E_TYPE / E_INVARG (bad descriptor),
E_INVARG (invalid object or WAIF), E_VERBNF, E_PERM (verb not readable). (Toast
`disassemble.cc` `bf_disassemble()`; conformance
`builtins/verb_prop_builtin_precedence.yaml`.)

---

## 12. Verb Cache (ToastStunt)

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
  each empty it.
- `histogram`: List of 17 counts of hash buckets by number of entries: element
  1 counts the empty buckets, element 17 those with 16 or more entries. They
  add up to the table size, 7507.

**Errors:**
- E_PERM: Caller is not a wizard

(Toast `extensions.cc` `bf_verb_cache_stats()`, `db_verbs.cc`
`db_verb_cache_stats()`.)

---

### 12.2 log_cache_stats

**Signature:** `log_cache_stats() → INT`

**Description:** Writes the hit, miss and generation counts and the histogram of
§12.1 to the server log, beginning with the line
`Verb cache stat summary: H hits, M misses, G generations`, and returns 0.

**Errors:**
- E_PERM: Caller is not a wizard
