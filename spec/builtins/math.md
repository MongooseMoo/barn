# MOO Math Built-ins

## Overview

Mathematical functions for arithmetic, trigonometry, and numeric operations.

None of these functions converts between INT and FLOAT. A parameter described
as a float accepts only a FLOAT, so `sqrt(4)` raises `E_TYPE`. Calling any
function with the wrong number of arguments raises `E_ARGS`. `toint()` and
`tofloat()` are documented in [types.md](types.md), `random_bytes()` in
[crypto.md](crypto.md), and the arithmetic operators in
[operators.md](../operators.md).

FLOAT results are shown as the server prints them, with 15 significant digits.

---

## 1. Basic Arithmetic

### 1.1 abs

**Signature:** `abs(number) → INT|FLOAT`

**Description:** Returns absolute value, in the type of the argument.

**Examples:**
```moo
abs(-5)     => 5
abs(5)      => 5
abs(-3.14)  => 3.14
```

The most negative integer has no positive counterpart and is returned
unchanged: `abs(-9223372036854775807 - 1)` is `-9223372036854775808`.

**Errors:**
- E_TYPE: Argument is not an INT or FLOAT

---

### 1.2 min

**Signature:** `min(num1 [, num2, ...]) → INT|FLOAT`

**Description:** Returns smallest value. All arguments must have the same type.

**Examples:**
```moo
min(3, 1, 4, 1, 5)  => 1
min(-5, 0, 5)       => -5
min(3.14, 2.71)     => 2.71
min(3)              => 3
min(1, 2.0)         => E_TYPE
```

**Errors:**
- E_ARGS: No arguments
- E_TYPE: Non-numeric argument, or a mixture of INT and FLOAT

---

### 1.3 max

**Signature:** `max(num1 [, num2, ...]) → INT|FLOAT`

**Description:** Returns largest value. All arguments must have the same type.

**Examples:**
```moo
max(3, 1, 4, 1, 5)  => 5
max(-5, 0, 5)       => 5
max(3.14, 2.71)     => 3.14
max(1.0, 2)         => E_TYPE
```

**Errors:**
- E_ARGS: No arguments
- E_TYPE: Non-numeric argument, or a mixture of INT and FLOAT

---

### 1.4 random

**Signature:** `random([max]) → INT`
**Signature:** `random(min, max) → INT`

**Description:** Returns a uniformly distributed random integer.

**Behavior:**
- `random()` → integer in [1, 9223372036854775807]
- `random(max)` → integer in [1, max]
- `random(min, max)` → integer in [min, max]; either bound may be negative

**Examples:**
```moo
random()         => 1234567890123456789  (varies)
random(6)        => 1-6 (dice roll)
random(1, 100)   => 1-100
random(5, 5)     => 5
```

**Errors:**
- E_INVARG: max < 1 in the one-argument form
- E_INVARG: min > max
- E_TYPE: Non-integer argument

`random()` and `frandom()` draw from one generator (a 64-bit Mersenne Twister),
which the server seeds when it starts. It is not suitable for secrets.

---

### 1.5 frandom (ToastStunt)

**Signature:** `frandom(max) → FLOAT`
**Signature:** `frandom(min, max [, precision]) → FLOAT`

**Description:** Returns random float.

**Behavior:**
- `frandom(max)` → float from 0.0 up to max
- `frandom(min, max)` → float from min up to max
- `frandom(min, max, precision)` → the same, rounded to `precision` decimal
  places (halves away from zero). A rounded result that would fall outside the
  bounds is replaced by the nearer bound, so it may have more decimal places
  than requested.

The bounds are not checked against each other. When `max` is below `min`, or
negative in the one-argument form, the result lies between them in the same way.

**Examples:**
```moo
frandom(10.0)          => 7.695...  (varies, 0.0-10.0)
frandom(1.0, 5.0)      => 3.638...  (varies, 1.0-5.0)
frandom(1.0, 5.0, 2)   => 3.64      (varies)
frandom(3.0, 3.0)      => 3.0
frandom(0.11, 0.14, 1) => 0.11      (0.1 is below the lower bound)
```

**Errors:**
- E_TYPE: `min` or `max` is not a FLOAT, or `precision` is not an INT
- E_INVARG: `precision` is below 0 or above 15
- E_ARGS: No arguments (zero-arg form does not exist)

---

### 1.6 reseed_random (ToastStunt)

**Signature:** `reseed_random() → INT`

**Description:** Seeds the generator behind `random()` and `frandom()` again
from the system's entropy source. Returns 0. There is no way to choose the seed.

**Errors:**
- E_PERM: Programmer is not a wizard

---

## 2. Formatting and Rounding

### 2.1 floatstr

**Signature:** `floatstr(float, precision [, scientific]) → STR`

**Description:** Formats float as string with specified precision, following
C's `%f` format, or `%e` when `scientific` is given and true.

**Parameters:**
- `float`: Number to format
- `precision`: Decimal places. Values above 21 (`__DECIMAL_DIG__` on x86-64)
  are treated as 21.
- `scientific`: If true, use scientific notation. Any type is accepted and read
  by truth value.

**Examples:**
```moo
floatstr(3.14159, 2)         => "3.14"
floatstr(3.14159, 4)         => "3.1416"
floatstr(1234567.89, 2, 1)   => "1.23e+06"
floatstr(2.5, 0)             => "2"
floatstr(3.14, 100)          => "3.140000000000000124345"
```

**Errors:**
- E_TYPE: First arg not a FLOAT, or second arg not an INT
- E_INVARG: Negative precision

---

### 2.2 ceil

**Signature:** `ceil(float) → FLOAT`

**Description:** Returns smallest whole number ≥ argument, as a FLOAT.

**Examples:**
```moo
ceil(3.2)   => 4.0
ceil(3.0)   => 3.0
ceil(-3.2)  => -3.0
```

**Errors:**
- E_TYPE: Non-float argument (integers not accepted)

---

### 2.3 floor

**Signature:** `floor(float) → FLOAT`

**Description:** Returns largest whole number ≤ argument, as a FLOAT.

**Examples:**
```moo
floor(3.8)   => 3.0
floor(3.0)   => 3.0
floor(-3.2)  => -4.0
```

**Errors:**
- E_TYPE: Non-float argument (integers not accepted)

---

### 2.4 trunc

**Signature:** `trunc(float) → FLOAT`

**Description:** Truncates toward zero.

**Examples:**
```moo
trunc(3.8)   => 3.0
trunc(-3.8)  => -3.0
trunc(-0.5)  => -0.0
```

**Errors:**
- E_TYPE: Non-float argument (integers not accepted)

---

### 2.5 round (ToastStunt)

**Signature:** `round(float) → FLOAT`

**Description:** Rounds to the nearest whole number, halves away from zero. The
result is a FLOAT.

**Examples:**
```moo
round(1.4)   => 1.0
round(2.5)   => 3.0
round(-2.5)  => -3.0
round(-0.4)  => -0.0
```

**Errors:**
- E_TYPE: Non-float argument (integers not accepted)

---

## 3. Trigonometric Functions

All angles in radians. All functions require FLOAT arguments (integers not accepted).

### 3.1 sin

**Signature:** `sin(angle) → FLOAT`

**Examples:**
```moo
sin(0.0)                => 0.0
sin(3.14159265359/2.0)  => 1.0
```

**Errors:**
- E_TYPE: Non-float argument

---

### 3.2 cos

**Signature:** `cos(angle) → FLOAT`

**Examples:**
```moo
cos(0.0)          => 1.0
cos(3.14159265)   => -1.0
```

**Errors:**
- E_TYPE: Non-float argument

---

### 3.3 tan

**Signature:** `tan(angle) → FLOAT`

**Examples:**
```moo
tan(0.0)                 => 0.0
tan(3.14159265359/4.0)   => 1.0000000000001
```

No FLOAT is exactly an odd multiple of π/2, so `tan()` never raises an error at
an asymptote. It returns a large number: `tan(3.14159265358979/2.0)` is
`618986325617924.0`.

**Errors:**
- E_TYPE: Non-float argument

---

### 3.4 asin

**Signature:** `asin(value) → FLOAT`

**Description:** Arc sine (inverse sine).

**Domain:** [-1, 1]
**Range:** [-π/2, π/2]

**Examples:**
```moo
asin(0.0)  => 0.0
asin(1.0)  => 1.5707963267949  (π/2)
```

**Errors:**
- E_TYPE: Non-float argument
- E_INVARG: |value| > 1

---

### 3.5 acos

**Signature:** `acos(value) → FLOAT`

**Description:** Arc cosine (inverse cosine).

**Domain:** [-1, 1]
**Range:** [0, π]

**Examples:**
```moo
acos(1.0)  => 0.0
acos(0.0)  => 1.5707963267949  (π/2)
```

**Errors:**
- E_TYPE: Non-float argument
- E_INVARG: |value| > 1

---

### 3.6 atan

**Signature:** `atan(value) → FLOAT`
**Signature:** `atan(y, x) → FLOAT`

**Description:** Arc tangent. The one-argument form returns a value in
[-π/2, π/2]. The two-argument form gives the angle of point (x, y), in [-π, π];
`atan(0.0, 0.0)` is `0.0`.

**Examples:**
```moo
atan(1.0)       => 0.785398163397448  (π/4)
atan(1.0, 1.0)  => 0.785398163397448  (π/4)
atan(1.0, -1.0) => 2.35619449019234   (3π/4)
```

**Errors:**
- E_TYPE: Non-float argument

---

### 3.7 sinh

**Signature:** `sinh(value) → FLOAT`

**Description:** Hyperbolic sine.

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: Overflow, such as `sinh(1000.0)`

---

### 3.8 cosh

**Signature:** `cosh(value) → FLOAT`

**Description:** Hyperbolic cosine.

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: Overflow, such as `cosh(1000.0)`

---

### 3.9 tanh

**Signature:** `tanh(value) → FLOAT`

**Description:** Hyperbolic tangent.

**Errors:**
- E_TYPE: Non-float argument

---

### 3.10 atan2 (ToastStunt)

**Signature:** `atan2(y, x) → FLOAT`

**Description:** The angle of point (x, y), as `atan(y, x)` computes it. Both
arguments are required.

**Examples:**
```moo
atan2(1.0, 1.0)    => 0.785398163397448
atan2(-1.0, -1.0)  => -2.35619449019234
atan2(0.0, 0.0)    => 0.0
```

**Errors:**
- E_TYPE: Non-float argument
- E_INVARG: Never caused by the arguments. `bf_atan2` (numbers.cc) tests the C
  `errno` without clearing it first, so a domain error left by an earlier call
  raises `E_INVARG` here: `atan2(1.0, 1.0)` directly after a caught
  `sqrt(-1.0)`. `atan(y, x)` does not have this fault.

---

### 3.11 asinh (ToastStunt)

**Signature:** `asinh(value) → FLOAT`

**Description:** Inverse hyperbolic sine, defined for every finite value.

**Examples:**
```moo
asinh(0.0)  => 0.0
asinh(1.0)  => 0.881373587019543
```

**Errors:**
- E_TYPE: Non-float argument

---

### 3.12 acosh (ToastStunt)

**Signature:** `acosh(value) → FLOAT`

**Description:** Inverse hyperbolic cosine.

**Domain:** value ≥ 1

**Examples:**
```moo
acosh(1.0)  => 0.0
acosh(2.0)  => 1.31695789692482
```

**Errors:**
- E_TYPE: Non-float argument
- E_INVARG: value < 1

---

### 3.13 atanh (ToastStunt)

**Signature:** `atanh(value) → FLOAT`

**Description:** Inverse hyperbolic tangent.

**Domain:** -1 < value < 1

**Examples:**
```moo
atanh(0.0)  => 0.0
atanh(0.5)  => 0.549306144334055
```

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: value is exactly 1.0 or -1.0
- E_INVARG: |value| > 1

---

## 4. Exponential and Logarithmic

All functions require FLOAT arguments (integers not accepted).

### 4.1 sqrt

**Signature:** `sqrt(value) → FLOAT`

**Description:** Square root.

**Examples:**
```moo
sqrt(4.0)   => 2.0
sqrt(2.0)   => 1.4142135623731
sqrt(0.0)   => 0.0
```

**Errors:**
- E_TYPE: Non-float argument
- E_INVARG: Negative argument

---

### 4.2 exp

**Signature:** `exp(value) → FLOAT`

**Description:** e raised to power.

**Examples:**
```moo
exp(0.0)  => 1.0
exp(1.0)  => 2.71828182845905  (e)
exp(2.0)  => 7.38905609893065
```

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: Overflow, such as `exp(1000.0)`, or underflow to zero, such as
  `exp(-1000.0)`

---

### 4.3 log

**Signature:** `log(value) → FLOAT`

**Description:** Natural logarithm (base e).

**Examples:**
```moo
log(1.0)       => 0.0
log(2.718281)  => 0.999999695226903
log(10.0)      => 2.30258509299405
```

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: value is 0.0 or -0.0
- E_INVARG: value < 0

---

### 4.4 log10

**Signature:** `log10(value) → FLOAT`

**Description:** Base-10 logarithm.

**Examples:**
```moo
log10(1.0)    => 0.0
log10(10.0)   => 1.0
log10(100.0)  => 2.0
```

**Errors:**
- E_TYPE: Non-float argument
- E_FLOAT: value is 0.0 or -0.0
- E_INVARG: value < 0

---

## 5. Advanced Math (ToastStunt)

### 5.1 cbrt

**Signature:** `cbrt(value) → FLOAT`

**Description:** Cube root.

**Examples:**
```moo
cbrt(8.0)   => 2.0
cbrt(-8.0)  => -2.0
```

**Errors:**
- E_TYPE: Non-float argument

---

### 5.2 simplex_noise (ToastStunt)

**Signature:** `simplex_noise(coords) → FLOAT`

**Description:** Returns simplex noise for 1D to 4D coordinates. The same
coordinates always give the same result.

**Parameters:**
- `coords`: LIST of 1 to 4 FLOAT values

**Returns:** FLOAT in approximately the range [-1.0, 1.0]. Each coordinate is
converted to a 32-bit C integer on the way, so one-dimensional coordinates
beyond that range can give results far outside it.

**Examples:**
```moo
simplex_noise({0.5})       => 0.27685546875
simplex_noise({0.5, 0.5})  => -0.526554027795399
```

**Errors:**
- E_TYPE raised: `coords` is not a list, or an element is not a FLOAT
- E_TYPE **returned as the value**, not raised: a list of floats (or an empty
  list) whose length is not 1 to 4. `bf_simplex_noise` (simplexnoise.cc) packs
  the error as an ordinary result, so a `try` or catch expression does not see it.

---

### 5.3 distance (ToastStunt)

**Signature:** `distance(coords1, coords2) → FLOAT`

**Description:** Returns the Euclidean distance between two points with any
number of dimensions. INT and FLOAT coordinates may be mixed freely.

**Examples:**
```moo
distance({0, 0}, {3, 4})              => 5.0
distance({5}, {-2.5})                 => 7.5
distance({1, 2, 3}, {1, 2.5, 3})      => 0.5
distance({}, {})                      => 0.0
```

The result is not checked for overflow: `distance({1e200}, {-1e200})` returns
an infinite FLOAT.

**Errors:**
- E_TYPE: An argument is not a list
- E_INVARG: The lists have different lengths (checked before the elements)
- E_TYPE: An element is not an INT or FLOAT

---

### 5.4 relative_heading (ToastStunt)

**Signature:** `relative_heading(from, to) → LIST`

**Description:** Returns `{heading, elevation}`, the direction from one
three-dimensional point to another in whole degrees.

**Parameters:**
- `from`, `to`: LISTs whose first three elements are the FLOAT coordinates
  x, y and z. Further elements are ignored.

**Returns:** Two INTs:
- `heading`: The angle of the displacement in the x-y plane, from 0 to 359,
  measured from the positive x axis towards the positive y axis.
- `elevation`: The angle above (positive) or below (negative) the x-y plane.

Nothing is checked for overflow: once the squared x or y displacement exceeds
the largest FLOAT, `elevation` is 0.

Both angles are truncated toward zero. The radian-to-degree factor in
`bf_relative_heading` (numbers.cc) is 57.2957795130823, slightly below 180/π, so
many exact angles come out one degree short.

**Examples:**
```moo
relative_heading({0.0, 0.0, 0.0}, {1.0, 0.0, 0.0})   => {0, 0}
relative_heading({0.0, 0.0, 0.0}, {1.0, 1.0, 0.0})   => {44, 0}
relative_heading({0.0, 0.0, 0.0}, {0.0, 1.0, 0.0})   => {89, 0}
relative_heading({0.0, 0.0, 0.0}, {0.0, -1.0, 0.0})  => {270, 0}
relative_heading({0.0, 0.0, 0.0}, {0.0, 0.0, -1.0})  => {0, -89}
relative_heading({0.0, 0.0, 0.0}, {0.0, 0.0, 0.0})   => {0, 0}
```

**Errors:**
- E_TYPE: An argument is not a list
- E_INVARG: Either list has fewer than three elements (checked before the elements)
- E_TYPE: One of the first three elements of either list is not a FLOAT

---

## 6. Error Handling

**Type Errors (E_TYPE):**
- All functions in sections 3 and 4, plus `cbrt`, `ceil`, `floor`, `trunc`,
  `round`, `frandom` and `floatstr`, require a FLOAT; passing an integer raises
  `E_TYPE`
- `abs()`, `min()` and `max()` accept INT or FLOAT, but `min()` and `max()` do
  not accept both in one call
- `random()` accepts only INT

**Domain Errors (E_INVARG):** the C library reports a domain error
- sqrt(x), log(x) and log10(x) where x < 0
- asin(x) and acos(x) where |x| > 1
- acosh(x) where x < 1
- atanh(x) where |x| > 1

**Range Errors (E_FLOAT):** the C library reports a range error, or the result
is not finite
- log(x) and log10(x) where x is zero
- atanh(x) where x is 1.0 or -1.0
- exp(x), sinh(x) and cosh(x) on overflow, and exp(x) on underflow to zero

**Argument Count Errors (E_ARGS):**
- min() and max() with no arguments
- Any function called with wrong number of arguments

### 6.1 Infinite and NaN Arguments

FLOAT literals, `tofloat()` and the arithmetic operators raise an error instead
of producing an infinity. Infinities come from `distance()` overflow and from
`parse_json("\"inf|float\"", "embedded-types")`, which also accepts `nan`. The
`%` operator does not check its result and can give NaN when its operands are
near the largest FLOAT, as in `1e308 % 1.7e308`. Given such an argument:

- `atan()`, `tanh()` and `exp()` return their limits for an infinity: ±π/2,
  ±1.0, and 0.0 for `exp()` of negative infinity. `exp()` of positive infinity
  raises `E_FLOAT`.
- `asin()`, `acos()` and `atanh()` of either infinity, and `sqrt()`, `log()`,
  `log10()` and `acosh()` of negative infinity, raise `E_INVARG`.
- Every other infinite argument, and every NaN, raises `E_FLOAT` in the
  functions of sections 3 (except `atan2()`) and 4 and in `cbrt()`, `ceil()`,
  `floor()` and `trunc()`. The two-argument `atan()` of infinite
  arguments has a finite result, which is returned.
- `abs()`, `round()`, `atan2()`, `frandom()` and `distance()` do not check, and
  can return an infinity or NaN. `floatstr()` gives `"inf"`, `"-inf"` or `"nan"`.
