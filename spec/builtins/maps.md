# MOO Map Built-ins

## Overview

Map (associative array) manipulation functions. Maps are values: every
function returns a new map or list and leaves its argument unchanged. Calling
any function with the wrong number of arguments raises `E_ARGS`.

---

## 1. Map Syntax

### 1.1 Literal Syntax

```moo
[]                           // Empty map
["key" -> value]            // Single entry
["a" -> 1, "b" -> 2]        // Multiple entries
[1 -> "one", 2 -> "two"]    // Integer keys
```

When a key appears more than once the last entry wins: `["Foo" -> 1, "FOO" -> 2]`
is `["FOO" -> 2]`.

### 1.2 Access Syntax

```moo
map[key]                    // Get value
map[key] = value            // Set or create entry
```

**Access behavior:**
- Returns the value associated with `key`
- String keys match without regard to ASCII case
- Raises **E_RANGE** if key not present (regardless of key type)
- Raises **E_TYPE** if key is a LIST or MAP

**Assignment behavior:**
- If `key` exists: Replaces the entry. Both the key and the value are replaced,
  so the key takes the new spelling.
- If `key` does not exist: Creates new entry with `value`
- Raises **E_TYPE** if key is a LIST or MAP

**Examples:**
```moo
m = ["a" -> 1];
m["b"] = 2;              // Creates entry
// m is now ["a" -> 1, "b" -> 2]

m["A"] = 99;             // Replaces entry, key included
// m is now ["A" -> 99, "b" -> 2]

m["a"]                   // 99
m[1]                     // E_RANGE (key 1 not found, not E_TYPE)
```

### 1.3 First/Last Markers and Ranges

Inside a map's index brackets, `^` is the map's first key and `$` its last
key in key order (see §5), not positions: after `x = [1 -> 1, 5 -> 5, 8 -> 8]`,
`x[^..$]` uses `^ == 1` and `$ == 8`. In an empty map there is no such key, and
indexing, ranging or assigning with either marker raises `E_RANGE`.

`map[from..to]` selects by key: both endpoints are keys, and the result is the
map of every entry whose key lies from `from` through `to` in key order. When
`from` orders after `to` the result is `[]`; otherwise, if either endpoint is
not a key of the map, `E_RANGE`. Integer endpoints are keys too, never
positions. A LIST or MAP endpoint raises `E_TYPE`.

`map[from..to] = newmap` requires both endpoints to be keys of the map
(otherwise `E_RANGE`, whatever their order). When `from` does not order after
`to`, it removes the entries from `from` through `to` and adds the pairs of
`newmap`. In general the result holds the entries before `from`, then the pairs
of `newmap`, then the entries after `to`, each replacing an earlier entry with
the same key. So an entry after `to` wins over a pair of `newmap`, and when
`from` orders after `to` nothing is removed. Assigning anything but a map raises
`E_TYPE`.

```moo
x = [1 -> "a", 5 -> "b", 8 -> "c"];
x[5..8]          => [5 -> "b", 8 -> "c"]
x[8..5]          => []
x[2..8]          => E_RANGE   (2 is not a key)

x[1..5] = [3 -> "z", 8 -> "y"];    // x is [3 -> "z", 8 -> "c"]
```

### 1.4 Value Size Limit

A map built by a map constructor, or by indexed or range assignment, is checked
against the cached `$server_options.max_map_value_bytes` (sizes as
`value_bytes()` reports them). An over-limit map raises `E_QUOTA` when
`$server_options.max_concat_catchable` is true; otherwise (the default) the task
is aborted as if it had run out of seconds, and `try` does not catch it.

The default is 64537861 bytes (`DEFAULT_MAX_MAP_VALUE_BYTES`). A value from 1 to
1020 is raised to 1021, and zero, a negative value or one above 2147482626 means
2147482626. Changes take effect at the next `load_server_options()`.

The functions below and `map[from..to]` do not check their results. A call with
two or more arguments is subject to the list limit on its argument list
(lists.md section 1.8).

---

## 2. Basic Operations

`in` and `is_member()` search the values of a map, not its keys: see lists.md section 2.2.

### 2.1 mapkeys

**Signature:** `mapkeys(map) → LIST`

**Description:** Returns list of all keys in key order (see §5).

**Order:** Keys are ordered consistently with `mapvalues()` - for a given map `m`, `mapkeys(m)[i]` corresponds to `mapvalues(m)[i]`.

**Examples:**
```moo
mapkeys(["a" -> 1, "b" -> 2])    => {"a", "b"}
mapkeys([1 -> "x", 2 -> "y"])    => {1, 2}
mapkeys([])                       => {}
```

**Errors:**
- E_TYPE: Not a map

---

### 2.2 mapvalues

**Signature:** `mapvalues(map [, key1, key2, ...]) → LIST`

**Description:** Returns list of values from map.

**Single argument form:** Returns all values in key order. For a given map `m`, `mapvalues(m)[i]` corresponds to `mapkeys(m)[i]`.

**Multiple argument form:** Returns values for the specified keys, in the order the keys are provided. A key may be given more than once. String keys are matched **case-sensitively**, unlike `map[key]`.

**Examples:**
```moo
// All values
mapvalues(["a" -> 1, "b" -> 2])   => {1, 2}
mapvalues([])                      => {}

// Order correspondence with mapkeys
m = ["x" -> 10, "y" -> 20];
keys = mapkeys(m);
vals = mapvalues(m);
// keys[1] -> vals[1], keys[2] -> vals[2]

// Specific keys
mapvalues(["a" -> 1, "b" -> 2, "c" -> 3], "a", "c")   => {1, 3}
mapvalues(["x" -> 10, "y" -> 20], "y", "x")           => {20, 10}
mapvalues(["x" -> 10, "y" -> 20], "X")                => E_RANGE
```

**Errors:**
- E_TYPE: First arg not a map
- E_RANGE: Any specified key not found in map (multi-argument form only). This
  includes a LIST or MAP given as a key.

---

### 2.3 mapdelete

**Signature:** `mapdelete(map, key) → MAP`

**Description:** Returns new map with key removed. If `key` is a LIST, every
element of it is deleted as a key. String keys match without regard to case.

Any key type that can be a map key is accepted, including anonymous objects.
A MAP key, or a LIST or MAP element in the multi-key form, raises `E_TYPE`.

**Examples:**
```moo
mapdelete(["a" -> 1, "b" -> 2], "A")          => ["b" -> 2]
mapdelete(["a" -> 1, "b" -> 2], {"a", "b"})   => []
mapdelete(["a" -> 1, "b" -> 2], {})           => ["a" -> 1, "b" -> 2]
mapdelete(["a" -> 1], "x")                    => E_RANGE  (key not found)
```

**Errors:**
- E_TYPE: First arg not a map; key is a MAP; a list element is a LIST or MAP
- E_RANGE: Key not found in map. In the multi-key form the error is raised
  with message `"Key <literal> not found in map"` (the key as `toliteral()`
  would print it; an anonymous object prints as `*anonymous*`) and the missing
  key as its value. A key listed twice is missing the second time.

The elements of the multi-key form are handled in order, and the first bad one
raises its error.

---

### 2.4 maphaskey (ToastStunt)

**Signature:** `maphaskey(map, key [, case_matters]) → INT`

**Flag arguments:** `case_matters` accepts an INT or a BOOL and is read by truth value (`function_info()` reports the position as -3); any other type raises `E_TYPE`.

**Description:** Tests if key exists in map. Returns 1 or 0.

**Arguments:**
- `map`: The map to search
- `key`: The key to look for
- `case_matters` (optional): If provided and true, string key matching is case-sensitive. If false or omitted, string keys match case-insensitively. Non-string keys always use exact matching.

Any key type that can be a map key is accepted, including anonymous objects.

**Examples:**
```moo
// Basic usage
maphaskey(["a" -> 1], "a")     => 1
maphaskey(["a" -> 1], "b")     => 0
maphaskey([1 -> 1], 1.0)       => 0    (different types)

// Case-insensitive matching (default or case_matters=0)
maphaskey(["a" -> 1], "A")     => 1

// Case-sensitive matching (case_matters=1)
maphaskey(["a" -> 1], "A", 1)  => 0
```

**Errors:**
- E_TYPE: First arg not a map; `key` is a LIST or MAP; `case_matters` not an INT or BOOL

---

## 3. Iteration

Maps can be iterated with for loops:

```moo
// Value only
for value in (map)
    // value receives each value
endfor

// Value and key
for value, key in (map)
    // value receives value, key receives key
endfor
```

**Examples:**
```moo
ages = ["Alice" -> 30, "Bob" -> 25];
for age, name in (ages)
    notify(player, name + " is " + tostr(age));
endfor

// Empty map - body does not execute
for value in ([])
    notify(player, "never printed");
endfor
```

### 3.1 Mutation During Iteration

The loop iterates over the map value it was given when it started. Changing or
reassigning the variable inside the loop does not affect the iteration.

**Example:**
```moo
m = ["a" -> 1, "b" -> 2, "c" -> 3];
for v, k in (m)
    m["new"] = 99;        // Creates new map, doesn't affect loop
    notify(player, k);
endfor
// Prints: a, b, c (not "new")
// After loop: m contains a, b, c, new
```

**Reassignment is visible after loop:**
```moo
m = ["a" -> 1, "b" -> 2];
for v, k in (m)
    if (k == "a")
        m = [];           // m is now empty, but loop continues on original
    endif
    notify(player, k);
endfor
// Prints: a, b
// After loop: m is []
```

---

## 4. Key Types

Maps support the following types as keys:

| Type | Notes |
|------|-------|
| INT | |
| FLOAT | NaN must not be used (see 4.1) |
| STR | Case-insensitive; the spelling is kept |
| OBJ | By object number |
| ERR | |
| BOOL | `true` and 1 are different keys |
| ANON | By reference |
| WAIF | By reference |

**Note:** LIST and MAP values cannot be used as map keys. Attempting to use them will result in E_TYPE.

Keys of different types are always different, so `[1 -> "a", 1.0 -> "b", true -> "c"]`
has three entries, although `1 == true` for values.

**Examples:**
```moo
[1 -> "one", 2 -> "two"]           // Integer keys
[#0 -> "system", #1 -> "wizard"]   // Object keys
[E_NONE -> "error key"]            // Error keys
```

### 4.1 Float Key Equality

Float keys compare **numerically**, as `==` does:

- **+0.0 vs -0.0:** The same key
- **Precision:** No tolerance, so `(0.1 + 0.2)` and `0.3` are different keys, though both print as `0.3`
- **NaN values:** A NaN key never matches, not even itself: looking it up or
  deleting it raises `E_RANGE`. Adding a NaN key to a map that already holds a
  FLOAT key can hang the server (the tree insertion in map.cc never finds its
  place). See math.md section 6.1 for where NaN comes from.

### 4.2 Reference Key Equality

**ANON and WAIF keys:**
- Use reference equality (identity comparison)
- Two distinct anonymous objects or waifs are different keys even if their properties match
- Same object referenced twice is the same key

---

## 5. Ordering

A map keeps its keys sorted, and iteration (`for`, `mapkeys()`,
`mapvalues()`, `toliteral()`) visits them in ascending key order, never in
insertion order. Two maps with the same pairs iterate identically however they
were built.

Keys of different types order by type: INT < OBJ < ERR < FLOAT < BOOL < STR <
ANON < WAIF. Within a type:

- INT, OBJ: numerically (full 64-bit range)
- ERR: by error code
- FLOAT: numerically
- BOOL: `false` before `true`
- STR: case-insensitively, by byte after folding ASCII letters to lower case
  (keys differing only in case are the same key)
- ANON, WAIF: by object identity; which of two such keys comes first is
  unspecified but does not depend on insertion order

```moo
mapkeys([1 -> "int", "z" -> "str", 3.14 -> "float", "a" -> "str2"])
=> {1, 3.14, "a", "z"}
mapkeys([true -> 1, false -> 0])
=> {false, true}
mapkeys(["b" -> 1, "A" -> 1, "_" -> 1, "Z" -> 1])
=> {"_", "A", "b", "Z"}
```

**Note:** `mapkeys(m)[i]` corresponds to `mapvalues(m)[i]` - these functions use the same iteration order

---

## 6. Error Handling

| Error | Condition |
|-------|-----------|
| E_TYPE | Non-map argument; LIST or MAP used as a key |
| E_RANGE | Key not found (indexing, ranges, `mapdelete`, `mapvalues`) |
| E_QUOTA | Map over `max_map_value_bytes` (see 1.4) |

---

## 7. Performance Notes

Maps are red-black trees (map.cc).

| Operation | Complexity |
|-----------|------------|
| `map[key]` | O(log n) |
| `maphaskey` | O(log n) when the map's size is already known, otherwise O(n) |
| `map[key] = value`, `mapdelete` | O(n) |
| `mapkeys`, `mapvalues`, iteration | O(n) |
| `in`, `is_member` | O(n) |
| Map constructor with n pairs | O(n^2) |

Finding, adding or removing a key takes O(log n) steps in the tree. The O(n)
cost of a change comes from the size limits (section 1.4): a map remembers its
size until it changes, and the next check adds up every entry again. An
assignment checks the size of the map it built, a constructor does so after
each pair, and a call with two or more arguments checks its argument list. A map
that something else still refers to is also copied before it is changed.
