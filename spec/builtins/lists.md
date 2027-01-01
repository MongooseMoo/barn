# MOO List Built-ins

## Overview

List manipulation functions. All list indices are 1-based. Lists are values:
every function returns a new list and leaves its argument unchanged. Calling
any function with the wrong number of arguments raises `E_ARGS`.

Functions that compare elements use one of two comparisons (`equal()` itself is
documented in [types.md](types.md)):

- **`==` comparison** (see operators.md section 9.1): strings compare without
  regard to ASCII case, including inside nested lists and maps.
- **Case-sensitive comparison**, as `equal()` does.

In both, INT and FLOAT are never equal, a BOOL equals the INT with the same
value (`true` and 1, `false` and 0), lists and maps compare by content, and
FLOATs compare numerically, so `0.0` equals `-0.0` and NaN equals nothing.

---

## 1. Basic Operations

### 1.1 length

**Signature:** `length(value) → INT`

**Description:** Returns the number of elements in a list, of entries in a map,
or of bytes in a string.

**Examples:**
```moo
length({})                 => 0
length({1, 2, 3})          => 3
length("hello")            => 5
length(["a" -> 1])         => 1
```

**Errors:**
- E_TYPE: Not a list, map, or string

---

### 1.2 listappend

**Signature:** `listappend(list, value [, index]) → LIST`

**Description:** Returns new list with value inserted **after** the specified position.

**Parameters:**
- `list`: Original list
- `value`: Value to insert
- `index`: Position **after which** to insert (default: appends to end)

**Index semantics:**
- Index 0: insert at beginning (before first element)
- Index 1: insert after first element (before second)
- Index length(list): append to end
- Indices > length(list) are **clamped** to length(list) (appends)
- Indices < 0 are **clamped** to 0 (inserts at beginning)
- Omit index: append to end (same as index = length(list))

**Examples:**
```moo
listappend({1, 2}, 3)        => {1, 2, 3}     // Appends (default)
listappend({1, 2}, 0, 0)     => {0, 1, 2}     // Insert at beginning
listappend({1, 3}, 2, 1)     => {1, 2, 3}     // Insert after index 1
listappend({1, 2}, 5, 2)     => {1, 2, 5}     // Insert after last (appends)
listappend({1, 2}, 5, 99)    => {1, 2, 5}     // Clamped to the end
listappend({1, 2}, 5, -3)    => {5, 1, 2}     // Clamped to 0
```

**Errors:**
- E_TYPE: First arg not a list, or index not an INT
- E_QUOTA: Result too large (see 1.8)
- Note: **No E_RANGE** - out of bounds indices are clamped

---

### 1.3 listinsert

**Signature:** `listinsert(list, value [, index]) → LIST`

**Description:** Returns new list with value inserted **before** the specified position.

**Parameters:**
- `list`: Original list
- `value`: Value to insert
- `index`: Position **before which** to insert (default: 1)

**Index semantics:**
- Index 1: insert at beginning (before first element)
- Index 2: insert before second element (after first)
- Index length(list)+1: append to end
- Indices > length(list)+1 are **clamped** to length(list)+1 (appends)
- Indices <= 0 are **clamped** to 1 (inserts at beginning)
- Omit index: insert at beginning (same as index = 1)

**Examples:**
```moo
listinsert({2, 3}, 1)        => {1, 2, 3}     // Insert at beginning (default)
listinsert({1, 3}, 2, 2)     => {1, 2, 3}     // Insert before index 2
listinsert({1, 2}, 3, 3)     => {1, 2, 3}     // Index 3 = length+1, appends
listinsert({1, 2}, 3, 4)     => {1, 2, 3}     // Clamped to length+1
listinsert({1, 2}, 0, 0)     => {0, 1, 2}     // Index 0 clamped to 1
```

**Errors:**
- E_TYPE: First arg not a list, or index not an INT
- E_QUOTA: Result too large (see 1.8)
- Note: **No E_RANGE** - out of bounds indices are clamped

`listappend`, `listinsert` and `listset` hold the position in a 32-bit C
integer, so an index outside that range loses its upper bits before it is
clamped or checked.

---

### 1.4 listdelete

**Signature:** `listdelete(list, index) → LIST`

**Description:** Returns new list with element removed.

**Index semantics:**
- Valid range: **1 to length(list)**
- Index must be valid 1-based index

**Examples:**
```moo
listdelete({1, 2, 3}, 2)     => {1, 3}
listdelete({1}, 1)           => {}
listdelete({}, 1)            => E_RANGE  // Empty list
```

**Errors:**
- E_TYPE: First arg not a list, or index not an INT
- E_RANGE: Index <= 0 or index > length(list)
- E_QUOTA: Result too large (see 1.8)

---

### 1.5 listset

**Signature:** `listset(list, value, index) → LIST`

**Description:** Returns new list with element replaced.

**Examples:**
```moo
listset({1, 2, 3}, 9, 2)     => {1, 9, 3}
listset({1, 2, 3}, 9, 4)     => E_RANGE
```

**Errors:**
- E_TYPE: First arg not a list, or index not an INT
- E_RANGE: Index <= 0 or index > length(list)
- E_QUOTA: Result too large (see 1.8)

---

### 1.6 setadd

**Signature:** `setadd(list, value) → LIST`

**Description:** Appends value if the list has no element equal to it by `==`
comparison. Duplicates already in the list are kept.

**Examples:**
```moo
setadd({1, 2, 3}, 4)     => {1, 2, 3, 4}
setadd({1, 2, 3}, 2)     => {1, 2, 3}  (no change)
setadd({"Foo"}, "foo")   => {"Foo"}    (strings ignore case)
setadd({1}, 1.0)         => {1, 1.0}   (different types)
```

**Errors:**
- E_TYPE: First arg not a list
- E_QUOTA: Result too large (see 1.8), even when nothing was added

---

### 1.7 setremove

**Signature:** `setremove(list, value) → LIST`

**Description:** Removes the first element equal to value by `==` comparison.

**Examples:**
```moo
setremove({1, 2, 3}, 2)      => {1, 3}
setremove({1, 2, 2, 3}, 2)   => {1, 2, 3}  (only first)
setremove({1, 2, 3}, 4)      => {1, 2, 3}  (not found)
setremove({{1, 2}, {3}}, {1, 2})  => {{3}}  (deep equality)
setremove({"Foo", "foo"}, "FOO")  => {"foo"}  (strings ignore case)
```

**Errors:**
- E_TYPE: First arg not a list
- E_QUOTA: Result too large (see 1.8), even when `value` was not found

---

### 1.8 Value Size Limits

`setadd`, `setremove`, `listappend`, `listinsert`, `listdelete` and `listset`
check the size (`value_bytes`) of the list they return against the cached
`$server_options.max_list_value_bytes`. The check applies to the result
whether or not it changed: `setremove` and `listdelete` of a list that is
already over the limit fail. The limit in force is the one most recently
loaded by `load_server_options()`, including a reload earlier in the same
task.

The same check applies to lists built by a list constructor with more than one
element, by splicing, by `+`, and by indexed or range assignment. The argument
list of a call is such a list, so a call with two or more arguments fails when
its arguments together exceed the limit, whichever function is called:
`is_member(5, big)` fails although it builds no list. A single element or
argument is not checked, and neither is the argument list of a call whose only
argument is a splice, `f(@args)`. `reverse`, `slice`, `sort`, `all_members` and a
range `list[a..b]` do not check their results.

The default is 64537861 bytes (`DEFAULT_MAX_LIST_VALUE_BYTES`). A value from 1
to 1020 is raised to 1021, and zero, a negative value or one above 2147482626
means 2147482626.

An over-limit result raises `E_QUOTA` when `$server_options.max_concat_catchable`
is true; otherwise (the default) the task is aborted as if it had run out of
seconds, and `try` does not catch it.

---

## 2. Search and Access

### 2.1 Indexing

Lists use 1-based indexing:

```moo
list[index]                 // Get element
list[start..end]            // Get sublist (inclusive)
list[index] = val           // Set element
list[start..end] = newlist  // Replace sublist
```

Inside the brackets `^` is the index of the first element and `$` that of the
last. Both are 0 for an empty list, so `{}[^..$]` raises `E_RANGE` while
`{}[1..$]` is `{}`.

**Evaluation order:** The list is evaluated first, then `start`, then `end`.
`^` and `$` refer to that list, and assigning to the variable it came from
inside the brackets does not change which list is indexed.

**Ranges:** When `start` is greater than `end` the result is `{}`, whatever the
two values are. Otherwise both must be from 1 to length(list).

**Range assignment:** `start` may be at most length(list)+1 and `end` must be at
least 0. Within those limits values outside the list are clamped to it. The
elements before `start` and after `end` are kept and the new list, of any
length, goes between them.

**Examples:**
```moo
{1, 2, 3}[1]        => 1
{1, 2, 3}[2]        => 2
{1, 2, 3}[1..2]     => {1, 2}
{1, 2, 3}[2..$]     => {2, 3}
{1, 2}[9..1]        => {}
{1, 2}[0..1]        => E_RANGE

x = {1, 2, 3}; x[2..3] = {7, 8, 9};   // x is {1, 7, 8, 9}
x = {1, 2, 3}; x[4..3] = {7};         // x is {1, 2, 3, 7}
x = {1, 2, 3}; x[1..0] = {7};         // x is {7, 1, 2, 3}
```

**Errors:**
- E_RANGE: Index out of bounds
- E_TYPE: Non-integer index, or a range assigned a value that is not a list

---

### 2.2 is_member / `in` operator

**Signature:** `is_member(value, collection [, case_matters]) → INT`
**Operator:** `value in collection → INT`

**Description:** Returns the 1-based position of the first element equal to
value, 0 if there is none. In a map the **values** are searched, not the keys,
and the result is the position in key order. Use `maphaskey()` (maps.md) to
look for a key.

**Parameters:**
- `value`: Value to search for
- `collection`: LIST or MAP to search in
- `case_matters`: Optional INT or BOOL, read by truth value (default: **true**).
  True uses case-sensitive comparison, false uses `==` comparison.
  `function_info()` reports the position as -3.

The `in` operator always uses `==` comparison, so `in` and a two-argument
`is_member()` differ on strings. `in` also accepts two strings and then returns
the position of the left one in the right one, ignoring case.

**Examples:**
```moo
is_member(2, {1, 2, 3})      => 2
is_member(4, {1, 2, 3})      => 0
is_member("A", {"a"})        => 0    (case matters by default)
is_member("A", {"a"}, 0)     => 1
2 in {1, 2, 3}               => 2
"A" in {"a"}                 => 1
"x" in {"a", "b"}            => 0
is_member("b", ["x" -> "a", "y" -> "b"])  => 2
"x" in ["x" -> "a"]          => 0    (keys are not searched)
```

**Errors:**
- E_INVARG: `is_member()` second arg not a list or map
- E_TYPE: `in` with a right operand that is not a list or map (or two strings)
- E_TYPE: `case_matters` not an INT or BOOL

---

### 2.3 all_members (ToastStunt)

**Signature:** `all_members(value, list) → LIST`

**Description:** Returns list of all indices where value appears, using `==`
comparison. Unlike is_member, it takes only lists and always ignores string
case.

**Threading:** While the calling activation's thread mode is on (the
default), every call, even on an empty list, suspends the task and runs the
work in a background thread. Other tasks can run meanwhile: a zero-delay fork
made just before the call has usually, but not always, run when the call
returns. The task resumes as a background task with a fresh
`bg_ticks`/`bg_seconds` budget. With `set_thread_mode(0)` the call runs inline:
the task does not suspend and its tick budget carries on.

**Examples:**
```moo
all_members(2, {1, 2, 3, 2, 4})           => {2, 4}
all_members(5, {1, 2, 3})                 => {}
all_members("X", {"a", "x", "b", "x"})    => {2, 4}
```

**Errors:**
- E_TYPE: Second arg not a list
- E_QUOTA: No background thread can be started (see `set_thread_mode` in tasks.md)

---

## 3. Sorting

### 3.1 sort (ToastStunt)

**Signature:** `sort(list [, keys [, natural [, reverse]]]) → LIST`

**Flag arguments:** `natural` and `reverse` accept an INT or a BOOL and are read by truth value (`function_info()` reports the positions as -3); any other type raises `E_TYPE`.

**Description:** Returns a list sorted by its own values or by a parallel list of keys.

**Parameters:**
- `list`: List to return in sorted order
- `keys`: Optional list of sort keys. If provided and non-empty, it must be the same length as `list`. Ordering is based on `keys` but the returned list is from `list`, whose elements may then be of any type.
- `natural`: Natural string ordering (default: false). Runs of digits compare as numbers, except that when either run starts with `0` they compare digit by digit from the left, and whitespace is skipped. Comparisons are case-insensitive in both modes.
- `reverse`: Reverse order (default: false)

**Threading:** While the calling activation's thread mode is on (the
default), every call, even on an empty list, suspends the task and runs the
work in a background thread. Other tasks can run meanwhile: a zero-delay fork
made just before the call has usually, but not always, run when the call
returns. The task resumes as a background task with a fresh
`bg_ticks`/`bg_seconds` budget. With `set_thread_mode(0)` the call runs inline:
the task does not suspend and its tick budget carries on.

**Type constraints:**
- The list used for comparisons (`keys` if non-empty, otherwise `list`) must contain only one scalar type: INT, FLOAT, OBJ, ERR, or STR.
- Lists, maps, waifs, and anonymous objects are not sortable and give E_TYPE.
- BOOL values are accepted but not ordered: every comparison treats them as
  equal and writes a line to the server log.

**Order of equal keys:** Unspecified. The sort (`std::sort`) is not stable, so
elements with equal keys, including strings that differ only in case, can
change places in longer lists.

**Examples:**
```moo
sort({3, 1, 2})                    => {1, 2, 3}
sort({"b", "a", "c"})              => {"a", "b", "c"}
sort({3, 1, 2}, {}, 0, 1)          => {3, 2, 1}  (reversed)
sort({"a10", "a2", "a1"})          => {"a1", "a10", "a2"}
sort({"a10", "a2", "a1"}, {}, 1)   => {"a1", "a2", "a10"}  (natural)

data = {{"Alice", 30}, {"Bob", 25}, {"Carol", 35}};
keys = {30, 25, 35};
sort(data, keys)                   => {{"Bob", 25}, {"Alice", 30}, {"Carol", 35}}
```

**Errors:**
- E_TYPE: `list` or `keys` is not a list, or a flag is not an INT or BOOL
- E_INVARG: `keys` is not empty and its length does not match `list`
- E_TYPE: Mixed element types, or unsupported element type
- E_QUOTA: No background thread can be started (see `set_thread_mode` in tasks.md)

The length and element errors are found by the sorting work itself. They are
raised when it ran in a background thread. With `set_thread_mode(0)` the error
code is **returned as the value** of the call instead.

---

## 4. Transformation

### 4.1 reverse (ToastStunt)

**Signature:** `reverse(value) → LIST|STR`

**Description:** Reverses a list, or the bytes of a string.

**Examples:**
```moo
reverse({1, 2, 3})       => {3, 2, 1}
reverse("abc")           => "cba"
```

**Errors:**
- E_INVARG: Not a list or string

---

### 4.2 slice (ToastStunt)

**Signature:** `slice(list [, index [, default_value]]) → LIST`

**Description:** Extracts elements from each item in a list of lists, strings, or maps.

**Parameters:**
- `list`: Source list whose elements will be indexed
- `index`: Optional index specification (INT, LIST of INT, or STR). Default is 1.
- `default_value`: Only used when `index` is STR and a map key is missing

**Semantics:**
- If `index` is INT: for each element, return the item at that index (1-based). Strings yield 1-character strings.
- If `index` is LIST of INT: for each element, return a list of those positions (1-character strings for string elements). Positions may repeat.
- If `index` is STR: each element must be a MAP. For each map, return the value for that key, ignoring case. If the key is missing and `default_value` is provided, append `default_value`. If the key is missing and no default is provided, nothing is appended for that map.

**Type requirements:**
- When `index` is INT or LIST, each element must be a LIST or STR.
- When `index` is STR, each element must be a MAP.

**Index validation:** The index is checked first, even when `list` is empty.
- Empty index list raises E_RANGE
- Zero or negative index, alone or in an index list, raises E_RANGE
- Non-integer in an index list raises E_INVARG
- An index of any type other than INT, LIST or STR raises E_INVARG

The elements are then processed in order, and the first one of the wrong type
(E_INVARG) or too short for an index (E_RANGE) raises its error.

**Examples:**
```moo
slice({{10, 20}, {30, 40}})             => {10, 30}
slice({{10, 20}, {30, 40}}, 2)          => {20, 40}
slice({"ab", "cd"}, {2, 1})             => {{"b", "a"}, {"d", "c"}}
slice({["a" -> 1], ["a" -> 2]}, "a")    => {1, 2}
slice({["a" -> 1], ["b" -> 2]}, "a")    => {1}
slice({["a" -> 1], ["b" -> 2]}, "a", 0) => {1, 0}
```

**Errors:**
- E_TYPE: First arg not a list
- E_INVARG: Bad index type, element types do not match index type, or non-int in index list
- E_RANGE: Empty index list, zero/negative indices, or out-of-range index

---

## 5. Splice Operator

The `@` operator splices lists:

```moo
{@list1, @list2}     // Concatenate
{1, @{2, 3}, 4}      // => {1, 2, 3, 4}
verb(@args)          // Spread arguments
```

**Examples:**
```moo
a = {1, 2};
b = {3, 4};
{@a, @b}             => {1, 2, 3, 4}
{0, @a, 5}           => {0, 1, 2, 5}
```

Splicing anything but a list, including a string or a map, raises `E_TYPE`.

`+` also builds lists: with a list on the left, a list on the right is
concatenated and any other value is appended. `{1, 2} + {3, 4}` is
`{1, 2, 3, 4}` and `{1, 2} + 3` is `{1, 2, 3}`.

---

## 6. Error Handling

| Error | Condition |
|-------|-----------|
| E_TYPE | Argument of the wrong type; unsortable elements in `sort` |
| E_RANGE | Index out of bounds (`listdelete`, `listset`, `slice`, indexing) |
| E_INVARG | `is_member` or `reverse` of an unsupported type; `slice` type mismatch; `sort` key count |
| E_QUOTA | Result over `max_list_value_bytes` (see 1.8) |
