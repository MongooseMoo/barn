# MOO JSON Built-ins

## Overview

Functions for JSON encoding and decoding. Calling either with the wrong number
of arguments raises `E_ARGS`.

Both functions take an optional mode, a string compared without regard to case:

- `"common-subset"` (the default): values that JSON has no type for become plain
  strings, and strings are decoded as strings.
- `"embedded-types"`: strings carry a type suffix such as `|obj`, so that MOO
  values survive a round trip. See section 1.3.

Any other mode string raises `E_INVARG`, and a mode that is not a string raises
`E_TYPE`.

---

## 1. Encoding

### 1.1 generate_json

**Signature:** `generate_json(value [, mode [, disable_binary_escapes]]) → STR`

**Description:** Converts MOO value to JSON string, without any whitespace
between tokens.

**Parameters:**
- `value`: Value to convert
- `mode`: `"common-subset"` (default) or `"embedded-types"`
- `disable_binary_escapes`: Any type, read by truth value (default: false). When
  true, `~XX` sequences in strings are copied unchanged. See section 1.4.

**Type mapping:**

| MOO Type | JSON Type | `"embedded-types"` |
|----------|-----------|--------------------|
| INT | number | same |
| FLOAT | number | same |
| STR | string | same, or suffixed (section 1.3) |
| LIST | array | same |
| MAP | object | same |
| BOOL | boolean | same |
| OBJ | string ("#N") | "#N\|obj" |
| ERR | string ("E_XXX") | "E_XXX\|err" |

A FLOAT is written with up to 15 significant digits and always with a `.` or an
exponent: `1.0`, `0.1`, `1e+15`.

**Examples:**
```moo
generate_json(42)                => "42"
generate_json("hello")           => "\"hello\""
generate_json({1, 2, 3})         => "[1,2,3]"
generate_json(["a" -> 1])        => "{\"a\":1}"
generate_json(true)              => "true"
generate_json(#0)                => "\"#0\""
generate_json(#0, "embedded-types")  => "\"#0|obj\""

// Nested (keys come out in map key order)
generate_json(["name" -> "Alice", "age" -> 30])
  => "{\"age\":30,\"name\":\"Alice\"}"
```

**Nesting:** At most 127 levels of lists and maps are written correctly. Deeper
values raise no error but produce malformed JSON, because `generate()` (json.cc)
ignores the depth error of the JSON writer.

**Errors:**
- E_TYPE: `mode` is not a string
- E_INVARG: Unknown `mode`
- E_INVARG: The value is, or contains at any depth, an anonymous object, a waif,
  or a FLOAT that is infinite or NaN

---

### 1.2 JSON Object Keys

MOO map keys are converted to strings and written in map key order (maps.md
section 5), which sorts by type first and then by value, not by the text of the
key:

```moo
generate_json([1 -> "one"])      => "{\"1\":\"one\"}"
generate_json([#0 -> "sys"])     => "{\"#0\":\"sys\"}"
generate_json(["b" -> 2, "a" -> 1])  => "{\"a\":1,\"b\":2}"
generate_json([10 -> 1, 9 -> 1, "a" -> 1])  => "{\"9\":1,\"10\":1,\"a\":1}"
```

In `"embedded-types"` mode every key except a STR gets a suffix, INT, FLOAT and
BOOL included:

```moo
generate_json([1 -> 1, 1.5 -> 1, true -> 1], "embedded-types")
  => "{\"1|int\":1,\"1.5|float\":1,\"true|bool\":1}"
```

Different keys with the same text, such as `1` and `"1"`, produce a repeated
name in `"common-subset"` mode, which `parse_json()` rejects.

---

### 1.3 Type Suffixes

In `"embedded-types"` mode a string ends in one of these suffixes when it stands
for another type. They are lower case and matched exactly:

| Suffix | Decoded as |
|--------|------------|
| `\|int` | INT, by `strtol` in base 10 |
| `\|float` | FLOAT, by `strtod` (so `inf` and `nan` are accepted) |
| `\|obj` | OBJ, with or without the leading `#` |
| `\|err` | ERR, by name without regard to case; an unknown name gives `E_NONE` |
| `\|bool` | `true` if the text is exactly `true`, otherwise `false` |
| `\|str` | The text before the suffix, as a STR |

Text that is not a number decodes as 0 or 0.0, and anything after the number is
ignored. An INT out of range becomes the nearest limit. No error is raised.

When generating, a STR that already ends in one of the suffixes gets `|str`
added, so that it decodes to itself:

```moo
generate_json({#3, E_PERM, "3|int", "y|foo"}, "embedded-types")
  => "[\"#3|obj\",\"E_PERM|err\",\"3|int|str\",\"y|foo\"]"
parse_json("[\"#3|obj\",\"5|int\",\"a|str\",\"bogus|err\"]", "embedded-types")
  => {#3, 5, "a", E_NONE}
```

---

### 1.4 String Escapes

When generating a string:

- `"` and `\` are escaped with a backslash; `/` is not.
- Raw control characters become `\b`, `\t`, `\n`, `\f`, `\r` or `\u00XX`.
- Unless `disable_binary_escapes` is true, a MOO binary escape for a control
  character, `~00` to `~1F`, is converted too: `~08`, `~0A`, `~0C` and `~0D`
  become `\b`, `\n`, `\f` and `\r`, and the others, `~09` included, become
  `\u00XX`. Binary escapes from `~20` up are ordinary text.
- `\~` protects a tilde: the backslash is dropped and the tilde is copied as it
  is, in either setting of `disable_binary_escapes`.
- Every other byte, including those above `~7F`, is copied unchanged.

```moo
generate_json("a~0Ab~09~41")                       => "\"a\\nb\\u0009~41\""
generate_json("a~0Ab", "common-subset", 1)         => "\"a~0Ab\""
generate_json("a\\~0Ab")                           => "\"a~0Ab\""
```

---

## 2. Decoding

### 2.1 parse_json

**Signature:** `parse_json(string [, mode]) → VALUE`

**Description:** Parses JSON string to MOO value.

**Type mapping:**

| JSON Type | MOO Type |
|-----------|----------|
| number (int) | INT, or FLOAT if out of range |
| number (float) | FLOAT |
| string | STR (or the suffixed type in `"embedded-types"` mode) |
| array | LIST |
| object | MAP |
| true/false | BOOL |
| null | ERR (`E_NONE`) |

Object names follow the same rule as strings, so in `"common-subset"` mode every
key of the map is a STR.

**Examples:**
```moo
parse_json("42")                 => 42
parse_json("3.14")               => 3.14
parse_json("\"hello\"")          => "hello"
parse_json("[1,2,3]")            => {1, 2, 3}
parse_json("{\"a\":1}")          => ["a" -> 1]
parse_json("true")               => true
parse_json("null")               => E_NONE
parse_json("{\"1|int\":1,\"1\":2}", "embedded-types")  => [1 -> 1, "1" -> 2]
```

**Errors:**
- E_TYPE: `string` or `mode` is not a string
- E_INVARG: Unknown `mode`
- E_INVARG: Invalid JSON syntax (see section 5)
- E_INVARG: Two names in one object that are the same MOO key. Keys compare
  without regard to case, so `{"a":1,"A":2}` is rejected as `{"a":1,"a":2}` is.
- E_INVARG: Arrays and objects nested deeper than
  `$server_options.json_max_parse_depth` levels. The default is 1000
  (`JSON_MAX_PARSE_DEPTH`), also used when the option is not an INT.

---

## 3. Special Values

### 3.1 Numbers

JSON numbers map to INT or FLOAT based on format:

```moo
parse_json("42")        => 42 (INT)
parse_json("42.0")      => 42.0 (FLOAT)
parse_json("1e10")      => 10000000000.0 (FLOAT)
```

Integers outside -9223372036854775807 to 9223372036854775807 are converted to
FLOAT. That includes -9223372036854775808, although it is a valid INT.

A number whose magnitude is too large for a FLOAT, such as `1e999`, or too small
for a normal FLOAT, such as `1e-310`, raises `E_INVARG`.

### 3.2 Null

JSON `null` becomes the error value `E_NONE`, in both modes:

```moo
parse_json("null")               => E_NONE
parse_json("[1,null,3]")         => {1, E_NONE, 3}
parse_json("{\"x\":null}")       => ["x" -> E_NONE]
```

No MOO value generates `null`; `generate_json(E_NONE)` is `"\"E_NONE\""`.

### 3.3 Escapes in Strings

Escapes for control characters and all `\u` escapes are decoded to MOO binary
string notation (`~XX`), not to the characters themselves:

| JSON escape | MOO string |
|-------------|------------|
| `\"` `\\` `\/` | `"` `\` `/` |
| `\t` | A raw tab character |
| `\b` `\f` `\n` `\r` | `~08` `~0C` `~0A` `~0D` |
| `\uXXXX` | The UTF-8 bytes of the character, each as `~XX` |

```moo
parse_json("\"a\\nb\"")          => "a~0Ab"
parse_json("\"\\u0041\"")        => "~41"
parse_json("\"\\u00e9\"")        => "~C3~A9"
parse_json("\"\\ud83d\\ude00\"") => "~F0~9F~98~80"
```

`decode_binary()` turns the notation back into bytes. Characters written
directly in the JSON text, without an escape, are kept as they are; they must be
valid UTF-8. An existing `~` is not escaped, so `"~0A"` and `"\n"` decode to the
same MOO string.

A high surrogate that is not followed by another `\u` escape becomes `?`, and
the byte after it is lost. One followed by any `\u` escape is combined
with it, whether or not that is a low surrogate. A low surrogate on its own is
encoded as three bytes.

---

## 4. Round-Trip Considerations

Not all MOO values survive round-trip:

| MOO Value | `"common-subset"` | `"embedded-types"` |
|-----------|-------------------|--------------------|
| 42 | 42 ✓ | 42 ✓ |
| "hello" | "hello" ✓ | "hello" ✓ |
| {1, 2} | {1, 2} ✓ | {1, 2} ✓ |
| ["a" -> 1] | ["a" -> 1] ✓ | ["a" -> 1] ✓ |
| [1 -> 2] | ["1" -> 2] (string key!) | [1 -> 2] ✓ |
| #0 | "#0" (string!) | #0 ✓ |
| E_TYPE | "E_TYPE" (string!) | E_TYPE ✓ |

**In the default mode, object numbers, errors and non-string map keys become
strings and don't round-trip to their original types.**

In both modes:
- A FLOAT keeps only 15 significant digits, so `0.1 + 0.2` comes back as `0.3`.
- A raw newline, or any raw control character except a tab, comes back in `~XX`
  notation.

---

## 5. Error Handling

| Error | Condition |
|-------|-----------|
| E_INVARG | Invalid JSON syntax, unknown mode, unsupported value, duplicate name, nesting too deep |
| E_TYPE | `parse_json` of a non-string, or a mode that is not a string |
| E_ARGS | Wrong argument count |

Common parse errors:
- Empty or blank text, or text that ends before the value is complete
- Trailing comma
- Single quotes (must use double)
- Unquoted or non-string keys
- An unescaped control character inside a string, including a tab
- An unknown escape, or `\u` without four hexadecimal digits
- A number with a leading `+` or `.`, or without digits after `.` or the exponent
- `true`, `false` and `null` in any other case

Accepted although standard JSON does not allow it:
- Vertical tab and form feed as whitespace between tokens
- Comments, `/* ... */` and `// ...` to the end of the line
- Anything at all after the first complete value: `parse_json("[1] x")` is `{1}`
- A whole number with leading zeros as the entire text: `parse_json("007")` is 7.
  Inside an array or object it is an error.
