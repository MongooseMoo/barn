# MOO Regular Expression Built-ins

## Overview

Toast has two regular expression engines:

| Functions | Pattern language |
|-----------|------------------|
| `pcre_match()`, `pcre_replace()` | PCRE2 (Perl-compatible), sections 1 to 3 |
| `match()`, `rmatch()` | MOO patterns, which use `%` where other languages use `\`, sections 4 to 6 |

`substitute()` fills a template from the result of `match()` or `rmatch()`.

The `pcre_` functions are registered only when the server was built with the
PCRE2 library (CMake finds it with `find_package(PCRE2)`). Without it, code that
names them does not compile ("Unknown built-in function"), and
`function_info("pcre_match")` raises `E_INVARG`.

Strings are bytes, so every position is a byte position.

---

## 1. pcre_match

### Signature

```
pcre_match(subject, pattern [, case_matters [, find_all]]) → LIST
```

### Arguments

| Argument | Type | Description |
|----------|------|-------------|
| subject | STR | String to search |
| pattern | STR | PCRE regular expression |
| case_matters | INT or BOOL | Optional: false = case insensitive (default), true = case sensitive |
| find_all | INT or BOOL | Optional: true = find all matches (default), false = find first only |

**Flag arguments:** `case_matters` and `find_all` accept an INT or a BOOL and are read by truth value (`function_info()` reports the position as -3); any other type raises `E_TYPE`.

### Return Value

Returns a **LIST of MAPS** where each map represents one match occurrence.

Each map contains capture groups as keys:
- `"0"` - Full match
- `"1"`, `"2"`, ... - Numbered capture groups
- `"name"` - Named capture groups. A named group appears only under its name, not under its number, but it still uses up a number.

Each capture group value is a MAP with:
- `"match"` - The matched substring (STR)
- `"position"` - List {start, end} with 1-indexed, inclusive positions (LIST). An empty match has `end` equal to `start - 1`.

A numbered group that took no part in the match has no key. A named group that
took no part is present with `"match"` `""` and `"position"` `{0, -1}`.

Returns `{}` if no matches found. An empty subject always returns `{}`, even for a
pattern that matches the empty string, although the pattern is still compiled and
can still raise an error.

### Pattern Syntax

Patterns are compiled by PCRE2 with no options other than caseless matching, so
the full PCRE syntax is available, including lookahead `(?=...)`/`(?!...)`,
lookbehind `(?<=...)`/`(?<!...)` and backreferences `\1`. `.` does not match a
newline, and `^` matches only at the start of the subject, unless the pattern sets
`(?s)` or `(?m)`.

```moo
pcre_match("price: $42 or $7", "(?<=\\$)\\d+", 0, 1)   // two matches: "42", "7"
pcre_match("foobar foobaz", "foo(?!bar)", 0, 1)[1]["0"]["position"]
=> {8, 10}
pcre_match("abcabc xyzxy", "(\\w{3})\\1", 0, 1)[1]["1"]["match"]
=> "abc"
```

Compile-time rules that make a pattern invalid (`E_INVARG`, from both
`pcre_match()` and `pcre_replace()`). These are the rules of PCRE2 10.42, which
the reference build links; they belong to the library, not to Toast:

- **Lookbehind width:** each top-level branch of a lookbehind must match a
  fixed number of characters; branches may differ from one another.
  `(?<=ab|c)d` and `(?<=(?:ab){2})c` compile, as does a fixed-width
  backreference `(a)(?<=\1)b` and a variable-width lookahead nested inside a
  lookbehind `(?<=a(?=b+))b`. `(?<=a+)b`, `(?<=a?)b`, `(?<=a{1,3})b`,
  `(?<=a(b|cd))e`, `(?<!p(..?.)+).`, a variable-width backreference
  `(a+)(?<=\1)b`, and `(?<=a*)b` are rejected.
- **`{}` quantifier counts:** a count above 65535 is rejected ("number too big
  in {} quantifier"): `a{65536}`, `a{0,65536}`, `a{65536,}`. `a{65535}` and
  `a{0,65535}` compile. A brace that is not a quantifier is literal text, so
  `a{9999999x}` matches the string `"a{9999999x}"`.

### Match Loop Limit

Each search after the first starts where the previous match ended. An empty match
does not move the starting point, so with `find_all` true a pattern that matches
the empty string before the end of the subject finds the same empty match again
until the limit below stops it: `pcre_match("abc", "x*")` raises `E_MAXREC`. Pass
a false `find_all`, or use a pattern that cannot match the empty string.

Each pass of the match loop (one `pcre2_match` call) counts one iteration.
When a pass finds a match and the count has reached the limit, the call raises
`E_MAXREC` with message `"Too many iterations of matching loop: N"` (value 0)
before adding that match, so at most `limit - 1` matches are returned. A pass
that finds no match ends the loop without error, and with `find_all = 0` the
loop runs once.

The limit is `$server_options.pcre_match_max_iterations`, read on every call
(no `load_server_options()` needed). Default 1000. A value below 100 acts as
100 and a value at or above 100000000 acts as 100000000; the value is read as
unsigned, so a negative value acts as the maximum. A non-integer value is
ignored and the default applies.

### Backtracking Limit

Each pass is also limited in three ways. None of the limits can be changed from
MOO code, and a pattern that exceeds one raises `E_INVARG` with the message
`"pcre2_match returned error: <text> (<code>)"`:

- **Match limit** of 10000000, `match limit exceeded (-47)`: for example `^(a+)+$` against a long run of `a` followed by `!`.
- **JIT stack**, `JIT stack limit reached (-46)`: patterns are JIT-compiled where PCRE2 supports it, and a repeated group can use up the JIT stack on a long subject. `^(a|b)*c` fails this way on 524288 `a` characters and returns `{}` on 262144.
- **Depth limit** of 10000, `matching depth limit exceeded (-53)`: applies only to a pattern that runs without JIT, for example one that starts with `(*NO_JIT)`. `(*NO_JIT)^(a|b)*` fails this way on 32768 `a` characters.

### Examples

**Basic match:**
```moo
pcre_match("hello world", "h(\\w+)")
=> {["0" -> ["match" -> "hello", "position" -> {1, 5}],
     "1" -> ["match" -> "ello", "position" -> {2, 5}]]}
```

**No match:**
```moo
pcre_match("hello", "goodbye")
=> {}
```

**Multiple matches (default):**
```moo
pcre_match("abc 123 def 456", "\\d+")
=> {["0" -> ["match" -> "123", "position" -> {5, 7}]],
    ["0" -> ["match" -> "456", "position" -> {13, 15}]]}
```

**First match only:**
```moo
pcre_match("abc 123 def 456", "\\d+", 0, 0)
=> {["0" -> ["match" -> "123", "position" -> {5, 7}]]}
```

**Case sensitive:**
```moo
pcre_match("HELLO", "hello", 1)
=> {}

pcre_match("HELLO", "hello", 0)
=> {["0" -> ["match" -> "HELLO", "position" -> {1, 5}]]}
```

**Named groups:**
```moo
pcre_match("hello world", "(?P<word>\\w+)", 0, 0)
=> {["0" -> ["match" -> "hello", "position" -> {1, 5}],
     "word" -> ["match" -> "hello", "position" -> {1, 5}]]}
```

**Groups that took no part:**
```moo
pcre_match("b", "(a)?(b)")
=> {["0" -> ["match" -> "b", "position" -> {1, 1}],
     "2" -> ["match" -> "b", "position" -> {1, 1}]]}

pcre_match("b", "(?<x>a)?b")
=> {["0" -> ["match" -> "b", "position" -> {1, 1}],
     "x" -> ["match" -> "", "position" -> {0, -1}]]}
```

### Errors

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong argument count |
| E_TYPE | `subject` or `pattern` is not a string, or a flag is not an integer or boolean |
| E_INVARG | Empty pattern (plain error), pattern compile error (message `"PCRE2 compile error at offset N: <text>"`), or a matching error such as an exceeded backtracking limit (message `"pcre2_match returned error: <text> (<code>)"`) |
| E_QUOTA | Out of memory compiling the pattern or allocating match data |
| E_MAXREC | Match loop reached `pcre_match_max_iterations` (see Match Loop Limit) |

Compiled patterns are cached; see `pcre_cache_stats`.

---

## 2. pcre_replace

### Signature

```
pcre_replace(subject, command) → STR
```

### Arguments

| Argument | Type | Description |
|----------|------|-------------|
| subject | STR | String to perform replacement on |
| command | STR | Perl-style s/pattern/replacement/flags command |

### Command Syntax

Uses Perl s/// syntax: `s/pattern/replacement/flags`

**Delimiters:** The second character of the command is the delimiter, and it can
be any character:
- `s/pattern/replacement/` - standard
- `s#pattern#replacement#` - alternate
- `s|pattern|replacement|` - alternate

The command must contain exactly three unescaped delimiters, so the last one is
required even when there are no flags: `s/a/b` is an error. It must be at least
four characters long. The first character is normally `s`, but it is not checked;
any character other than the delimiter works.

A backslash before the delimiter puts a literal delimiter in the pattern or
replacement. The backslash is removed before the pattern is compiled, so a
delimiter that is special in a regular expression keeps its special meaning:
in `s|\||x|` the pattern is `|`, an empty alternation.

**Flags:**
| Flag | Effect |
|------|--------|
| g | Global - replace all matches (without g, only first match) |
| i | Case insensitive (without i, matching is case sensitive) |
| m | `^` and `$` also match at line boundaries |
| s | `.` also matches a newline |
| x | Ignore whitespace and comments in the pattern |
| U | Quantifiers are ungreedy by default |
| T | Trivial: the replacement is used exactly as written, with no references or escapes |
| D | Do not JIT-compile the pattern. The result is the same, except that the JIT stack limit does not apply |

Any other flag character is ignored.

**Template references in replacement** (expanded by pcrs):
- `$N` - Capture group N, reading every digit (`$10` is group 10, not group 1 then `0`). `$0` is the whole match. A group number above the pattern's capture count is a compile error (`E_INVARG`). A group that took no part in the match is empty.
- `$&` - The whole match
- `$+` - The highest-numbered capture group
- `` $` `` - The part of the subject before the match
- `$'` - The part of the subject after the match
- Any other `$` is copied literally: `$_`, `$$`, `${name}` and a trailing `$` all appear as written. Named groups are referenced by their PCRE number, not by name.
- A template may hold at most 32 references; 33 is a compile error (`E_INVARG`).

**Escapes in replacement:** `\t`, `\n`, `\r`, `\f`, `\a`, `\e`, `\0` and `\xHH`
(two hexadecimal digits) stand for the usual bytes. A backslash before any other
character makes that character literal, so `\$` is a dollar sign and `\\` a
backslash.

```moo
pcre_replace("abc", "s/b/[$&|$$|${x}|$0]/g")   => "a[b|$$|${x}|b]c"
pcre_replace("abc", "s/b/[$`|$']/")            => "a[a|c]c"
pcre_replace("ab", "s/|/<$_>/g")               => "<$_>a<$_>b<$_>"
pcre_replace("xbcx", "s/(?<n>b)(c)/$2$1$+/")   => "xcbcx"
pcre_replace("abc", "s/b/\\$1/")               => "a$1c"
```

### Output Sanitizing

After replacement, every byte of the **whole result** that is not printable ASCII
becomes a space. This includes newlines, tabs and bytes above 126 that were
already in the subject, and it applies even when nothing matched. Byte 0 (from
`\0` or `\x00`) ends the result.

```moo
pcre_replace("abc", "s/b/1\\n2/")   => "a1 2c"
```

### Examples

**Simple replacement:**
```moo
pcre_replace("hello world", "s/world/MOO/")
=> "hello MOO"
```

**Global replacement:**
```moo
pcre_replace("foo bar foo", "s/foo/baz/g")
=> "baz bar baz"

pcre_replace("foo bar foo", "s/foo/baz/")  // no 'g' flag
=> "baz bar foo"  // only first match
```

**Capture groups:**
```moo
pcre_replace("abc 123 def", "s/(\\d+)/[$1]/")
=> "abc [123] def"
```

**Case insensitive:**
```moo
pcre_replace("HELLO world", "s/hello/hi/i")
=> "hi world"
```

**Multiple digits, global:**
```moo
pcre_replace("abc 123 def 456", "s/\\d+/X/g")
=> "abc X def X"
```

**Alternate delimiters:**
```moo
pcre_replace("path/to/file", "s#/#-#g")
=> "path-to-file"
```

**Empty matches** are replaced too, and do not stop a global replacement:
```moo
pcre_replace("abc", "s//x/g")
=> "xaxbxcx"
pcre_replace("aaa", "s/a*/x/g")
=> "xx"  // "aaa", then the empty match at the end
```

### Errors

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong argument count |
| E_TYPE | Non-string arguments |
| E_INVARG | Invalid command syntax, pattern, or template (raised with message `"Compile error:  <text> (<code>)"`); execution failure, such as exceeding PCRE2's default match limit or the JIT stack (`"Exec error:  <text> (<code>)"`) |

### Notes

- Uses the pcrs library (included with Toast) on top of PCRE2
- Pattern is compiled on each call (no caching for pcre_replace)
- `pcre_match_max_iterations` does not apply, and the result is not checked against `max_string_concat`

---

## 3. pcre_cache_stats

### Signature

```
pcre_cache_stats() → LIST
```

### Description

Returns statistics about compiled PCRE pattern cache. **Wizard-only.**

The cache is process-wide and starts empty when the server starts. Only
`pcre_match()` and SQLite `REGEXP` use it; `pcre_replace()` does not. An entry
is keyed by the pattern and its case option, so the case-sensitive and
case-insensitive compiles of one pattern are separate entries (both reported
under the same pattern string). The first use of a pattern adds it with 0 hits,
and each later use adds one hit. A pattern that fails to compile is not cached.
The cache holds 20 patterns (`PCRE_PATTERN_CACHE_SIZE` in `options.h`); a miss on
a full cache first evicts an entry with the fewest hits, even when the new pattern
then fails to compile. `pcre_match()` with an empty subject still compiles and
caches its pattern.

### Return Value

List of lists, each containing:
- [1] Pattern string (STR)
- [2] Number of cache hits (INT)

Entry order is the iteration order of Toast's `unordered_map` and is
unspecified.

### Example

On a server that has just started:

```moo
pcre_match("abc", "b");
pcre_match("xbx", "b");
pcre_cache_stats()   => {{"b", 1}}
```

### Errors

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong argument count |
| E_PERM | Caller is not a wizard |

---

## 4. match

### Signature

```
match(subject, pattern [, case_matters]) → LIST
```

### Description

Finds the first (leftmost) match of a MOO pattern in `subject`. `case_matters` may
be a value of any type and is read by truth value. If it is false (default), ASCII
letters match either case.

### Return Value

`{}` if there is no match, otherwise `{start, end, groups, subject}`:

- `start`, `end`: 1-based, inclusive positions of the match. An empty match has `end` equal to `start - 1`.
- `groups`: always a list of nine `{start, end}` pairs, for `%(...%)` groups 1 to 9. A group that did not take part is `{0, -1}`. A repeated group reports its last repetition.
- `subject`: the subject string

### Pattern Syntax

`%` is the escape character. A backslash is an ordinary character.

| Pattern | Matches |
|---------|---------|
| `.` | Any character except newline |
| `*` | Zero or more of the preceding item |
| `+` | One or more of the preceding item |
| `?` | Zero or one of the preceding item |
| `^` | Start of the subject, or just after a newline |
| `$` | End of the subject, or just before a newline |
| `[abc]`, `[a-z]` | Any one of the listed characters or ranges |
| `[^abc]` | Any one character not listed, including newline |
| `%\|` | Alternation: the expression before or the one after |
| `%(` ... `%)` | Group and capture |
| `%1` to `%9` | The text captured by that group |
| `%w` | Word character: an ASCII letter or digit. Underscore is **not** one |
| `%W` | Any character that is not a word character |
| `%<` | Start of a word |
| `%>` | End of a word |
| `%b` | Word boundary; always matches at the start and end of the subject |
| `%B` | See below |
| `%` and any other character | That character, so `%%` is `%` and `%.` is a literal `.` |

Notes:

- `|`, `(`, `)`, `{` and `}` are ordinary characters. There is no `{n,m}` repetition.
- There are no `%d` or `%s` classes: `%d` matches the letter `d` and `%s` the letter `s`. Use `[0-9]` and `[ ]`.
- `%B` does not mean "not a word boundary". Toast's matcher accepts it where there **is** a word boundary inside the subject and rejects it everywhere else, including at the start and end: `match("foo bar", "%Bbar")` matches and `match("foobar", "%Bbar")` does not.
- Inside `[...]`, `%` and `\` are ordinary characters. A `]` is literal when it comes first (after any `^`), and a `-` is literal when it comes first or last.
- Repetition is greedy. Alternatives are tried left to right and the first that lets the whole pattern match is used, not the longest.
- A reference to a group that has not matched fails.
- The empty pattern matches the empty string.

These make a pattern invalid:

- `*`, `+` or `?` at the start of the pattern, or just after `%(` or `%|`
- `^` anywhere other than the start of the pattern or just after `%(` or `%|`
- `$` anywhere other than the end of the pattern or just before `%)` or `%|`
- An unterminated `[...]`, unbalanced `%(` and `%)`, or a pattern ending in a single `%`
- `%(` nested 100 deep, or more than 100 `%|` in one group

### Examples

```moo
match("hello world", "%w+")
=> {1, 5, {{0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}}, "hello world"}

match("hello world", "%(hello%) %(world%)")
=> {1, 11, {{1, 5}, {7, 11}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}, {0, -1}}, "hello world"}

match("hello", "goodbye")
=> {}

match("foobar", "o*b")[1..2]    => {2, 4}
match("abcabc", "%(abc%)%1")[1..2]   => {1, 6}
match("abc", "x*")[1..2]        => {1, 0}
```

### Errors

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong argument count |
| E_TYPE | `subject` or `pattern` is not a string |
| E_INVARG | Invalid pattern |
| E_QUOTA | The matcher gave up: it needed more than 65536 saved backtracking points |

`E_QUOTA` always occurs when a repetition applies to something that can match the
empty string and the matcher reaches it, because the repetition never advances:
`match("b", "%(a*%)*b")` and `match("abc", "a**")`. It can also occur on a long
subject: a repetition that could need to back up saves at least one point per
repetition, so `a*a` fails on a run of 131072 `a` characters.

A pattern with several repetitions, such as `a*a*a*a*a*b` against 80 `a`
characters, can use up the task's seconds. The matcher then stops and the task is
aborted with "Task ran out of seconds"; no `except` or catch expression in it
runs. The matcher does not check the time at every step, so it can run for many
seconds past the limit, and the server does nothing else meanwhile.

Toast keeps the 20 most recently used compiled patterns (`PATTERN_CACHE_SIZE` in
`options.h`), shared by `match()` and `rmatch()`.

---

## 5. rmatch

### Signature

```
rmatch(subject, pattern [, case_matters]) → LIST
```

### Description

Like `match()`, with the same arguments, result and errors, but returns the match
with the greatest starting position. Starting positions are tried from the end of
the subject backwards, so a leading repetition usually matches only once:

```moo
rmatch("foo bar foo", "foo")[1..2]   => {9, 11}
rmatch("foobar", "o+")[1..2]         => {3, 3}
rmatch("foobar", "o*b")[1..2]        => {4, 4}
rmatch("abc", "x*")[1..2]            => {4, 3}
```

---

## 6. substitute

### Signature

```
substitute(template, subs) → STR
```

### Description

Fills `template` with text from a match. `subs` is a non-empty result of `match()`
or `rmatch()`, or any list of the same shape.

**Template syntax:**
- `%0` - The whole match
- `%1` to `%9` - Captured groups. A group that did not take part is empty.
- `%%` - Literal %
- `%` followed by anything else, or at the end of the template, is an error

### Examples

```moo
subs = match("hello world", "%(hello%) %(world%)");
substitute("%2 %1", subs)   => "world hello"
substitute("<%0>", subs)    => "<hello world>"
substitute("[%3]", subs)    => "[]"
```

### Errors

| Error | Condition |
|-------|-----------|
| E_ARGS | Wrong argument count |
| E_TYPE | `template` is not a string or `subs` is not a list |
| E_INVARG | `subs` does not have the shape `{INT, INT, {nine {INT, INT} pairs}, STR}` (so `{}` is refused), a pair is out of range for the subject, or the template has an invalid `%` sequence |
| E_QUOTA | The result would exceed `$server_options.max_string_concat`; raised only when `$server_options.max_concat_catchable` is true (see [strings.md](strings.md)) |

A pair is in range if it is `{0, -1}`, or if `start` is at least 1, `end` is at
least `start - 1`, and `end` is not past the end of the subject.

---

## Common PCRE Patterns

| Pattern | Matches |
|---------|---------|
| `\d+` | One or more digits |
| `\w+` | Word characters (letters, digits, underscore) |
| `\s+` | Whitespace |
| `^...$` | Entire string (^ = start, $ = end or before a final newline) |
| `(?i)...` | Case insensitive (inline flag) |
| `(?:...)` | Non-capturing group |
| `(?P<name>...)` | Named capture group |
| `(?=...)` | Lookahead assertion |
| `(?!...)` | Negative lookahead |
| `(?<=...)` | Lookbehind assertion (fixed-width branches only) |
| `(?<!...)` | Negative lookbehind (fixed-width branches only) |
| `\1` | Backreference to group 1 |
| `.` | Any character except newline |

---

## Escaping in MOO Strings

MOO string literals use `\` for escaping, and PCRE also uses `\` in patterns.

**PCRE patterns need double backslashes in MOO code:**

| Pattern Meaning | MOO String Literal |
|-----------------|-------------------|
| One digit | `"\\d"` |
| One backslash | `"\\\\"` |
| Word boundary | `"\\b"` |

MOO patterns use `%` and need no doubling.

---

## MOO Patterns vs PCRE

| MOO | PCRE equivalent |
|-----|-----------------|
| `.` `*` `+` `?` `[...]` | The same |
| `^` `$` | Like `^` and `$` with the `m` option |
| `%(` ... `%)` | `(` ... `)` |
| `%\|` | `\|` |
| `%1` | `\1` |
| `%w` | `[A-Za-z0-9]` (`\w` also matches underscore) |
| `%W` | `[^A-Za-z0-9]` |
| `%.` | `\.` |
| `%%` | `%` |
| A literal `(`, `)`, `{`, `}` or vertical bar, written plainly | The same character after a `\` |

---

## Version History

| Version | Changes |
|---------|---------|
| 2.8.0 (Nov 2026) | Moved from PCRE to PCRE2; `pcre_match()` flags accept booleans; empty subjects allowed in `pcre_match()` |
| 2.6.1 (Mar 2020) | Added pattern caching, `pcre_cache_stats()` |
| 2.3.14 (Jun 2018) | **Breaking change:** Rewrote `pcre_match()` to return list of maps |
| 1.8.3+toastsoft_2 (Sep 2017) | Initial PCRE support |
