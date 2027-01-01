# MOO Operators Specification

## Overview

MOO has 11 operator precedence levels. This document specifies the exact semantics of each operator.

---

## 1. Precedence Table (Low to High)

This is the precedence declaration block of ToastStunt's `parser.y`.

| Level | Operator | Associativity | Name |
|-------|----------|---------------|------|
| 1 | `=` | Right | Assignment (and scatter assignment) |
| 2 | `? \|` | Non-associative | Ternary |
| 3 | `\|\| &&` | Left | Logical OR and AND (one level) |
| 4 | `== != < <= > >= in` | Left | Comparison |
| 5 | `\|. &. ^.` | Left | Bitwise OR, AND, XOR (one level) |
| 6 | `<< >>` | Left | Shift |
| 7 | `+ -` | Left | Additive |
| 8 | `* / %` | Left | Multiplicative |
| 9 | `^` | Right | Power |
| 10 | `! ~ -` | Prefix | Unary |
| 11 | `. : [ ]` | Left | Postfix (applied left to right) |

The catch expression `` `expr ! codes => default' `` is bracketed and is an
atom, not a precedence level. `@` is not an operator: it only prefixes an
entry of a list literal or argument list (Section 5).

### Precedence Examples

```moo
// Boolean operator chains: || and && share one left-associative level
a && b || c           // Equivalent to: (a && b) || c
a || b && c           // Equivalent to: (a || b) && c
1 || 0 && 0           // => 0

// Bitwise binds tighter than comparison
x == y |. z           // Equivalent to: x == (y |. z)
a |. b &. c           // Equivalent to: (a |. b) &. c

// Unary binds tighter than power, postfix binds tighter than unary
-2 ^ 2                // Equivalent to: (-2) ^ 2 = 4
-x[1]                 // Equivalent to: -(x[1])

// Mixed arithmetic/power
2 + 3 * 4 ^ 5         // Equivalent to: 2 + (3 * (4 ^ 5))
                      // Power (9) > Multiply (8) > Add (7)

// Right-associative chains
2 ^ 3 ^ 2             // Equivalent to: 2 ^ (3 ^ 2) = 2 ^ 9 = 512
a = b = c             // Equivalent to: a = (b = c) - both get c's value

// The ternary does not chain without parentheses
a ? b | c ? d | e     // Syntax error; write a ? b | (c ? d | e)
a ? b ? c | d | e     // Legal: a ? (b ? c | d) | e

// Comparison chains (C-style, not Python)
1 < 2 < 3             // Equivalent to: (1 < 2) < 3 = 1 < 3 = 1
                      // NOT: 1 < 2 AND 2 < 3 (Python-style)
```

---

## 2. Assignment Operators

### 2.1 Simple Assignment (`=`)

```moo
variable = expression
```

**Semantics:**
- Evaluates `expression`
- Binds result to `variable`
- Returns the assigned value

**Valid targets (lvalues):**
- Local variables: `x = 5`
- Properties: `obj.prop = 5`
- Indexed elements: `list[i] = 5`
- Range assignment: `list[2..4] = {10, 20, 30}`

**Examples:**
```moo
// Multi-assignment (right-associative)
a = b = 5;            // Both a and b become 5
x = y = z = 0;        // All three set to 0

// Assignment in boolean context
if (x = get_value())  // Assigns result to x, then tests truthiness
    // x is now set AND condition tested

if (x = 0)            // x becomes 0, condition is false
```

**Errors:**
- An invalid target such as `1 = 2` or `x + 1 = 2` is a compile error (Section
  2.4), not a run-time error
- Assigning a property raises `E_TYPE` if the base is not an OBJ, ANON or WAIF
  or the name is not a string; `E_INVIND` if the object is not valid; `E_PROPNF`
  if the property does not exist; `E_PERM` if it is not writable. Built-in
  properties also check the value's type (`#0.name = 5` raises `E_TYPE`)

### 2.2 Indexed Assignment

```moo
list[index] = value
map[key] = value
```

**Semantics:**
- For lists: replaces element at 1-based index
- For maps: sets or adds key-value pair
- For strings: replaces one character
- The value of the expression is the assigned value, not the collection

The base must be a variable or property, possibly indexed itself:
`x[1][2] = v` stores into the nested value. Only the last index can be into a
string; `s[1][1] = "x"` on a string `s` raises E_TYPE. An inner index must
already exist: `m = []; m[1][2] = 5` raises E_RANGE.

**Maps:** assigning to a key that is not in the map adds it; it is not an
error. `t = ["a" -> 1]; t["b"] = 2;` gives `["a" -> 1, "b" -> 2]`. A key that
matches an existing key case-insensitively replaces that entry and the new
spelling is kept: after `u = ["First" -> 1]; u["fIRST"] = 2;`, `mapkeys(u)` is
`{"fIRST"}` (Toast `execute.cc` `OP_INDEXSET` calls `mapinsert`; conformance
`language/index_and_range.yaml` `caret_map_assign_computed_key`,
`language/equality.yaml` `map_equal_key_replacement_preserves_new_key`).

**Errors:**
- `E_RANGE`: Index outside `1..length` (lists and strings), or `^` or `$` on an
  empty map. Any other new map key is added.
- `E_TYPE`: Base is not a LIST, STR or MAP; a list or string index is not an
  INT; a map key is a LIST or MAP; or a string element is assigned a non-STR
- `E_INVARG`: A string element is assigned a string whose length is not 1
- `E_QUOTA`: The resulting list or map exceeds `max_list_value_bytes` /
  `max_map_value_bytes` (types.md Section 2.6)

Type errors are checked first, then the range, then the string length.

WAIF bases are described in Section 14.3.

### 2.3 Range Assignment

```moo
list[start..end] = replacement_list
```

**Semantics:**
- Replaces elements from `start` to `end` (inclusive)
- Replacement can be different length (list grows/shrinks)
- **Replacement must have the base's type**: a list range takes a LIST, a
  string range a STR, a map range a MAP; otherwise E_TYPE
- Assigning empty list deletes the range

**Bounds (lists and strings).** Range assignment bounds are looser than range
reads. With `len` the length of the base, E_RANGE is raised only when
`start > len + 1` or `end < 0`. Otherwise a start below 1 is treated as 1
(nothing before the range is kept) and an end above `len` is treated as `len`
(nothing after it is kept); the result is the elements before `start`, then the
replacement, then the elements after `end`. This holds for every start below 1,
including the most negative integer (Toast `execute.cc` `EOP_RANGESET`;
conformance `language/range_assign_bounds.yaml`,
`language/range_assign_min_int_start.yaml`). `start > end` inserts the
replacement before position `start`.

```moo
l = {1, 2};
l[0..1] = {9};        // {9, 2}
l[-1..0] = {9};       // {9, 1, 2}
l[0..5] = {9};        // {9}
l[3..2] = {9};        // {1, 2, 9}
l[4..3] = {9};        // E_RANGE (start > len + 1)
l[1..-1] = {9};       // E_RANGE (end < 0)
s = "abcdef";
s[-9223372036854775807 - 1..2] = "X";   // "Xcdef"
```

**Bounds (maps).** Both endpoints must be keys present in the map, otherwise
E_RANGE. The result holds the entries before `start`, the entries of the
replacement, and the entries after `end`, in key order. Where keys collide, an
entry after `end` wins over the replacement, and the replacement wins over an
entry before `start`. If `start` orders after `end` nothing is deleted.

```moo
m = [1 -> 1, 2 -> 2, 3 -> 3];
m[2..2] = [1 -> "n", 3 -> "z"];   // [1 -> "n", 3 -> 3]
```

**Examples:**
```moo
list = {1, 2, 3, 4, 5};
list[2..4] = {10, 20, 30};  // list = {1, 10, 20, 30, 5}
list[2..4] = {99};          // list = {1, 99, 5} (shrinks)
list[2..4] = {};            // list = {1, 5} (deletes elements 2-4)
list[2..2] = 5;             // E_TYPE (not a list)
```

**Errors:**
- `E_TYPE`: Replacement type differs from the base, base is not a LIST, STR or
  MAP, or a list/string bound is not an INT
- `E_RANGE`: Bounds as above
- `E_QUOTA`: The result exceeds the size limit for its type (types.md Section 2.6)

### 2.4 Assignment Targets

The left side of `=` must be one of:

| Target | Example |
|--------|---------|
| Variable | `x` |
| Property | `obj.name`, `obj.(expr)`, `$name` |
| Index | `target[i]`, where `target` is a variable, a property or an index of one |
| Range | `target[i..j]`, likewise |
| Scatter | `{a, ?b = 1, @rest}` (Section 6) |

Anything else is the compile error `Illegal expression on left side of
assignment.` Scatter targets may only be variables (`Scattering assignment
targets must be simple variables.`), must not be empty (`Empty list in
scattering assignment.`), may include at most one `@` target (``More than one `@'
target in scattering assignment.``), and may number at most 255.

---

## 3. Ternary Operator (`? |`)

```moo
condition ? true_expr | false_expr
```

**Semantics:**
1. Evaluate `condition`
2. If truthy, evaluate and return `true_expr`
3. If falsy, evaluate and return `false_expr`

**Short-circuit:** Only one branch is evaluated.

Objects, errors, anonymous objects and WAIFs are always falsy (Section 17).

**Examples:**
```moo
// Basic ternary
x > 0 ? "positive" | "non-positive"
valid(obj) ? obj.name | "invalid"

// Ternary with assignment (ternary binds tighter than =)
result = flag ? "yes" | "no"      // Assigns "yes" or "no" to result
flag ? x = 1 | (y = 2)            // Assigns to x OR y based on flag
flag ? x = 1 | y = 2              // Compile error: parsed as (flag ? x = 1 | y) = 2
```

---

## 4. Catch Expression

```moo
`expression ! error_codes`
`expression ! error_codes => default`
```

**Semantics:**
1. Evaluate `expression`
2. If no error, return result
3. If the raised value equals one of `error_codes` (compared as `==` does),
   return `default` if there is one, else the raised value
4. If error doesn't match, propagate error

**Error code forms:**
- `ANY` - Catch all errors (keyword in any letter case; must be the only code)
- `E_TYPE, E_RANGE` - Specific errors (comma = OR, not AND)
- `@list_expr` - Dynamic error list; a non-list raises E_TYPE. Without the `@`, a
  list is a single code that no error equals
- Any other expression - matched against the raised value, so
  `` `raise(1) ! 1 => "caught"' `` returns `"caught"`

The codes are the same argument list as `except` codes (statements.md Section
9.3). The default after `=>` is any expression, including an assignment:
`` `1 / 0 ! ANY => x = 5' `` assigns 5 to `x` and returns 5 (conformance
`language/expression_codes_and_defaults.yaml`).

**Examples:**
```moo
// Single error with default
`x / y ! E_DIV => 0`              // Returns 0 if division by zero

// Multiple errors (OR semantics)
`x / y ! E_DIV, E_TYPE => 0`      // Catches EITHER error, returns 0
`x / y ! E_DIV`                   // Catches only E_DIV, E_TYPE propagates

// Catch all
`risky() ! ANY => "failed"`       // Catches all errors
`obj.prop ! E_PROPNF`             // Catch missing property, return error code
```

---

## 5. Splice Operator (`@`)

```moo
@list_expression
```

**Contexts:**
1. **In list literals:** Flattens list into containing list
2. **In function and verb arguments:** Spreads list as arguments
3. **In except and catch codes:** Splices a list of codes
4. **In scatter assignment:** Marks the rest target (`@var`)

`@` is only legal as the prefix of one entry of such a list. It is not a
general operator: `{1/@{}}` is a syntax error (conformance
`language/parser_splice_operand.yaml`). The spliced operand is any expression,
including an assignment: `{@ret = {1, 2}}` assigns `ret` and yields `{1, 2}`.

**Type requirement:** The `@` operator requires a LIST operand. Splicing a non-list raises E_TYPE.

**Examples:**
```moo
// In list literals
{1, @{2, 3}, 4}           => {1, 2, 3, 4}
{@{1}, @{2, 3}}           => {1, 2, 3}
{1, @"string", 3}         => E_TYPE (cannot splice non-list)
{@[1 -> 2]}               => E_TYPE (a map is not a list)

// In function calls (mixed with regular args)
func(@{1, 2, 3})          // Calls func(1, 2, 3)
func(1, @{2, 3}, 4)       // Calls func(1, 2, 3, 4)
func(@list1, @list2)      // Concatenates both lists as args

// In scatter (rest target)
{a, @rest} = {1, 2, 3}    // a=1, rest={2, 3}
```

**Errors:**
- `E_TYPE`: Expression is not a LIST
- `E_QUOTA`: The resulting list exceeds `max_list_value_bytes` (types.md Section 2.6)

---

## 6. Scatter Assignment

```moo
{targets} = list_expression
```

**Target types:**
- Required: `var` - Must have value
- Optional: `?var` or `?var = default` - Uses default if missing
- Rest: `@var` - Collects remaining elements

**Semantics:**
1. Evaluate right side (must be list)
2. Bind elements left-to-right; spare elements fill optional targets from the left
3. Required targets must have values
4. Rest target collects remaining
5. Then evaluate the defaults of unfilled optional targets, left to right; an
   unfilled optional target without a default is left unchanged
6. The value of the whole expression is the right-side list

See statements.md Section 11 for the full binding order and error messages.

**Examples:**
```moo
// Exact match
{a, b, c} = {1, 2, 3}              // a=1, b=2, c=3

// Optional targets
{a, ?b = 0} = {1}                  // a=1, b=0 (default)
{a, ?b = 0} = {1, 2}               // a=1, b=2 (value provided)
{a, ?b} = {1}                      // a=1, b unchanged (still unset if it was unset)

// Rest target
{a, @rest} = {1, 2, 3, 4}          // a=1, rest={2,3,4}
{a, @rest} = {1}                   // a=1, rest={} (empty)
{a, ?b = 0, @rest} = {1}           // a=1, b=0, rest={}

// Scatter is an expression
v = ({a, @b} = {1, 2, 3})          // v={1, 2, 3}, a=1, b={2, 3}

// Errors
{a, b} = {1, 2, 3}                 => E_ARGS  // Too many values, no rest target
{a, b} = {1}                       => E_ARGS  // Not enough values for required b
```

**Errors:**
- `E_TYPE`: Right side is not a list
- `E_ARGS`: Not enough values for required targets
- `E_ARGS`: Too many values without rest target

On any of these errors no target is assigned.

---

## 7. Logical Operators

### 7.1 Logical OR (`||`)

```moo
left || right
```

**Semantics (short-circuit):**
1. Evaluate `left`
2. If truthy, return `left` value (don't evaluate right)
3. If falsy, evaluate and return `right`

**Short-circuit guarantee:** Right operand is NEVER evaluated if left is truthy.

**Examples:**
```moo
1 || 2              => 1
0 || 2              => 2
"" || "default"     => "default"
0 || ""             => ""      // Both falsy, returns right
"" || 0             => 0       // Both falsy, returns right
#0 || 5             => 5       // Every object is falsy

// Side effects - RIGHT NEVER CALLED
valid(obj) || obj:crash()      // verb not called if valid(obj) is truthy
1 || (x = 5)                   // x not assigned, returns 1
0 || (x = 5)                   // x assigned 5, returns 5
```

### 7.2 Logical AND (`&&`)

```moo
left && right
```

**Semantics (short-circuit):**
1. Evaluate `left`
2. If falsy, return `left` value (don't evaluate right)
3. If truthy, evaluate and return `right`

**Short-circuit guarantee:** Right operand is NEVER evaluated if left is falsy.

**Examples:**
```moo
1 && 2          => 2
0 && 2          => 0
#0 && 5         => #0      // Every object is falsy
"hi" && "bye"   => "bye"

// Chained short-circuit
a && b && c     // If a is falsy, neither b nor c evaluated
                // If a truthy but b falsy, c not evaluated

// Side effects - safe property/verb access
valid(obj) && obj.dangerous_property     // Property only accessed if valid
valid(obj) && obj:risky_verb()           // Verb only called if valid
```

### 7.3 Logical NOT (`!`)

```moo
!expression
```

**Semantics:**
- Returns `1` if expression is falsy
- Returns `0` if expression is truthy

`!obj` is `1` for every object, valid or not; use `!valid(obj)`.

---

## 8. Bitwise Operators

All bitwise operators require INT operands; any other type, BOOL included,
raises `E_TYPE`. There are no function forms.

### 8.1 Bitwise OR (`|.`)

```moo
left |. right
```

**Semantics:** Binary OR of integer bits

**Examples:**
```moo
12 |. 10        => 14      // 1100 | 1010 = 1110
```

### 8.2 Bitwise XOR (`^.`)

```moo
left ^. right
```

**Semantics:** Binary XOR of integer bits

**Examples:**
```moo
12 ^. 10        => 6       // 1100 ^ 1010 = 0110
```

### 8.3 Bitwise AND (`&.`)

```moo
left &. right
```

**Semantics:** Binary AND of integer bits

**Examples:**
```moo
12 &. 10        => 8       // 1100 & 1010 = 1000
```

### 8.4 Bitwise NOT (`~`)

```moo
~expression
```

**Semantics:** Binary NOT (ones complement) of integer

**Examples:**
```moo
~0              => -1      // All zeros → all ones
~(-1)           => 0       // All ones → all zeros
~5              => -6      // 00000101 → 11111010 (two's complement)
```

### 8.5 Left Shift (`<<`)

```moo
value << count
```

**Semantics:** Shift bits left, fill with zeros. Bits shifted out are lost.

**Examples:**
```moo
1 << 4          => 16
1 << 63         => -9223372036854775808
1 << 64         => 0
1 << 65         => E_INVARG
```

**Errors:**
- `E_TYPE`: Non-integer operand
- `E_INVARG`: Shift count negative or greater than 64

### 8.6 Right Shift (`>>`)

```moo
value >> count
```

**Semantics:** Logical right shift: zeros enter at the top, so shifting a negative
number by 1 or more gives a non-negative result (Toast `execute.cc`
`EOP_BITSHR`).

**Examples:**
```moo
8 >> 1          => 4
-8 >> 1         => 9223372036854775804
-1 >> 10        => 18014398509481983
-1 >> 63        => 1
-1 >> 0         => -1
-1 >> 64        => 0
```

**Errors:**
- `E_TYPE`: Non-integer operand
- `E_INVARG`: Shift count negative or greater than 64

---

## 9. Comparison Operators

`==`, `!=`, `<`, `<=`, `>` and `>=` return INT `1` (true) or `0` (false), never
BOOL. `in` returns an INT position.

### 9.1 Equality (`==`, `!=`)

```moo
left == right
left != right
```

**Semantics:**
- Different types are never equal, except BOOL and INT: `true` equals `1` and
  `false` equals `0`
- Any two values can be compared; `==` and `!=` raise no errors
- Lists/maps compared by value (deep)
- WAIFs and ANONs compare by reference identity: aliases are equal, separately created ones are unequal

**Type strictness:** INT and FLOAT are never equal. The BOOL and INT rule applies
inside lists and maps too (`{1} == {true}` is 1); no INT other than `0` and `1`
equals a BOOL (Toast `utils.cc` `equality`).

**String case:** `==` and `!=` compare strings case-insensitively, including
strings nested in lists and maps: `"a" == "A"` is 1 and `{"a"} == {"A"}` is 1.
Toast's `OP_EQ`/`OP_NE` call `equality(lhs, rhs, 0)` (`execute.cc`), and
conformance `language/string_comparison_case.yaml`
(`equality_operator_is_also_case_insensitive`) pins it. Use `equal()` or
`strcmp()` for a case-sensitive test.

**List equality:** Two lists are equal if they have the same length and all
corresponding elements are equal under these same rules.

**Map equality:** Two maps are equal if they have the same number of entries and,
taken in key order, equal keys and equal values. The order in which entries were
inserted does not matter.

```moo
["a" -> 1, "b" -> 2] == ["b" -> 2, "a" -> 1]   => 1 (true)
["a" -> 1] == ["A" -> 1]                       => 1 (strings ignore case)
["a" -> 1] == ["a" -> 1.0]                     => 0 (value types differ)
```

**Examples:**
```moo
// Basic equality
1 == 1              => 1
1 == 1.0            => 0 (different types!)
"a" == "A"          => 1
true == 1           => 1
true == 2           => 0

// Deep equality for collections
{1,2} == {1,2}      => 1
{1, {2, 3}} == {1, {2, 3}}   => 1      // Recursive deep comparison
["a" -> 1] == ["a" -> 1]     => 1      // Maps compared by value

// Float equality (numeric, no epsilon tolerance)
0.0 == -0.0         => 1
0.1 + 0.2 == 0.3    => 0      // Float precision issue
                              // Use abs(a - b) < epsilon for tolerance

// Invalid objects
#-1 == #-1          => 1      // Invalid objects can be compared by ID
#0 == #-1           => 0      // Different IDs
```

### 9.2 Ordering (`<`, `<=`, `>`, `>=`)

```moo
left < right
left <= right
left > right
left >= right
```

**Valid types:** INT, FLOAT, OBJ (by object number), ERR (by error number) and
STR, plus the special case below.

**Type strictness:** Both operands must be the **same type**. No INT/FLOAT
coercion, and BOOL does not compare with INT. LIST and MAP operands always raise
`E_TYPE`.

**String comparison:** Lexicographic by byte after folding ASCII letters to lower
case (C `strcasecmp`). The relational operators therefore compare strings case-insensitively, as `==` and `!=` do;
`equal()` and `strcmp()` are case-sensitive. (Conformance
`language/string_comparison_case.yaml`.)

**BOOL, ANON and WAIF:** Two values of one of these types always order as equal,
whatever they are: `<` and `>` are 0, `<=` and `>=` are 1. So `false < true` is 0
and `true <= false` is 1. This says nothing about `==` and does not make them
sortable: WAIF or ANON values as `sort()` keys raise `E_TYPE`. (Toast
`execute.cc` `OP_LT`, default case.)

**Examples:**
```moo
// Numeric comparison
1 < 2           => 1
1.0 < 2.0       => 1
1 < 1.0         => E_TYPE  // Type mismatch
#1 < #2         => 1
E_TYPE < E_DIV  => 1       // 1 < 2

// Relational string comparison folds ASCII case before ordering
"A" < "a"       => 0       // Equal after case folding
"a" < "B"       => 1       // Folded 'a' sorts before folded 'b'
"abc" < "ABD"   => 1       // Folded "abc" sorts before folded "abd"

// Comparison chaining (C-style, not Python)
1 < 2 < 3       // Equivalent to: (1 < 2) < 3
                // Evaluates: 1 < 3 => 1
                // NOT: 1 < 2 AND 2 < 3 (Python-style)
```

**Errors:**
- `E_TYPE`: Operands of different types (including INT vs FLOAT), or two LISTs or
  two MAPs

### 9.3 Membership (`in`)

```moo
element in collection
```

**Semantics by collection type:**

| Collection | Returns |
|------------|---------|
| LIST | 1-based index of the first equal element, 0 if none |
| MAP | 1-based position, in key order, of the first entry whose **value** is equal, 0 if none |
| STR | 1-based index of the first occurrence of the left string, 0 if none |

Lists and maps compare with the rules of `==`, so strings ignore case and `true`
matches `1`. The string search also ignores case. `in` does not look at map keys;
use `maphaskey()` (builtins/maps.md). `is_member()` is the case-sensitive form
for lists and maps.

**Examples:**
```moo
// List membership
2 in {1, 2, 3}        => 2
"A" in {"b", "a"}     => 2
5 in {1, 2, 3}        => 0

// Map membership searches values
"b" in [1 -> "a", 2 -> "b"]  => 2
"key" in ["key" -> 1]        => 0
1 in ["key" -> 1]            => 1

// String membership
"BC" in "abcd"        => 2
"z" in "abcd"         => 0
"" in "abcd"          => 1
```

**Errors:**
- `E_TYPE`: Right operand is not a LIST or MAP, unless both operands are STR
  (`1 in "123"` raises E_TYPE)

(Toast `execute.cc` `OP_IN`, `collection.cc` `ismember`.)

---

## 10. Shift Operators

See Sections 8.5 and 8.6.

---

## 11. Arithmetic Operators

### 11.1 Addition (`+`)

```moo
left + right
```

**By types:**

| Left | Right | Result |
|------|-------|--------|
| INT | INT | INT (sum) |
| FLOAT | FLOAT | FLOAT (sum) |
| INT | FLOAT | `E_TYPE` (no coercion) |
| STR | STR | STR (concatenation) |
| LIST | LIST | LIST (concatenation) |
| LIST | any other type | LIST (the value appended as one element) |

**Examples:**
```moo
1 + 2              => 3
1.5 + 2.5          => 4.0
"hello" + " world" => "hello world"
{1, 2} + {3, 4}    => {1, 2, 3, 4}
{1, 2} + 3         => {1, 2, 3}
{1, 2} + {{3}}     => {1, 2, {3}}
3 + {1, 2}         => E_TYPE
"a" + 1            => E_TYPE
```

**Errors:**
- `E_TYPE`: Any other combination, including two MAPs
- `E_FLOAT`: Float result not finite
- `E_QUOTA`: List result larger than `$server_options.max_list_value_bytes`, or
  string result longer than `$server_options.max_string_concat` (strictly
  greater raises; see types.md Section 2.6 for the default, which aborts the task
  instead; Toast `execute.cc` `OP_ADD`)

INT results wrap on overflow (types.md Section 2.1).

### 11.2 Subtraction (`-`)

```moo
left - right
```

**By types:**

| Left | Right | Result |
|------|-------|--------|
| INT | INT | INT |
| FLOAT | FLOAT | FLOAT |
| INT | FLOAT | `E_TYPE` (no coercion) |

**Errors:**
- `E_TYPE`: Any other combination
- `E_FLOAT`: Float result not finite

### 11.3 Multiplication (`*`)

```moo
left * right
```

**By types:**

| Left | Right | Result |
|------|-------|--------|
| INT | INT | INT |
| FLOAT | FLOAT | FLOAT |
| INT | FLOAT | `E_TYPE` (no coercion) |

**Examples:**
```moo
3 * 4       => 12
1.5 * 2.0   => 3.0
"ab" * 3    => E_TYPE
```

**Errors:**
- `E_TYPE`: Any other combination
- `E_FLOAT`: Float result not finite

### 11.4 Division (`/`)

```moo
left / right
```

**By types:**

| Left | Right | Result |
|------|-------|--------|
| INT | INT | INT (truncated toward zero) |
| FLOAT | FLOAT | FLOAT |
| INT | FLOAT | `E_TYPE` (no coercion) |

**Integer division:** Truncates toward zero (C semantics), not floor division.

**Examples:**
```moo
7 / 2           => 3       // Positive: truncate toward zero
-7 / 2          => -3      // Negative: truncate toward zero (NOT -4)
-7 / -2         => 3       // Both negative: result positive
7 / -2          => -3      // Mixed signs: truncate toward zero
```

**Division by -1:** Integer division by `-1` is negation with two's-complement
wrap, so the most negative integer divided by `-1` is itself
(`-9223372036854775808 / -1 => -9223372036854775808`) and
`9223372036854775807 / -1 => -9223372036854775807` (Toast `numbers.cc`
`do_divide`; conformance `builtins/math.yaml`, `minint_*`).

**Errors:**
- `E_TYPE`: Operands of different types, or not numbers; checked before the
  divisor, so `1 / 0.0` raises E_TYPE
- `E_DIV`: Division by zero (int or float)
- `E_FLOAT`: Float quotient not finite

### 11.5 Modulo (`%`)

```moo
left % right
```

**Operands:** INT % INT gives INT; FLOAT % FLOAT gives FLOAT; mixed types raise E_TYPE.

**Semantics:** Floored modulus: a nonzero result has the sign of the divisor
(right operand). Modulus by `-1` is `0` for every dividend, and divisors near
the integer limits do not overflow (Toast `numbers.cc` `do_modulus`;
conformance `builtins/math.yaml`, `int_modulus_*`, `float_modulus_*`,
`modulus_*_64bit`). The float result is `fmod(fmod(a, b) + b, b)`, unchecked:
when `fmod(a, b) + b` overflows the result is NaN, and no error is raised.

**Examples:**
```moo
15 % 4          => 3
-15 % 4         => 1       // Takes the divisor's sign
15 % -4         => -1
-15 % -4        => -3
-15.0 % 4.0     => 1.0     // Floats are floored the same way
5 % -9223372036854775808   => -9223372036854775803
-9223372036854775808 % -1  => 0
```

Because `/` truncates toward zero while `%` floors, `(a / b) * b + (a % b) == a`
does not hold when the operands have different signs and the division is not
exact.

**Errors:**
- `E_DIV`: Modulo by zero (int or float)
- `E_TYPE`: Operands of different types, or not numbers

---

## 12. Power Operator (`^`)

```moo
base ^ exponent
```

**Semantics:**
- INT ^ INT → INT (integer exponentiation)
- FLOAT ^ INT → FLOAT (float exponentiation)
- FLOAT ^ FLOAT → FLOAT (float exponentiation)
- INT ^ FLOAT → `E_TYPE` (no mixed type exponentiation)
- Any other combination → `E_TYPE`
- Right-associative: `2^3^2` = `2^(3^2)` = `2^9` = `512`

**Examples:**
```moo
// Basic exponentiation
2 ^ 10          => 1024 (INT)
2.0 ^ 10        => 1024.0 (FLOAT)
4.0 ^ 0.5       => 2.0

// Negative base
(-2) ^ 3        => -8      // Odd exponent: negative result
(-2) ^ 4        => 16      // Even exponent: positive result

// Zero exponent
2 ^ 0           => 1       // Any base to power 0 is 1
0 ^ 0           => 1       // By convention

// Negative exponent (INT base): the result stays INT
1 ^ -5          => 1
(-1) ^ -1       => -1      // Odd exponent
(-1) ^ -2       => 1       // Even exponent (parity exact for every 64-bit exponent)
2 ^ (-1)        => 0       // Any other nonzero base truncates to 0
(-2) ^ -1       => 0
0 ^ -1          => E_DIV
0.0 ^ -1        => E_FLOAT // FLOAT base: not E_DIV
2.0 ^ (-1)      => 0.5     // FLOAT base supports negative exponents

// Type mixing
2 ^ 3.5         => E_TYPE  // INT base with FLOAT exponent not allowed
                           // Use 2.0 ^ 3.5 instead

// Domain errors
(-1.0) ^ 0.5    => E_FLOAT // Imaginary result

// Underflow
2.0 ^ -2000     => E_FLOAT // Nonzero base underflowing to zero
0.5 ^ 2000      => E_FLOAT
2.0 ^ -1074     // Returns the smallest subnormal double; subnormal results are not errors
0.0 ^ 2.0       => 0.0     // A zero base is an exact zero
```

**Integer exponentiation** with a non-negative exponent is repeated
multiplication in 64-bit integers, wrapping on overflow (`2 ^ 63` is
`-9223372036854775808`, `2 ^ 64` is `0`). With a negative exponent
the result is `1` for base `1`, `-1` or `1` for base `-1` (odd or even
exponent), E_DIV for base `0`, and `0` for every other base (Toast
`numbers.cc` `do_power`; conformance `basic/types.yaml`, `power_*`).

**Float exponentiation** calls C `pow()` and raises E_FLOAT when `pow()` sets
`errno` or the result is not finite. A finite nonzero base whose result underflows
to zero raises E_FLOAT; subnormal results and a zero base do not (conformance `language/float_pow_underflow.yaml`).

---

## 13. Unary Operators

### 13.1 Logical NOT (`!`)

```moo
!expression
```

Returns `1` if falsy, `0` if truthy.

### 13.2 Bitwise NOT (`~`)

```moo
~expression
```

Returns ones complement. Requires INT; other types raise `E_TYPE`.

### 13.3 Negation (`-`)

```moo
-expression
```

Returns numeric negation. Requires INT or FLOAT; other types raise `E_TYPE`. The
most negative integer is its own negation.

---

## 14. Postfix Operators

### 14.1 Property Access (`.`)

```moo
object.property
object.(expression)
```

The base may be an OBJ, ANON or WAIF.

**Semantics:**
- Access property on object
- Dynamic form evaluates expression to property name

**Error precedence:** Object validity checked BEFORE property existence.

**Examples:**
```moo
#0.name         => "System Object" // Valid object
#0.missing      => E_PROPNF        // Property not found
#-1.name        => E_INVIND        // Invalid object checked FIRST
#-1.anything    => E_INVIND        // Not E_PROPNF
```

**Errors:**
- `E_TYPE`: Base is not an OBJ, ANON or WAIF, or the name is not a string (checked
  first, so `#-1.(5)` raises E_TYPE)
- `E_INVIND`: Invalid object
- `E_PROPNF`: Property not found
- `E_PERM`: Property not readable by the current programmer

### 14.2 Waif Property Access (`.`)

```moo
waif.property
```

**Semantics:** Access or assign a property on a WAIF. Copies of the same WAIF
are aliases, so a property assignment through one alias is visible through all
of them. Assigning the WAIF to one of its own properties, directly or through
a list, map or other WAIF, raises `E_RECMOVE`.

`waif.class` returns its class object and `waif.owner` its owner; `waif.wizard`
and `waif.programmer` return `0`. Assigning any of these four raises `E_PERM`.
Every other name `p` refers to the property `:p` defined on the class, and obeys
that property's `r` and `w` flags. If it has the `c` flag, the WAIF's owner
counts as the property's owner; otherwise the property's own owner does (Toast
`waif.cc` `waif_property_allows`).

### 14.3 Indexing (`[ ]`)

```moo
collection[index]
collection[start..end]
```

**Semantics:**
- Single index: get element (1-based), or the value stored under a map key
- Range: get sublist, substring or the part of a map between two keys (inclusive;
  types.md Section 5.2)

**Special indices:**
- `^` = first: `1` for a non-empty list or string, `0` for an empty one, the first
  key of a map
- `$` = last: the length of a list or string, the last key of a map

They refer to the innermost bracketed value, evaluated when the index is, and
are legal only inside index or range brackets, at any depth; elsewhere they are
a compile error. So `""[^..$]` and `{}[^..$]` are `[0..0]` and raise E_RANGE,
while `""[1..$]` is `""`. On an empty map `[^]`, `[$]` and `[^..$]` raise
E_RANGE. (Toast `execute.cc` `EOP_FIRST`/`EOP_LAST`; conformance `language/caret_empty_sequence.yaml`,
`builtins/map.yaml` `first_last_index`.)

**Errors:**
- `E_TYPE`: Base is not a LIST, STR, MAP or WAIF; a list or string index or bound
  is not an INT; or a map key or bound is a LIST or MAP
- `E_RANGE`: List or string index out of bounds, or map key not present

**WAIF indexing:** A WAIF whose valid class is owned by a wizard may dispatch
indexed access to executable class handlers. `waif[key]` calls `:_index` with
the key as its only argument and returns its result. `waif[key] = value` calls
`:_set_index` with the key and value; the handler's return value replaces the indexed base, so a handler returning `this`
preserves a local WAIF variable. `waif[a][b] = value` calls `:_index` with `a`,
stores into the result, and passes that to `:_set_index`. Ranges, `^` and `$` are
not supported on a WAIF and raise `E_TYPE`.

If the required handler is absent, or the WAIF class is not wizard-owned,
indexing raises `E_TYPE`. If the class has been recycled, indexing raises
`E_INVIND`.

(Conformance `language/waif_authority.yaml`.)

### 14.4 Verb Call (`:`)

```moo
object:verb(args)
object:(expression)(args)
```

**Semantics:**
- Call verb on object
- Dynamic form evaluates expression to verb name

**Errors:**
- `E_TYPE`: Verb name is not a string, or the base is a value with no handler
  (below)
- `E_INVIND`: Invalid object, or a WAIF whose class has been recycled
- `E_VERBNF`: No verb of that name with the `x` flag; a verb without `x` counts as
  not found
- `E_MAXREC`: Verb calls nested too deeply

**Verbs on other values:** When the base is an INT, FLOAT, STR, ERR, LIST or MAP,
the verb is looked up on the object held in `#0.int_proto`, `#0.float_proto`,
`#0.str_proto`, `#0.err_proto`, `#0.list_proto` or `#0.map_proto`, and runs with
`this` set to the value. An OBJ that is not valid uses `#0.obj_proto` the same
way. If the property is missing or does not hold a valid object, the call raises
`E_TYPE` (`E_INVIND` for an OBJ). BOOL has no such property and always raises
`E_TYPE`. (Toast `execute.cc` `OP_CALL_VERB`.)

**WAIFs:** `waif:name(args)` calls the verb `:name` on the WAIF's class, with
`this` set to the WAIF. The callee's `verb` variable holds `name` without the
colon.

---

## 15. Special Expressions

### 15.1 Dollar Property (`$`)

```moo
$property
$verb(args)
```

**Semantics:**
- `$property` = `#0.property`
- `$verb(args)` = `#0:verb(args)`

### 15.2 Index Markers

```moo
list[^]     // First element (same as list[1] when list is non-empty)
list[$]     // Last element (same as list[length(list)])
list[^..$]  // Entire list; E_RANGE when list is empty
```

See Section 14.3 for their exact meaning.

---

## 16. Operator Summary by Type

Comparison operators return INT. Operators not listed for a type raise `E_TYPE`,
except `&&`, `||`, `!`, `? |`, `==` and `!=`, which accept every type.

### 16.1 INT Operations

| Operator | Result |
|----------|--------|
| `+ - * / %` | INT (`/` truncates, `%` floors) |
| `^` | INT |
| `< <= > >= == !=` | INT |
| `\|. &. ^. ~ << >>` | INT |

### 16.2 FLOAT Operations

| Operator | Result |
|----------|--------|
| `+ - * / % ^` | FLOAT |
| `< <= > >= == !=` | INT |

### 16.3 STR Operations

| Operator | Result |
|----------|--------|
| `+` | STR (concat) |
| `< <= > >= == !=` | INT |
| `in` (STR in STR) | INT (index) |
| `[ ]` | STR (character or substring) |

### 16.4 LIST Operations

| Operator | Result |
|----------|--------|
| `+` | LIST (concat or append) |
| `== !=` | INT |
| `in` | INT (index) |
| `[ ]` | Value (index) or LIST (range) |

### 16.5 MAP Operations

| Operator | Result |
|----------|--------|
| `== !=` | INT |
| `in` | INT (position of a value) |
| `[ ]` | Value (key) or MAP (range) |

### 16.6 OBJ, ERR, BOOL, ANON and WAIF Operations

| Operator | Result |
|----------|--------|
| `== != < <= > >=` | INT (BOOL, ANON and WAIF always order as equal) |
| `.` | Property value (OBJ, ANON, WAIF) |
| `[ ]` | Result of the class's `:_index` verb (WAIF) |

---

## 17. Truthiness Summary

| Value | Truthy? |
|-------|---------|
| INT `0` | No |
| FLOAT `0.0`, `-0.0` | No |
| `""` | No |
| `{}` | No |
| `[]` | No |
| `false` | No |
| Any OBJ, valid or not | No |
| Any ERR | No |
| Any ANON | No |
| Any WAIF | No |
| Any other INT, FLOAT, STR, LIST or MAP | Yes |
| `true` | Yes |

(Toast `utils.cc` `is_true`.)
