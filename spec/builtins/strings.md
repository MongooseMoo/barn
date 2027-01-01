# MOO String Built-ins

## Overview

String manipulation functions. All string indices are 1-based.

**Strings are bytes.** A Toast string is a sequence of bytes ending at the first
NUL. Lengths, positions and character sets count bytes, so a character that
UTF-8 encodes in three bytes has length 3. A string never contains byte 0.

**Case folding.** Functions that ignore case fold only the ASCII letters.

**Truth-value arguments.** Unless stated otherwise, an optional flag such as
`case_matters` accepts a value of any type and is read by truth value. Nonzero
numbers, non-empty strings, lists and maps, and `true` are true; everything else
(including every object and error value) is false.

**Argument checks.** A wrong number of arguments raises `E_ARGS` and a wrong
argument type raises `E_TYPE`, before the function does anything else.

**String size limit.** Functions listed as raising `E_QUOTA` refuse a result
longer than `$server_options.max_string_concat` bytes (default 64537861,
`DEFAULT_MAX_STRING_CONCAT` in `options.h`; a positive value below 1021 acts as
1021). They raise `E_QUOTA` only when `$server_options.max_concat_catchable` is
true. It is false by default, and then the task is aborted as if it had run out
of seconds ("Task ran out of seconds"): no `except`, `finally` or catch expression
in it runs.

Other files document related functions:

- `match`, `rmatch`, `substitute`, `pcre_match`, `pcre_replace`: [regex.md](regex.md)
- `crypt`, `string_hash`, `binary_hash` and the other hashes, `encode_base64`, `decode_base64`, `random_bytes`: [crypto.md](crypto.md)
- `tostr`, `toliteral`: [types.md](types.md)
- `reverse`: [lists.md](lists.md)

---

## 1. Basic Operations

### 1.1 length

**Signature:** `length(value) → INT`

**Description:** Returns the number of bytes in a string, elements in a list, or
entries in a map.

**Examples:**
```moo
length("")          => 0
length("hello")     => 5
length("日本語")    => 9  (UTF-8 bytes)
length({1, 2})      => 2
length([1 -> 2])    => 1
```

**Errors:**
- E_TYPE: Not a string, list or map

---

### 1.2 strsub

**Signature:** `strsub(subject, old, new [, case_matters]) → STR`

**Description:** Replaces every occurrence of `old` with `new`, scanning left to
right. Replaced text is not scanned again.

**Parameters:**
- `subject`: String to search in
- `old`: Text to find
- `new`: Replacement text
- `case_matters`: If false (default), case-insensitive

**Examples:**
```moo
strsub("hello world", "o", "0")      => "hell0 w0rld"
strsub("Hello World", "o", "0", 0)   => "Hell0 W0rld"
strsub("Hello World", "O", "0", 1)   => "Hello World"
strsub("aaa", "a", "bb")             => "bbbbbb"
strsub("aaaa", "aa", "b")            => "bb"
```

**Errors:**
- E_TYPE: `subject`, `old` or `new` is not a string
- E_INVARG: Empty `old` string, even when `subject` is empty
- E_QUOTA: The result would exceed the string size limit (see Overview).
  The result is built incrementally and refused as soon as it passes the limit,
  so an over-limit result is never materialized; a result exactly at the limit
  is returned.

---

### 1.3 index

**Signature:** `index(haystack, needle [, case_matters [, offset]]) → INT`

**Description:** Returns the 1-based position of the first occurrence of
`needle`, or 0 if there is none.

**Parameters:**
- `haystack`: String to search in
- `needle`: String to find
- `case_matters`: If false (default), case-insensitive
- `offset`: Number of characters to skip at the start of `haystack` (INT, default 0)

The returned position is counted from the first character after the skipped ones,
not from the start of `haystack`. Add `offset` to get a position in `haystack`.

An empty `needle` is found at position 1, provided `offset` is not greater than
the length of `haystack`. An `offset` past the end returns 0.

**Examples:**
```moo
index("hello", "l")           => 3
index("hello", "L")           => 3  (case-insensitive)
index("hello", "L", 1)        => 0  (case-sensitive)
index("hello", "l", 0, 2)     => 1  (searches "llo")
index("hello", "l", 0, 3)     => 1  (searches "lo")
index("hello", "l", 0, 4)     => 0  (searches "o")
index("hello", "x")           => 0
index("hello", "")            => 1
```

**Errors:**
- E_TYPE: `haystack` or `needle` is not a string, or `offset` is not an integer
- E_INVARG: `offset` is negative

---

### 1.4 rindex

**Signature:** `rindex(haystack, needle [, case_matters [, offset]]) → INT`

**Description:** Returns the 1-based position of the start of the last occurrence
of `needle`, or 0 if there is none.

**Parameters:** As for `index`, except that `offset` is zero or negative: its
magnitude is the number of characters ignored at the end of `haystack`. The whole
match must lie before the ignored part. The returned position is a position in
`haystack`.

An empty `needle` is found just after the last character searched.

**Examples:**
```moo
rindex("hello", "l")           => 4
rindex("abcabc", "b")          => 5
rindex("hello", "l", 0, -2)    => 3  (searches "hel")
rindex("abcabc", "bc", 0, -1)  => 2
rindex("hello", "")            => 6
```

**Errors:**
- E_TYPE: `haystack` or `needle` is not a string, or `offset` is not an integer
- E_INVARG: `offset` is positive

---

### 1.5 strcmp

**Signature:** `strcmp(str1, str2) → INT`

**Description:** Case-sensitive comparison by byte value.

**Returns:** Exactly one of:
- -1 if str1 < str2
- 0 if str1 == str2
- 1 if str1 > str2

A string that is a prefix of another is less than it.

**Examples:**
```moo
strcmp("abc", "abc")   => 0
strcmp("abc", "abd")   => -1
strcmp("abd", "abc")   => 1
strcmp("ABC", "abc")   => -1  (uppercase < lowercase)
strcmp("", "a")        => -1
```

**Errors:**
- E_TYPE: Non-string arguments

---

### 1.6 strtr (ToastStunt)

**Signature:** `strtr(subject, from, to [, case_matters]) → STR`

**Description:** Translates characters. Each character in `from` is replaced by
the character at the same position in `to`. Other characters are copied.

**Semantics:**
- If `to` is shorter than `from`, the characters of `from` with no counterpart are deleted from the result. Extra characters in `to` are ignored.
- If a character appears more than once in `from`, its last position counts.
- If `case_matters` is false (default), a letter in `from` translates both of its cases: the uppercase letter becomes the uppercase form of the replacement and the lowercase letter its lowercase form. A `from` character that is not a letter uses the replacement exactly as given.

**Examples:**
```moo
strtr("hello", "aeiou", "12345")      => "h2ll4"
strtr("hello", "helo", "1234")        => "12334"
strtr("hello", "el", "x")             => "hxo"     ("l" is deleted)
strtr("Hello World", "lo", "XY")      => "Hexxy Wyrxd"
strtr("Hello World", "lo", "XY", 1)   => "HeXXY WYrXd"
```

**Errors:**
- E_TYPE: `subject`, `from` or `to` is not a string

---

## 2. Substrings

### 2.1 Substrings by indexing

There is no `substr` builtin. MOO uses indexing syntax for substrings:

```moo
str[i]            // One character, as a string
str[start..end]   // 1-based, inclusive
str[start..$]     // To end of string
```

**Examples:**
```moo
"hello"[1]        => "h"
"hello"[1..3]     => "hel"
"hello"[2..4]     => "ell"
"hello"[3..$]     => "llo"
"hello"[3..2]     => ""
```

An index outside 1 to the length raises `E_RANGE`. A range whose start is greater
than its end is the empty string, whatever the two numbers are.

---

### 2.2 explode (ToastStunt)

**Signature:** `explode(string [, delimiter [, adjacent_delim]]) → LIST`

**Flag arguments:** `adjacent_delim` accepts an INT or a BOOL and is read by truth value (`function_info()` reports the position as -3); any other type raises `E_TYPE`.

**Description:** Splits a string on a single-character delimiter. The delimiter is
matched case-sensitively.

**Parameters:**
- `string`: String to split
- `delimiter`: Optional delimiter string; only the first character is used. If omitted or empty, defaults to a space.
- `adjacent_delim`: If true, keep the empty fields made by adjacent, leading and trailing delimiters. If false or omitted, empty fields are dropped.

**Examples:**
```moo
explode("hello world")            => {"hello", "world"}
explode("a,b,c", ",")             => {"a", "b", "c"}
explode("a,,b", ",")              => {"a", "b"}
explode("a,,b", ",", 1)           => {"a", "", "b"}
explode(",a,", ",", 1)            => {"", "a", ""}
explode("  hello  world  ")       => {"hello", "world"}
explode("a,b;c", ",;")            => {"a", "b;c"}
explode("")                       => {}
explode("", ",", 1)               => {""}
```

**Errors:**
- E_TYPE: `string` or `delimiter` is not a string, or `adjacent_delim` is not an integer or boolean

---

## 3. Character Operations

### 3.1 chr (ToastStunt)

**Signature:** `chr(args...) → STR`

**Description:** Builds a string from byte values, strings, or lists. Integers are
raw bytes, not Unicode code points.

**Semantics:**
- Takes any number of arguments. Each may be an INT (one byte), a STR (copied as is), or a LIST (processed recursively). No arguments gives `""`.
- When the task permissions are not a wizard's, an INT must be in the range 32..254.
- When they are a wizard's, an INT must be in the range 0..255.
- The range applies only to integers, not to the contents of string arguments.
- Byte 0 ends the string, so everything after a `chr()` argument of 0 is lost.

**Examples:**
```moo
chr(65)                    => "A"
chr({65, 66}, "CD")        => "ABCD"
length(chr("a", 0, "b"))   => 1
```

**Errors:**
- E_INVARG: An argument or list element that is not an integer, string or list, or an integer outside the allowed range
- E_QUOTA: The result would exceed the string size limit (see Overview)

---

## 4. Binary Strings

A **binary string** is the printable form MOO uses for arbitrary bytes. `~XX`,
with two hexadecimal digits in either case, stands for one byte, and any other
character stands for itself. A `~` that is not followed by two hexadecimal digits
makes the string invalid.

When the server writes a binary string, printable ASCII characters other than `~`
and the space are written as themselves. Every other byte, including tab, newline
and `~` itself (`~7E`), is written as `~XX` in uppercase.

### 4.1 encode_binary

**Signature:** `encode_binary(args...) → STR`

**Description:** Creates a binary string from integers, strings, or lists.

**Semantics:**
- Takes any number of arguments. No arguments gives `""`.
- INT values are single bytes and must be in 0..255.
- STR values are appended as raw bytes. `~` is not treated as an escape in the input; it is encoded as `~7E`.
- LIST values are traversed recursively.

**Examples:**
```moo
encode_binary(65, 66, 67)     => "ABC"
encode_binary({0, 255})       => "~00~FF"
encode_binary({"A", {66}})    => "AB"
encode_binary("a~b", 10, 9)   => "a~7Eb~0A~09"
```

**Errors:**
- E_INVARG: An argument or list element that is not an integer, string or list, or an integer outside 0..255
- E_QUOTA: The result would exceed the string size limit (see Overview)

---

### 4.2 decode_binary

**Signature:** `decode_binary(string [, fully]) → LIST`

**Description:** Converts a binary string to a list of integers and strings.

**Semantics:**
- If `fully` is true, returns a list of integers, one per byte.
- Otherwise, each run of printable ASCII characters, spaces and tabs is one STR, and every other byte is an INT.

**Examples:**
```moo
decode_binary("ABC", 1)     => {65, 66, 67}
decode_binary("AB~00C")     => {"AB", 0, "C"}
decode_binary("~7E~41")     => {"~A"}
decode_binary("")           => {}
```

**Errors:**
- E_TYPE: `string` is not a string
- E_INVARG: Not a valid binary string
- E_QUOTA: The result would take more than `$server_options.max_list_value_bytes` bytes (default 64537861). As with the string size limit, this is raised only when `$server_options.max_concat_catchable` is true; otherwise the task is aborted.

---

## 5. ANSI Tags

### 5.1 parse_ansi (ToastStunt)

**Signature:** `parse_ansi(string) → STR`

**Description:** Replaces ANSI tags with ANSI escape sequences. Tags are
case-insensitive. Unknown tags are left unchanged.

| Tag | Output | Tag | Output |
|-----|--------|-----|--------|
| `[black]` | `ESC[30m` | `[b:black]` | `ESC[40m` |
| `[red]` | `ESC[31m` | `[b:red]` | `ESC[41m` |
| `[green]` | `ESC[32m` | `[b:green]` | `ESC[42m` |
| `[yellow]` | `ESC[33m` | `[b:yellow]` | `ESC[43m` |
| `[blue]` | `ESC[34m` | `[b:blue]` | `ESC[44m` |
| `[magenta]`, `[purple]` | `ESC[35m` | `[b:magenta]`, `[b:purple]` | `ESC[45m` |
| `[cyan]` | `ESC[36m` | `[b:cyan]` | `ESC[46m` |
| `[white]` | `ESC[37m` | `[b:white]` | `ESC[47m` |
| `[gray]`, `[grey]` | `ESC[1;30m` | `[normal]` | `ESC[0m` |
| `[bold]`, `[bright]` | `ESC[1m` | `[unbold]`, `[unbright]` | `ESC[22m` |
| `[underline]` | `ESC[4m` | `[inverse]` | `ESC[7m` |
| `[blink]` | `ESC[5m` | `[unblink]` | `ESC[25m` |
| `[beep]` | byte 7 (bell) | `[null]` | nothing |
| `[random]` | a random color | | |

**Notes:**
- Each `[random]` is chosen independently from red, green, yellow, blue and purple. Purple is twice as likely as each of the others.
- `[null]` is removed last, so it can be used to break up a tag: `parse_ansi("[r[null]ed]")` returns `"[red]"`.

**Errors:**
- E_TYPE: Not a string

---

### 5.2 remove_ansi (ToastStunt)

**Signature:** `remove_ansi(string) → STR`

**Description:** Removes the tags recognized by `parse_ansi()`, including
`[random]` and `[null]`. This does not strip ANSI escape sequences.

**Examples:**
```moo
remove_ansi("[RED]a[normal]b[foo]")   => "ab[foo]"
```

**Errors:**
- E_TYPE: Not a string

---

## 6. URL Encoding

Both functions need a server built with libcurl and raise `E_PERM` when outbound
network connections are disabled. They are enabled by default
(`OUTBOUND_NETWORK` in `options.h`), and the `--outbound` (`-o`) and
`--no-outbound` (`-O`) command line options override the default.

### 6.1 url_encode (ToastStunt)

**Signature:** `url_encode(string) → STR`

**Description:** Percent-encodes a string. ASCII letters, digits, `-`, `.`, `_`
and `~` are kept, and every other byte becomes `%XX` in uppercase. A space becomes
`%20`, not `+`.

**Examples:**
```moo
url_encode("a b&c=d/e")   => "a%20b%26c%3Dd%2Fe"
```

**Errors:**
- E_TYPE: Not a string
- E_PERM: Outbound network connections are disabled
- E_INVARG: libcurl could not encode the string. libcurl 7.88.1, which the reference build links, refuses a result of 24000000 bytes or more

---

### 6.2 url_decode (ToastStunt)

**Signature:** `url_decode(string) → STR`

**Description:** Replaces each `%XX` with the byte it stands for. A `%` not
followed by two hexadecimal digits is kept, and `+` is not turned into a space.
The result is raw bytes, not a binary string, and ends at the first `%00`.

**Examples:**
```moo
url_decode("a%20b%26c")   => "a b&c"
url_decode("a+b")         => "a+b"
url_decode("%zz")         => "%zz"
```

**Errors:**
- E_TYPE: Not a string
- E_PERM: Outbound network connections are disabled
- E_INVARG: libcurl could not decode the string because it ran out of memory

---

## 7. Spelling

### 7.1 spellcheck (ToastStunt)

**Signature:** `spellcheck(word) → INT | LIST`

**Description:** Checks one word against the Aspell `en_US` dictionary. Available
only when the server was built with Aspell.

**Returns:** 1 if the word is spelled correctly, otherwise a list of suggested
spellings in Aspell's order. The suggestions depend on the installed Aspell
version and dictionary.

**Examples:**
```moo
spellcheck("hello")   => 1
spellcheck("helo")    => {"hello", "helot", "help", ...}
```

**Errors:**
- E_TYPE: Not a string
- E_INVARG: Aspell could not be initialized, for example because the dictionary is not installed
