# MOO Type System Specification

## Overview

MOO is a dynamically-typed language with 10 value types.

---

## 1. Type Enumeration

| Type Code | Name | Description |
|-----------|------|-------------|
| 0 | INT | 64-bit signed integer |
| 1 | OBJ | Object reference (object ID) |
| 2 | STR | String of bytes |
| 3 | ERR | Error code |
| 4 | LIST | Heterogeneous ordered collection |
| 9 | FLOAT | 64-bit floating point |
| 10 | MAP | Key-value dictionary |
| 12 | ANON | Anonymous object reference, without an object number |
| 13 | WAIF | Object made by `new_waif()`, without an object number |
| 14 | BOOL | Boolean (true/false) |

`typeof(^)` and `typeof($)` inside the brackets of an empty map are 6
(Section 5.3).

---

## 2. Type Details

### 2.1 INT (Integer)

**Range:** -9,223,372,036,854,775,808 to 9,223,372,036,854,775,807 (64-bit signed)

**Overflow behavior:** `+`, `-`, `*`, `^`, unary `-` and integer literals do not
check for overflow and raise no error. Results wrap modulo 2^64:
`9223372036854775807 + 1` is `-9223372036854775808`, and the literal
`9223372036854775808` is `-9223372036854775808`. Division of
`-9223372036854775808` by `-1` also wraps, to itself.

**Literals:**
```moo
42
-17
0
9223372036854775807
```

### 2.2 FLOAT (Floating Point)

**Precision:** IEEE 754 double (64-bit): 53 bits of mantissa, so
`2.0 ^ 53 + 1.0` is `2.0 ^ 53`, and a largest value of about `1.79769313486232e+308`

**Literals:**
```moo
3.14
-2.5
1.0e10
6.022e23
1e-9
.5
```

**Display:** `tostr()` and `toliteral()` print 15 significant digits without
trailing zeros, in exponent form below `0.0001` and from `1e+15` up, and add `.0`
when the text has neither a `.` nor an `e`: `1.0`, `0.3`, `1e-09`, `1e+15`. Two
unequal floats can therefore print alike (`0.1 + 0.2` prints `0.3`).

**Special values:**
- Division or modulo by zero (INT or FLOAT): raises `E_DIV`
- `+`, `-`, `*`, `/` or `^` with a result too large for a FLOAT: raises
  `E_FLOAT`, for example `1.0e308 * 1.0e308`
- `^` also raises `E_FLOAT` on a domain error or an underflow to zero
  (operators.md Section 12); the other operators underflow silently, so
  `1e-300 * 1e-300` is `0.0`
- `sqrt(-1.0)` and other builtin domain errors raise `E_INVARG`
  (builtins/math.md)
- `%` does not check its result: `1.7e308 % 1.79e308` is NaN
- `parse_json("\"inf|float\"", "embedded-types")` returns an infinity, and the
  same call with `nan` a NaN (builtins/math.md Section 6.1)
- `-0.0` exists, equals `0.0`, and prints as `-0.0`. When one program
  contains both, each has the sign of the first one written: `{0.0, -0.0}` gives
  `{0.0, 0.0}` and `{-0.0, 0.0}` gives `{-0.0, -0.0}`

### 2.3 STR (String)

**Encoding:** Strings are byte sequences. An index names one byte, not one
character: in UTF-8 text, `length("日")` is `3` and `"日"[1]` is the byte 0xE6.
Strings do not hold NUL bytes: `chr(0)` is `""`, and `decode_binary("a~00b")` is
`{"a", 0, "b"}`.

**Literals:**
```moo
"hello"
"quote: \"nested\""
""
```

**Escapes:** In a string literal a backslash makes the next character literal.
There are no other escape sequences:

| Sequence | Meaning |
|----------|---------|
| `\\` | Backslash |
| `\"` | Double quote |
| `\` followed by any other character | That character (`"\n"` is `"n"`) |

### 2.4 OBJ (Object Reference)

**Format:** Object ID as signed integer

**Literals:**
```moo
#0
#-1
#12345
```

An OBJ value is only a number: it may name an object that does not exist, which
`valid()` tests.

**Special objects:**
- `#0` - System object; `$name` means `#0.name`
- `#-1` - nothing: the `location` of an object that is nowhere, and `dobj` in a
  command without a direct object
- `#-2` - ambiguous match: `dobj` when the words match more than one object
- `#-3` - failed match: `dobj` when the words match no object

`valid()` is `0` for the three negative numbers.

### 2.5 ERR (Error Code)

**19 error codes:**

| Error | Value | `tostr()` text | Raised, for example, by |
|-------|-------|----------------|-------------------------|
| E_NONE | 0 | No error | `raise(E_NONE)` |
| E_TYPE | 1 | Type mismatch | `1 + "a"` |
| E_DIV | 2 | Division by zero | `1 / 0` |
| E_PERM | 3 | Permission denied | A programmer's `shutdown()` |
| E_PROPNF | 4 | Property not found | `#0.nosuch` |
| E_VERBNF | 5 | Verb not found | `#0:nosuch()` |
| E_VARNF | 6 | Variable not found | Reading a variable before its first assignment |
| E_INVIND | 7 | Invalid indirection | `#-1.name` and `#-1:foo()` |
| E_RECMOVE | 8 | Recursive move | `move(o, o)` |
| E_MAXREC | 9 | Too many verb calls | A verb that calls itself without end |
| E_RANGE | 10 | Range error | `{1}[2]` and `[1 -> 2][3]` |
| E_ARGS | 11 | Incorrect number of arguments | `length()` and `{a, b} = {1}` |
| E_NACC | 12 | Move refused by destination | A programmer's `move()` to an object whose `:accept` returns `0` |
| E_INVARG | 13 | Invalid argument | `parent(#-1)` |
| E_QUOTA | 14 | Resource limit exceeded | A value over the size limit (Section 2.6) |
| E_FLOAT | 15 | Floating-point arithmetic error | `1e308 * 10.0` |
| E_FILE | 16 | File error | `file_open()` of a missing file |
| E_EXEC | 17 | Exec error | `exec()` of a program that exits without reading 4 MB of input |
| E_INTRPT | 18 | Interrupted | A server restart during an `exec()` call |

The value is what `toint()` returns.

**Literals:**
```moo
E_TYPE
E_RANGE
E_PERM
```

### 2.6 LIST (List)

**Characteristics:**
- Heterogeneous (mixed types allowed)
- Lists can hold lists
- Value semantics (Section 5.4)

**Literals:**
```moo
{}                      /* Empty list */
{1, 2, 3}              /* Integers */
{"a", "b", "c"}        /* Strings */
{1, "two", #3}         /* Mixed types */
{{1, 2}, {3, 4}}       /* Nested */
{@other, 5}            /* Splice */
```

**Indexing:**
```moo
list[1]                /* First element */
list[$]                /* Last element */
list[^]                /* First element */
list[2..4]             /* Sublist (inclusive) */
list[^..$]             /* Entire list */
```

**Limits:** A list built by a literal, splice, concatenation, index or range
assignment, or a list builtin such as `listappend()` may not have a `value_bytes()` size above
`$server_options.max_list_value_bytes`. Maps have `max_map_value_bytes` and
strings have `max_string_concat` (a length in bytes). Each has the default
`64537861`. A positive setting below 1021 is raised to 1021; a setting of zero or
less, or one above 2147482626, is taken as 2147482626.

Exceeding a limit raises `E_QUOTA` if `$server_options.max_concat_catchable` is
true. By default it is not, and the task is aborted with `Task ran out of
seconds`; no `except`, `finally` or catch expression in it runs. A change of
these options has no effect until `load_server_options()` is called.

### 2.7 MAP (Dictionary)

**Characteristics:**
- Keys: any type except LIST and MAP (INT, FLOAT, STR, OBJ, ERR, BOOL, ANON,
  WAIF). A LIST or MAP key raises E_TYPE.
- Values: Any type
- Ordered by key, not by insertion: iteration, `mapkeys()`, `mapvalues()`, and
  `^`/`$` all follow key order
- Value semantics (Section 5.4)
- Lookup is type-strict and case-insensitive for strings: `1`, `1.0` and `true`
  are three different keys, `"a"` and `"A"` are the same key

**Key order:**
- Keys of different types order by type: INT < OBJ < ERR < FLOAT < BOOL < STR <
  ANON < WAIF. This is not `typeof()` order.
- INT and OBJ keys order numerically across the full 64-bit range (`#1` and
  `#4294967297` are distinct and ordered).
- FLOAT keys order numerically; ERR keys by code.
- STR keys order without regard to letter case.
- BOOL keys order `false` before `true`: `[true -> 1, false -> 0]` and
  `[false -> 0, true -> 1]` are the same map with keys `{false, true}`.
- The order of two WAIF keys or two ANON keys does not depend on the order of
  insertion.

(Conformance `language/map_authority.yaml`.)

**Literals:**
```moo
[]                          /* Empty map */
["name" -> "Alice"]         /* String key */
[1 -> "one", 2 -> "two"]    /* Integer keys */
["nested" -> ["a" -> 1]]    /* Nested maps */
```

**Access:**
```moo
map["key"]                  /* Get value; E_RANGE if the key is absent */
map["key"] = value          /* Set value, adding the key if absent */
maphaskey(map, "key")       /* Check whether a key exists */
value in map                /* Position of the first entry with this VALUE, or 0 */
```

### 2.8 BOOL (Boolean)

**Values:** `true` or `false`

**Spelling:**
```moo
true
false
```

`true` and `false` are not literals or keywords: they are predefined variables
(Section 6.2). They can be reassigned like any variable; `x = true = {}` assigns
`{}` to both (conformance `language/expression_codes_and_defaults.yaml`).

**Equality with INT:** `true == 1` and `false == 0` are 1, also inside lists and
maps and in `equal()` and `in`. Other INTs do not equal a BOOL (`true == 2` is
0), and neither do FLOATs (`true == 1.0` is 0). Map key lookup does not apply
this rule.

BOOL is not a number: arithmetic, bitwise operators and list indexing raise
E_TYPE on it. Comparison, `!` and `in` return INT, not BOOL.

**Truthiness**, used by `if`, `while`, `? |`, `&&`,
`||` and `!`:

| Type | True when |
|------|-----------|
| INT | not `0` |
| FLOAT | not `0.0` (`-0.0` is false) |
| STR | not empty (`"0"` is true) |
| LIST | not empty |
| MAP | not empty |
| BOOL | `true` |
| OBJ | never, even for a valid object |
| ERR | never |
| ANON | never |
| WAIF | never |

`if (player)` does not run its body; `if (valid(player))` does when `player` is a
valid object.

### 2.9 WAIF (Lightweight Object)

**Characteristics:**
- Takes its verbs and properties from a class object
- Reference identity: two separately created WAIFs are unequal; an alias is equal to its source
- Aliases share property mutation in place
- Properties are accessible with ordinary `.` syntax
- Freed when the last reference is dropped; `waif_stats()` then no longer counts it

The receiver of the verb that calls `new_waif()` is the WAIF class, and the
current programmer is the WAIF owner. Calling `new_waif()` after recycling that
receiver raises `E_INVIND`; calling it from a verb on an anonymous object raises
`E_INVARG`. The intrinsic `class` and `owner` properties are
fixed at construction; the intrinsic `wizard` and `programmer` properties read
as `0`. Assigning any of the four raises `E_PERM`. Other WAIF properties are
defined on the class with a `:` prefix (`:name` on the class is `w.name`), and
verbs likewise (`w:look()` calls `:look` on the class). `w.name` raises
`E_PROPNF` if the class does not define `:name`, and `E_INVIND` if the class has
been recycled.

Assigning to a WAIF property a value that refers to that same WAIF, directly or
through lists, maps (keys or values) or other WAIFs, raises `E_RECMOVE`.

String forms are fixed:

```moo
tostr(w)      => "[[waif]]"
toliteral(w)  => "[[class = #<class>, owner = #<owner>]]"
```

**Creation:**
```moo
/* A class verb named "new" containing:  return new_waif(); */
add_property(waif_class, ":name", "", {player, ""});
w = waif_class:new();
w.name = "example";
```

(Conformance `language/waif_authority.yaml`.)

### 2.10 ANON (Anonymous Object Reference)

An ANON value refers to an object that has no object number. It is created by
`create()` with a true `anonymous` argument (builtins/objects.md) and has no
literal. Two ANON values are equal when they refer to the same object. Copies
refer to the same object, so property changes are seen through all of them.
ANON values have the string form
`*anonymous*` from both `tostr()` and `toliteral()`.

---

## 3. Type Coercion

### 3.1 Automatic Coercion

MOO performs minimal automatic coercion:

| Context | Rule |
|---------|------|
| Boolean | See truthiness (Section 2.8) |
| String concat | Numbers are not converted: `"a" + 1` → `E_TYPE` |
| Arithmetic | INT with FLOAT → `E_TYPE`, except FLOAT `^` INT |
| `==`, `!=`, `in` | INT never equals FLOAT; BOOL equals INT `1` or `0` |
| `<`, `<=`, `>`, `>=` | Different types → `E_TYPE` |

### 3.2 Explicit Conversion Functions

| Function | Input | Output |
|----------|-------|--------|
| `toint(x)` | INT, FLOAT, STR, OBJ, ERR, BOOL | INT |
| `tofloat(x)` | INT, FLOAT, STR, OBJ, ERR | FLOAT |
| `toobj(x)` | INT, FLOAT, STR, OBJ, ERR, BOOL | OBJ |
| `tostr(x, ...)` | Any | STR |
| `toliteral(x)` | Any | STR (MOO literal) |

An unparseable string gives `0` from `toint()` and `#0` from `toobj()`, but
raises `E_INVARG` from `tofloat()`. See builtins/types.md for the full rules.

**Examples:**

```moo
toint("42")      => 42
toint(3.7)       => 3         /* Truncates */
toint(#5)        => 5
toint(E_TYPE)    => 1

tofloat("3.14")  => 3.14
tofloat(42)      => 42.0

tostr(42)        => "42"
tostr(3.14)      => "3.14"
tostr(#5)        => "#5"
tostr(E_TYPE)    => "Type mismatch"
tostr({1,2})     => "{list}"

toobj(5)         => #5
toobj("#5")      => #5

toliteral(42)    => "42"
toliteral("hi")  => "\"hi\""
toliteral({1})   => "{1}"
toliteral(E_TYPE) => "E_TYPE"
```

---

## 4. Operator Type Rules

### 4.1 Arithmetic Operators

| Operator | Left | Right | Result |
|----------|------|-------|--------|
| `+` | INT | INT | INT |
| `+` | FLOAT | FLOAT | FLOAT |
| `+` | STR | STR | STR (concat) |
| `+` | LIST | LIST | LIST (concat) |
| `+` | LIST | any other type | LIST (value appended) |
| `-` | INT | INT | INT |
| `-` | FLOAT | FLOAT | FLOAT |
| `*` | INT | INT | INT |
| `*` | FLOAT | FLOAT | FLOAT |
| `/` | INT | INT | INT (truncate) |
| `/` | FLOAT | FLOAT | FLOAT |
| `%` | INT | INT | INT (floored) |
| `%` | FLOAT | FLOAT | FLOAT (floored) |
| `^` | INT | INT | INT |
| `^` | FLOAT | INT | FLOAT |
| `^` | FLOAT | FLOAT | FLOAT |

Every other combination raises `E_TYPE`. Unary `-` takes INT or FLOAT.

**Errors:**
- `E_TYPE`: Incompatible operand types
- `E_DIV`: Division or modulo by zero, or INT `0` to a negative INT power
- `E_FLOAT`: FLOAT result out of range (Section 2.2)
- `E_QUOTA`: Concatenation over the size limit (Section 2.6)

### 4.2 Comparison Operators

All comparison operators return INT `1` or `0`; `in` returns an INT position.

| Operator | Types | Behavior |
|----------|-------|----------|
| `==` | Any | Equal; strings ignore case |
| `!=` | Any | Not equal |
| `<` `<=` `>` `>=` | INT, FLOAT, OBJ, ERR, STR; both the same type | Ordering; strings ignore case |
| `in` | Any in LIST or MAP; STR in STR | Position, or 0 |

LIST and MAP operands of the ordering operators raise `E_TYPE`, as do operands
of different types. Two BOOL, two ANON or two WAIF values always compare as
equal in order: `<` and `>` return 0, `<=` and `>=` return 1 (operators.md
Section 9.2).

**`in` operator:**
```moo
2 in {1, 2, 3}        => 2    /* Index in the list */
5 in {1, 2, 3}        => 0    /* Not found */
"bc" in "abcd"        => 2    /* Position of the substring */
"b" in ["x" -> "a", "y" -> "b"]  => 2    /* Second entry has the VALUE "b" */
"key" in ["key" -> 1] => 0    /* Keys are not searched; use maphaskey() */
```

### 4.3 Logical Operators

| Operator | Behavior |
|----------|----------|
| `\|\|` | Short-circuit OR, returns the left value if true, else the right value |
| `&&` | Short-circuit AND, returns the left value if false, else the right value |
| `!` | Logical NOT, returns 0 or 1 |

### 4.4 Bitwise Operators

Only valid on INT:

| Operator | Name |
|----------|------|
| `\|.` | Bitwise OR |
| `&.` | Bitwise AND |
| `^.` | Bitwise XOR |
| `~` | Bitwise NOT (unary) |
| `<<` | Left shift |
| `>>` | Right shift (logical: zero bits enter at the top) |

---

## 5. Collection Semantics

### 5.1 1-Based Indexing

Lists and strings use 1-based indexing:

```moo
list = {10, 20, 30};
list[1]   => 10      /* First element */
list[3]   => 30      /* Third element */
list[0]   => E_RANGE /* Error! */
list[4]   => E_RANGE /* Error! */

str = "hello";
str[1]    => "h"     /* First character */
str[5]    => "o"     /* Fifth character */
```

**Index validity:**
- Valid indices are 1 through `length(list)`; any other INT, 0 and negative
  numbers included, raises E_RANGE
- An index that is not an INT raises E_TYPE

### 5.2 Range Indexing

Ranges are inclusive on both ends:

```moo
list = {1, 2, 3, 4, 5};
list[2..4]    => {2, 3, 4}
list[1..1]    => {1}           /* Single-element range */
list[3..1]    => {}            /* Reverse range returns empty list */
list[^..$]    => {1, 2, 3, 4, 5}  /* Entire list */

str = "hello";
str[2..4]     => "ell"
```

**Range bounds checking:**

For range indexing `list[start..end]` (and strings alike):
- If `start > end`, return an empty list `{}` (or `""`), whatever the bounds
  are: `list[100..2]` is `{}`
- Otherwise, if `start < 1`, `start > length(list)`, `end < 1`, or
  `end > length(list)`, raise E_RANGE
- Bounds are not clamped: `list[2..100]` on a 5-element list raises E_RANGE
- A bound that is not an INT raises E_TYPE, before any range check

Range *assignment* uses looser bounds; see
operators.md Section 2.3.

For a map, the endpoints are keys. If `start` orders after `end` (key order,
Section 2.7) the result is `[]`; otherwise both endpoints must be keys present
in the map, or E_RANGE is raised. A LIST or MAP endpoint raises E_TYPE.

### 5.3 Special Index Markers

| Marker | Meaning | Context |
|--------|---------|---------|
| `^` | first boundary | Index or range |
| `$` | last boundary | Index or range |

**Evaluation:** In a list or string `^` is `1`, or `0` when the value is empty,
and `$` is the length. In a map they are the first and last key in key order, in
index and range position alike; on an empty map `[^]`, `[$]` and `[^..$]` raise
E_RANGE. They refer to the innermost bracketed value:
`{1, 2, 3}[{1, 2}[$]]` is `2`. Applied to any other type they raise E_TYPE, with a
message such as `Type mismatch (expected string, list or map; got integer)`.

In an empty map `^` and `$` have a value of none of the types of Section 1. An
expression inside the brackets can use it before the index fails: `typeof(^)` is
6, it is false, and `toliteral(^)` is `">>Unknown value<<"`. A variable it is assigned to reads as unset
(E_VARNF). **`tostr(^)` there stops the server with a panic.**

Example:
```moo
list = {1, 2, 3};
list[2..$]    => {2, 3}      /* $ = 3 */
list[5..$]    => {}          /* start > end, so empty */
""[^..$]      => E_RANGE     /* ^ = 0, $ = 0: [0..0] is out of range */
""[1..$]      => ""          /* [1..0] is empty */
{}[^..$]      => E_RANGE
x = {}; x[^..$] = {1};       /* x = {1}: range assignment accepts [0..0] */
```

(Conformance `language/caret_empty_sequence.yaml`.)

### 5.4 Value Semantics

Strings, lists and maps are values. Assigning one to a variable, passing it as
an argument or storing it in another value behaves as a copy, and changing one
copy never changes another, at any nesting depth:

```moo
a = {1, 2, 3};
b = a;
b[1] = 99;
/* a = {1, 2, 3}, b = {99, 2, 3} */

a = {{1, 2}, {3, 4}};
c = a;
c[1][1] = 99;
/* a = {{1, 2}, {3, 4}}, c = {{99, 2}, {3, 4}} */
```

ANON and WAIF
values are references: a property change is seen through every copy, including
copies held inside lists and maps.

---

## 6. Type Checking

### 6.1 typeof() Function

```moo
typeof(42)       => 0  (INT)
typeof(#5)       => 1  (OBJ)
typeof("hi")     => 2  (STR)
typeof(E_TYPE)   => 3  (ERR)
typeof({1,2})    => 4  (LIST)
typeof(3.14)     => 9  (FLOAT)
typeof([])       => 10 (MAP)
typeof(create($nothing, 1))  => 12 (ANON)
typeof(some_waif)            => 13 (WAIF), for a variable holding a WAIF
typeof(true)     => 14 (BOOL)
```

### 6.2 Type Constants

For comparison with `typeof()`:

```moo
INT   = 0
NUM   = 0
OBJ   = 1
STR   = 2
ERR   = 3
LIST  = 4
FLOAT = 9
MAP   = 10
ANON  = 12
WAIF  = 13
BOOL  = 14
true  = true
false = false
```

These names are not keywords, and like all variable names they ignore case. They
are predefined local variables that every activation (verb call, `eval()`, forked
task) starts with set to the values above. A program can assign them like any variable; the new
value lasts for the rest of that activation, a `fork` body inherits the value
current when the fork statement ran, and a called verb starts with the original
values. A name that the program assigns only later, or in a branch not taken, still
has the value above (conformance `vm/activation_environment.yaml`).
