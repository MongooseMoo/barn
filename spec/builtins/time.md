# MOO Time Built-ins

## Overview

Functions for time and date operations.

---

## 1. Current Time

### 1.1 time

**Signature:** `time() → INT`

**Description:** Returns current Unix timestamp (seconds since 1970-01-01 00:00:00 UTC).

**Examples:**
```moo
time()   => 1703419200 (varies)
```

---

### 1.2 ftime (ToastStunt)

**Signature:** `ftime([clock_type]) → FLOAT`

**Description:** Returns a clock reading in seconds with sub-second precision
(numbers.cc `bf_ftime`).

**Parameters:**
- `clock_type` (optional INT): Clock source
  - omitted: Real-time clock (wall clock time since the Unix epoch)
  - 2: Raw monotonic clock (`CLOCK_MONOTONIC_RAW`, not adjusted by NTP)
  - any other integer, including 0: Monotonic clock (`CLOCK_MONOTONIC`, not
    affected by changes to the system time; on Linux, time since boot)

**Examples:**
```moo
ftime()      => 1703419200.12346   (real time)
ftime(1)     => 433501.445197      (monotonic)
ftime(2)     => 433635.761586      (raw monotonic)
```

**Notes:**
- Monotonic clocks are useful for measuring elapsed time intervals
- The real-time clock can jump backwards if system time is adjusted
- On macOS every integer argument selects the system clock

**Errors:**
- E_TYPE: `clock_type` is not an integer

---

## 2. Time Formatting

### 2.1 ctime

**Signature:** `ctime([time]) → STR`

**Description:** Converts Unix timestamp to human-readable local time string
(numbers.cc `bf_ctime`).

**Parameters:**
- `time` (optional INT): Unix timestamp. If omitted, uses current time.

**Returns:** String in format `"Www Mmm dd hh:mm:ss yyyy TZ"` where:
- Www = day of week (3 chars)
- Mmm = month (3 chars)
- dd = day of month (2 characters, space-padded)
- hh:mm:ss = time in 24-hour format
- yyyy = year, without padding (years before 1000 or after 9999 have fewer or
  more digits, and years before 0 have a minus sign)
- TZ = timezone abbreviation of the server's local time zone at that time

**Examples** (server in US Mountain time):
```moo
ctime()              => "Sun Jan  4 00:10:54 2026 MST"
ctime(1000000000)    => "Sat Sep  8 19:46:40 2001 MDT"
ctime(time())        => current time string
```

**Notes:**
- Uses local timezone (result varies by server location)
- A timestamp above 67723044291792000 (2147483647 years of 365 days) is treated
  as that value

**Errors:**
- E_TYPE: Non-integer timestamp
- E_INVARG: The system cannot represent the time as a date, for example
  `ctime(-9223372036854775807)`

---

## 3. Timing

`ticks_left()` and `seconds_left()` are documented in [tasks.md](tasks.md)
§4.1 and §4.2.

---

## 4. Idle Time

`idle_seconds()` and `connected_seconds()` are documented in
[network.md](network.md).

---

## 5. Error Handling

| Error | Condition |
|-------|-----------|
| E_TYPE | Argument is not an integer |
| E_INVARG | `ctime()` of a time that cannot be represented |
| E_ARGS | Wrong argument count |
