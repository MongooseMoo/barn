# MOO Type Conversion Built-ins

## Overview

These functions report a value's type, convert values between types, compare
values exactly, and measure them. All are defined in ToastStunt
`numbers.cc`, `objects.cc` and `list.cc`.

`typeof`, `toliteral`, `toint`, `tofloat`, `toobj` and `value_bytes` take exactly
one argument and `equal` takes two; any other number raises `E_ARGS`.

---

## 1. typeof

**Signature:** `typeof(value) → INT`

**Description:** Returns the type code of a value.

**Type codes:** The names in the last column are predefined variables ([types.md](../types.md)
Section 6.2), so `typeof(x) == LIST` is the usual test.

| Type | Code | Variable |
|------|------|----------|
| INT | 0 | `INT` (also `NUM`) |
| OBJ | 1 | `OBJ` |
| STR | 2 | `STR` |
| ERR | 3 | `ERR` |
| LIST | 4 | `LIST` |
| FLOAT | 9 | `FLOAT` |
| MAP | 10 | `MAP` |
| ANON | 12 | `ANON` |
| WAIF | 13 | `WAIF` |
| BOOL | 14 | `BOOL` |

**Examples:**
```moo
typeof(42)        => 0
typeof(#0)        => 1
typeof("hello")   => 2
typeof(E_TYPE)    => 3
typeof({1,2,3})   => 4
typeof(3.14)      => 9
typeof(["a"->1])  => 10
typeof(create($nothing, 1))  => 12    // anonymous object
typeof(some_waif)            => 13    // a variable holding a WAIF
typeof(true)      => 14
```

An object reference has type OBJ whether or not the object exists. The one other
result is 6, for `^` or `$` inside the brackets of an empty map ([types.md](../types.md) Section 5.3).

**Errors:** None beyond `E_ARGS`

---

## 2. tostr

**Signature:** `tostr(value, ...) → STR`

**Description:** Converts each argument to a string and concatenates the
results. With no arguments it returns `""`.

**Conversion rules:**

| Type | Conversion |
|------|------------|
| INT | Decimal digits |
| FLOAT | 15 significant digits (`%.15g`), with `.0` added when the text has neither `.` nor `e` |
| STR | The string itself, without quotes |
| OBJ | `#N` |
| ERR | The error's description, not its name (table in [types.md](../types.md) Section 2.5) |
| LIST | `{list}`, whatever it contains |
| MAP | `[map]`, whatever it contains |
| ANON | `*anonymous*` |
| WAIF | `[[waif]]` |
| BOOL | `true` or `false` |

**Examples:**
```moo
tostr()                => ""
tostr(42)              => "42"
tostr(3.14159)         => "3.14159"
tostr(1.0)             => "1.0"
tostr(1.0 / 3.0)       => "0.333333333333333"
tostr(1e14)            => "100000000000000.0"
tostr(1e15)            => "1e+15"
tostr(#0)              => "#0"
tostr(E_TYPE)          => "Type mismatch"
tostr({1, 2})          => "{list}"
tostr(["a" -> 1])      => "[map]"
tostr(some_waif)       => "[[waif]]"    // a variable holding a WAIF
tostr(true)            => "true"
tostr("a", 1, "b")     => "a1b"
```

Use `toliteral()` to see the contents of a list or map, or the name of an error.

**Errors:**
- `E_QUOTA`: The result is longer than `$server_options.max_string_concat`.
  Raised only when `$server_options.max_concat_catchable` is true; otherwise the
  task is aborted ([types.md](../types.md) Section 2.6)

---

## 3. toliteral

**Signature:** `toliteral(value) → STR`

**Description:** Returns the value written as MOO source. Evaluating the result
gives back an equal value, except that a FLOAT is rounded to 15 significant
digits, a string containing a newline gives a literal that does not compile
(newlines are not escaped), and the forms for ANON and WAIF are not valid MOO
expressions.

**Conversion rules:**

| Type | Conversion |
|------|------------|
| INT, FLOAT, OBJ, BOOL | Same as `tostr()` |
| STR | In double quotes, with `\` before each `"` and `\` |
| ERR | The error's name, such as `E_TYPE` |
| LIST | `{a, b, ...}`, each element as a literal |
| MAP | `[k -> v, ...]` in key order, keys and values as literals |
| ANON | `*anonymous*` |
| WAIF | `[[class = #C, owner = #O]]` |

**Examples:**
```moo
toliteral(42)                => "42"
toliteral("hi")              => "\"hi\""
toliteral(E_TYPE)            => "E_TYPE"
toliteral({1, "a"})          => "{1, \"a\"}"
toliteral(["a" -> {1, #2}])  => "[\"a\" -> {1, #2}]"
toliteral({})                => "{}"
```

**Errors:**
- `E_QUOTA`: Same size limit as `tostr()`

---

## 4. toint

**Signature:** `toint(value) → INT`

**Description:** Converts a value to an integer.

**Conversion rules:**

| Type | Conversion |
|------|------------|
| INT | Identity |
| FLOAT | Truncate toward zero |
| STR | Parse as a number; `0` if it does not parse |
| OBJ | Object number |
| ERR | Error code number |
| BOOL | `1` or `0` |

**String parsing** (Toast `numbers.cc` `parse_number`):
- Leading whitespace and an optional sign are accepted. Only spaces may follow
  the number; anything else makes the result `0`.
- Decimal integers outside the 64-bit range give the nearest limit:
  `toint("99999999999999999999")` is `9223372036854775807`.
- If the digits are followed by `.`, `e` or `E`, or there are no leading digits,
  the text is parsed as a float and truncated.
- `#5` and `0x10` do not parse.

A finite FLOAT, or a string parsed as a float (`"inf"` and `"nan"` included), whose
value does not fit in 64 bits gives `-9223372036854775808`.

**Examples:**
```moo
toint(42)        => 42
toint(3.7)       => 3
toint(-3.7)      => -3
toint("-45")     => -45
toint(" 12 ")    => 12
toint("3.14")    => 3
toint("1e3")     => 1000
toint("12abc")   => 0
toint("abc")     => 0
toint("")        => 0
toint(#5)        => 5
toint(E_TYPE)    => 1
toint(true)      => 1
```

**Errors:**
- `E_TYPE`: LIST, MAP, ANON, WAIF
- `E_FLOAT`: The argument is an infinite or NaN FLOAT ([types.md](../types.md) Section 2.2)

There is no `tonum()`.

---

## 5. tofloat

**Signature:** `tofloat(value) → FLOAT`

**Description:** Converts a value to floating point.

**Conversion rules:**

| Type | Conversion |
|------|------------|
| INT | Nearest double; magnitudes above 2^53 may be rounded |
| FLOAT | Identity |
| STR | Parse as a float; `E_INVARG` if it does not parse |
| OBJ | Object number as a float |
| ERR | Error code number as a float |

**String parsing** (Toast `numbers.cc` `parse_float`): leading spaces and one `-`
are skipped, then C `strtod()` reads the number, so `"5"`, `".5"`, `"1e3"` and
hexadecimal `"0x10"` are accepted. Only spaces may follow. Unlike `toint()`, a
string that does not parse is an error.

**Examples:**
```moo
tofloat(42)       => 42.0
tofloat("3.14")   => 3.14
tofloat(" 12 ")   => 12.0
tofloat("-1e10")  => -10000000000.0
tofloat(#5)       => 5.0
tofloat(E_TYPE)   => 1.0
tofloat("abc")    => E_INVARG
tofloat("")       => E_INVARG
tofloat("12abc")  => E_INVARG
tofloat("1e400")  => E_INVARG
```

**Errors:**
- `E_TYPE`: LIST, MAP, ANON, WAIF, BOOL
- `E_INVARG`: String that does not parse, or whose value is not a finite double

---

## 6. toobj

**Signature:** `toobj(value) → OBJ`

**Description:** Converts a value to an object reference. The object need not
exist.

**Conversion rules:**

| Type | Conversion |
|------|------------|
| INT | Object with that number |
| OBJ | Identity |
| FLOAT | Truncate toward zero |
| ERR | Error code number |
| BOOL | `#1` or `#0` |
| STR | Parse as an integer with an optional leading `#`; `#0` if it does not parse |

**String parsing** (Toast `numbers.cc` `parse_object`): leading spaces and one `#`
are skipped, then a decimal integer is read as in `toint()`, but without the
float forms.

**Examples:**
```moo
toobj(5)        => #5
toobj("5")      => #5
toobj("#5")     => #5
toobj("  #12 ") => #12
toobj("#-7")    => #-7
toobj(-1)       => #-1
toobj(3.7)      => #3
toobj(E_TYPE)   => #1
toobj("1.5")    => #0
toobj("abc")    => #0
toobj("")       => #0
```

An unparseable string is not an error, and `#0` is a real object: check the text
first if it may be malformed.

**Errors:**
- `E_TYPE`: LIST, MAP, ANON, WAIF
- `E_FLOAT`: The argument is an infinite or NaN FLOAT

---

## 7. equal

**Signature:** `equal(value1, value2) → INT`

**Description:** Returns `1` if the values are equal and `0` if not, comparing
strings case-sensitively. Otherwise it is the same comparison as `==`
([operators.md](../operators.md) Section 9.1), including its recursion into lists and maps (map keys
too) and its rule that `true` equals `1` and `false` equals `0`.

**Examples:**
```moo
equal("a", "a")                => 1
equal("a", "A")                => 0    // "a" == "A" is 1
equal({"a"}, {"A"})            => 0
equal(["a" -> 1], ["A" -> 1])  => 0
equal(1, 1.0)                  => 0
equal(1, true)                 => 1
```

**Errors:** None beyond `E_ARGS`

---

`value_hash()` is described in [crypto.md](crypto.md) Section 1.3.

---

## 8. value_bytes

**Signature:** `value_bytes(value) → INT`

**Description:** Returns the number of bytes the server counts for a value. This
is the size compared with `max_list_value_bytes` and `max_map_value_bytes`
([types.md](../types.md) Section 2.6). Storage shared between values is counted each time it
appears.

**Sizes** in a 64-bit build (Toast `utils.cc` `value_bytes`, `list.cc`
`list_sizeof`, `map.cc` `map_sizeof`, `waif.cc` `waif_bytes`):

| Type | Bytes |
|------|-------|
| INT, OBJ, ERR, BOOL, ANON | 16 |
| FLOAT | 24 |
| STR | 17 + length in bytes |
| LIST | 32 + the size of each element |
| MAP | 32 + for each entry, 24 + the sizes of the key and value |
| WAIF | 72 + the size of each property value stored on the WAIF itself |

An ANON counts only the reference; use `object_bytes()` for the object.

**Examples:**
```moo
value_bytes(0)           => 16
value_bytes(1.0)         => 24
value_bytes("hello")     => 22
value_bytes({})          => 32
value_bytes({1, 2, 3})   => 80
value_bytes([1 -> 2])    => 88
```

**Errors:** None beyond `E_ARGS`
