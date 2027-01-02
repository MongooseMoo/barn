# MOO Cryptography Built-ins

## Overview

Several functions take or return **binary strings**, in which `~XX` stands for one
byte. [strings.md](strings.md) section 4 defines them.

A wrong number of arguments raises `E_ARGS` and a wrong argument type raises
`E_TYPE`, before any other error.

Where `E_QUOTA` is listed, the limit is `$server_options.max_string_concat`, and
the error is raised only when `$server_options.max_concat_catchable` is true.
Otherwise the task is aborted. See [strings.md](strings.md), Overview. `binary_hash()`,
`string_hmac()` and `binary_hmac()` apply the limit to the decoded bytes, and accept a
string over the limit once a function without this limit, such as `decode_binary()`,
has decoded one as long.

---

## 1. Hashing

### Algorithms and output

The three hash functions accept these algorithm names, in any case:

| Algorithm | Output Size |
|-----------|-------------|
| "MD5" | 32 hex chars |
| "SHA1" | 40 hex chars |
| "SHA224" | 56 hex chars |
| "SHA256" (default) | 64 hex chars |
| "SHA384" | 96 hex chars |
| "SHA512" | 128 hex chars |
| "RIPEMD160" | 40 hex chars |

The result is the digest in **uppercase** hexadecimal. If the optional `binary`
argument is true, the result is a binary string instead, with every byte of the
digest written as `~XX`, including printable ones. `binary` may be a value of any
type and is read by truth value.

### 1.1 string_hash

**Signature:** `string_hash(string [, algorithm [, binary]]) → STR`

**Description:** Hashes the bytes of `string` exactly as they are. `~` has no
special meaning.

**Examples:**
```moo
string_hash("hello")
// => "2CF24DBA5FB0A30E26E83B2AC5B9E29E1B161E5C1FA7425E73043362938B9824" (SHA256)

string_hash("hello", "MD5")
// => "5D41402ABC4B2A76B9719D911017C592"

string_hash("hello", "MD5", 1)
// => "~5D~41~40~2A~BC~4B~2A~76~B9~71~9D~91~10~17~C5~92"

string_hash("password", "SHA512")
// => "B109F3BBBC244EB82441917ED06D618B..."
```

**Errors:**
- E_TYPE: `string` or `algorithm` is not a string
- E_INVARG: Unknown algorithm

---

### 1.2 binary_hash

**Signature:** `binary_hash(string [, algorithm [, binary]]) → STR`

**Description:** Decodes `string` as a binary string and hashes the decoded bytes.
It differs from `string_hash()` only when `string` contains `~`.

**Examples:**
```moo
binary_hash("~61", "MD5") == string_hash("a", "MD5")   => 1
binary_hash("~00", "MD5")   => "93B885ADFE0DA089CDF634904FD59F71"
string_hash("~00", "MD5")   => "C62DB10C9F594C6A8F6B467A6048D18F"
```

**Errors:**
- E_TYPE: `string` or `algorithm` is not a string
- E_INVARG: Invalid binary string or unknown algorithm
- E_QUOTA: The decoded bytes exceed the string size limit (see Overview)

---

### 1.3 value_hash

**Signature:** `value_hash(value [, algorithm [, binary]]) → STR`

**Description:** Hashes the text that `toliteral(value)` returns. `value` may be of
any type.

**Examples:**
```moo
value_hash(123)        => "A665A45920422F9D417E4867EFDC4FB8A04A1F3FFF1FA07E998E86F7F7A27AE3"
value_hash("hello")    => "5AA762AE383FBB727AF3C7A36D4940A5B8C40A989452D2304FC958FF3F354E7A"
value_hash({1, 2, 3})  => "8298D0492354E620262B63E1D84FB85E1B3D9DF71672A4894441A5EE30B08C0C"
value_hash("hello") == string_hash(toliteral("hello"))   => 1
```

Strings that are equal with `==` but differ in case have different hashes.

**Errors:**
- E_TYPE: `algorithm` is not a string
- E_INVARG: Unknown algorithm
- E_QUOTA: The literal text exceeds the string size limit

---

## 2. Message Authentication

The HMAC functions accept only the algorithms `"SHA1"` and `"SHA256"` (default),
in any case. The result and the `binary` argument are as for the hash functions.

`key` is always a **binary string**, so a literal `~` in a key must be written
`~7E`.

### 2.1 string_hmac

**Signature:** `string_hmac(string, key [, algorithm [, binary]]) → STR`

**Description:** Computes the HMAC of the bytes of `string`, exactly as they are.

**Examples:**
```moo
string_hmac("hello", "key")
// => "9307B3B915EFB5171FF14D8CB55FBCC798C6C0EF1456D66DED1A6AA723A58B7B"

string_hmac("hello", "key", "SHA1")
// => "B34CEAC4516FF23A143E61D79D0FA7A4FBE5F266"
```

### 2.2 binary_hmac

**Signature:** `binary_hmac(string, key [, algorithm [, binary]]) → STR`

**Description:** Decodes `string` as a binary string and computes the HMAC of the
decoded bytes.

### 2.3 value_hmac

**Signature:** `value_hmac(value, key [, algorithm [, binary]]) → STR`

**Description:** Computes the HMAC of the text that `toliteral(value)` returns.

**Examples:**
```moo
value_hmac("hello", "key") == string_hmac(toliteral("hello"), "key")   => 1
```

### Errors

All three functions raise:
- E_TYPE: `string`, `key` or `algorithm` is not a string (the first argument of `value_hmac()` may be of any type)
- E_INVARG: Invalid binary string in `key`, or in the `string` of `binary_hmac()`; unknown algorithm
- E_QUOTA: The decoded bytes or the literal text exceed the string size limit

---

## 3. Password Hashing

### 3.1 crypt

**Signature:** `crypt(plaintext [, salt]) → STR`

**Description:** Hashes a password. The salt selects the algorithm and its settings,
which the result repeats at its start.

If `salt` is omitted or shorter than two characters, a random two-character salt is
used, which selects traditional DES.

**Salt formats:**

| Salt | Algorithm |
|------|-----------|
| Two characters from `./0-9A-Za-z` | Traditional DES. Only the first two characters of the salt and the first eight of the password count. |
| `$1$salt` | MD5, up to 8 salt characters |
| `$5$salt`, `$5$rounds=N$salt` | SHA-256, up to 16 salt characters |
| `$6$salt`, `$6$rounds=N$salt` | SHA-512, up to 16 salt characters |
| `$2a$NN$salt`, `$2x$NN$salt`, `$2y$NN$salt` | bcrypt, with a two-digit cost NN from 04 to 31 and 22 salt characters |
| Anything else | Passed to the system `crypt()` |

`rounds` must be from 1000 to 999999999. Without it the system default of 5000
applies. A salt with `rounds=` and no later `$`, such as `$6$rounds=1000`, goes to the
system's `crypt()`, and libxcrypt rejects it.

Toast computes `$2a$`, `$2x$` and `$2y$` itself. Every other format goes to the
system's `crypt()` function, so the formats available depend on the system C
library. With libxcrypt on Linux, `$2b$` (bcrypt) and `$y$` (yescrypt) also work. On
macOS, `$1$`, `$5$`, `$6$`, `$2b$` and `$y$` salts all give a traditional DES hash.
When the system function rejects a salt, `crypt()` returns what that function
returned: libxcrypt returns the string `"*0"`, or `"*1"` if the salt begins with
`*0`, neither of which is a valid hash. libxcrypt also returns these for a
`plaintext` of 512 bytes or more; `$2a$`, `$2x$` and `$2y$` have no such limit.
If that function returns a null pointer, `crypt()` raises `E_INVARG`.

**Strength restriction:** When the task permissions are not a wizard's, the
strength of the formats Toast parses cannot be changed:
- bcrypt (`$2a$`, `$2x$`, `$2y$`) must have cost 05 (`E_PERM` also for a salt with no cost)
- SHA-256 and SHA-512 must not have `rounds=N$`, not even `rounds=5000$`

Formats that Toast passes through unparsed, such as `$2b$` and `$y$`, are not
restricted.

**Verifying a password:** `crypt(password, stored) == stored` works for DES, MD5
and bcrypt hashes, with these exceptions:
- **SHA-256 and SHA-512:** Toast refuses a `$5$` or `$6$` salt that has a `$` after the salt characters, so a stored hash cannot be passed as the salt. Pass only the part before the last `$`.
- **DES:** Toast refuses any salt of three or more characters whose second character is `1`, `5` or `6` and that does not begin `$1$`, `$5$` or `$6$`. For such a hash, pass only its first two characters.

`==` ignores case when it compares strings. Use `strcmp()` or `equal()` to compare
hashes.

**Examples:**
```moo
crypt("password", "ab")        => "abJnggxhB/yWI"
crypt("password", "$1$salt")   => "$1$salt$qJH7.N4xYta3aEG/dfqo/0"
crypt("password", "$5$salt")   => "$5$salt$Gcm6FsVtF/Qa77ZKD.iwsJlCVPY0XSMgLJL0Hnww/c1"
crypt("password", "$2a$05$YUHhW1PlX0HjYEjiaETqZu")
// => "$2a$05$YUHhW1PlX0HjYEjiaETqZulWupFcTNlsRE9KQ7a//YUrWL4K6JZxS"

// Verify a password against a stored bcrypt hash
stored_hash = crypt("password", "$2a$05$YUHhW1PlX0HjYEjiaETqZu");
strcmp(crypt("password", stored_hash), stored_hash)   => 0
```

**Errors,** in the order they are checked:
- E_TYPE: An argument is not a string
- E_INVARG (message "Invalid salt"): Malformed cost or rounds, or one of the refused salts described above
- E_PERM (message "Cannot specify non-default strength"): See the strength restriction
- E_INVARG: bcrypt salt that is too short or has invalid characters, or a cost not written as exactly two digits and a `$`

---

### 3.2 salt (ToastStunt)

**Signature:** `salt(prefix, input) → STR`

**Description:** Builds a salt for `crypt()`. `prefix` selects the format, and
`input` is a binary string that supplies the random bytes. The same arguments
always give the same salt.

| Prefix | Bytes needed | Result |
|--------|--------------|--------|
| `""`, or anything beginning with two characters from `./0-9A-Za-z` | 2 | Two-character DES salt. The prefix itself is not used. |
| `$1$` | 3 | `$1$` and 4 characters, or 8 characters given 6 bytes or more |
| `$5$`, `$6$` | 3 | The prefix and 4 characters for every 3 bytes, up to 16 characters |
| `$5$rounds=N$`, `$6$rounds=N$` | 3 | As above, keeping the rounds (1000 to 999999999) |
| `$2a$`, `$2y$` | 16 | The prefix, cost 05 and 22 characters |
| `$2a$NN$`, `$2y$NN$` | 16 | As above with cost NN, from 04 to 31, written with at least two digits |

Extra bytes are ignored. `salt()` does not check permissions: any programmer can
build a salt that only a wizard can use with `crypt()`.

**Examples:**
```moo
salt("", "~00~01")                 => "./"
salt("$1$", "abcdef")              => "$1$V7qMYJaN"
salt("$2a$", "abcdefghijklmnop")   => "$2a$05$WUHhXETkX0fnYkrqZU3ta."
length(crypt("password", salt("$2a$", random_bytes(16))))   => 60
```

**Errors:**
- E_TYPE: An argument is not a string
- E_INVARG (message "Invalid prefix"): Unknown prefix, or malformed cost or rounds
- E_INVARG (message "Invalid binary input"): `input` is not a valid binary string
- E_INVARG: Too few bytes, or the prefix `$2x$`

---

### 3.3 argon2 (ToastStunt)

**Signature:** `argon2(plaintext, salt [, iterations [, memory [, parallelism]]]) → STR | MAP`

**Description:** Argon2id password hash (Argon2 version 19) with a 32-byte digest.
**Wizard-only.**

**Parameters:**
- `plaintext`: Password to hash
- `salt`: Salt string, at least 8 bytes, used exactly as it is (`~XX` is not decoded)
- `iterations`: Time cost (INT, default 3, at least 1)
- `memory`: Memory cost in KiB (INT, default 4096, at least 8 times `parallelism`)
- `parallelism`: Degree of parallelism (INT, default 1, at least 1)

**Returns:** The encoded hash. If libargon2 refuses the parameters, `argon2()` does
**not** raise an error: it returns a map with the keys `"error"` and `"message"`.

**Examples:**
```moo
argon2("password", "randomsalt")
// => "$argon2id$v=19$m=4096,t=3,p=1$cmFuZG9tc2FsdA$aPQFVt+W0xJpChm/lOpv6Js21hWIFwnk2YiebQpLPUg"

argon2("password", "short")
// => ["error" -> E_INVIND, "message" -> "Salt is too short"]
```

**Notes:**
- The three numbers are reduced to unsigned 32-bit values before use, so an `iterations` of -1 acts as 4294967295.
- No other task runs while `argon2()` or `argon2_verify()` computes a hash, except in a server built with the `THREAD_ARGON2` option in `options.h`, which is off by default. There the two functions suspend the task, and other tasks run until the hash is ready.
- The returned string carries a trailing NUL byte that counts toward its length: `length()` is one more than the number of visible characters, and comparing the value with `==` to the same text from another source gives 0. `tostr()` returns a copy without it. `argon2_verify()` accepts either form.

**Errors:**
- E_TYPE: `plaintext` or `salt` is not a string, or a number is not an integer
- E_PERM: The task permissions are not a wizard's

---

### 3.4 argon2_verify (ToastStunt)

**Signature:** `argon2_verify(hash, plaintext) → INT`

**Description:** Checks a password against an Argon2id hash. **Wizard-only.** The
hash is the first argument.

**Returns:**
- 1: Password matches hash
- 0: Password does not match, or `hash` is not a valid Argon2id hash

**Examples:**
```moo
argon2_verify(argon2("password", "randomsalt"), "password")   => 1
argon2_verify(argon2("password", "randomsalt"), "Password")   => 0
```

**Errors:**
- E_TYPE: An argument is not a string
- E_PERM: The task permissions are not a wizard's

---

## 4. Random Generation

### 4.1 random_bytes (ToastStunt)

**Signature:** `random_bytes(count) → STR`

**Description:** Returns `count` random bytes as a binary string. The server seeds its
random number generator from `/dev/urandom` when it starts.

`~` and bytes outside the printable range are written as `~XX`, so the result is usually
longer than `count` characters.

**Examples:**
```moo
length(decode_binary(random_bytes(32), 1))   => 32
random_bytes(0)                              => ""
```

**Errors:**
- E_TYPE: `count` is not an integer
- E_INVARG: `count` is negative or greater than 10000
- E_QUOTA: The binary string exceeds the string size limit

---

### 4.2 random

See [math.md](math.md).

---

## 5. Base64

Both functions take an optional `url_safe` argument, which may be of any type and
is read by truth value. If it is false (default), the alphabet uses `+` and `/`. If
it is true, the alphabet uses `-` and `_` in their place.

### 5.1 encode_base64 (ToastStunt)

**Signature:** `encode_base64(string [, url_safe]) → STR`

**Description:** Decodes `string` as a binary string and encodes the bytes as
base64. The result is padded with `=` unless `url_safe` is true.

**Examples:**
```moo
encode_base64("hello")             => "aGVsbG8="
encode_base64("hi", 1)             => "aGk"
encode_base64("~00~01")            => "AAE="
encode_base64("~FF~FE~FD~FC")      => "//79/A=="
encode_base64("~FF~FE~FD~FC", 1)   => "__79_A"
```

To encode a raw string that may contain `~`, pass it through `encode_binary()`
first.

**Errors:**
- E_TYPE: `string` is not a string
- E_INVARG: Invalid binary string
- E_QUOTA: 4 characters for every whole group of three bytes, which leaves out a last partial group, exceed the string size limit plus one, so a result can be up to 5 characters over the limit

---

### 5.2 decode_base64 (ToastStunt)

**Signature:** `decode_base64(string [, url_safe]) → STR`

**Description:** Decodes base64 and returns the bytes as a binary string.

**Semantics:**
- If `url_safe` is false, the length must be a multiple of 4.
- If `url_safe` is true, padding is optional. Without padding, a single character left over after the last full group of four is ignored. With padding, the length is not checked, and a wrong length can add a byte: `decode_base64("YWJjY=", 1)` returns `"abce"`.
- A string with exactly one character that is not `=` is always an invalid length.
- Only characters of the selected alphabet and `=` are accepted. Spaces and newlines are not.

**Examples:**
```moo
decode_base64("aGVsbG8=")     => "hello"
decode_base64("aGk", 1)       => "hi"
decode_base64("AAE=")         => "~00~01"
```

**Errors:**
- E_TYPE: `string` is not a string
- E_INVARG: Invalid character, a character after a `=`, more than two `=`, or an invalid length
- E_QUOTA: 3 bytes for every four characters of `string`, padding included, exceed the string size limit plus one. The length of the result itself is not limited: 1336 characters that decode to 1000 zero bytes give a result of 3000 characters under a limit of 1021
