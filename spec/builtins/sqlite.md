# MOO SQLite Built-ins

## Overview

Functions for embedded SQLite databases (`src/sqlite.cc`).

**Availability:** The functions exist only when the server is built with the SQLite library (`SQLITE3_FOUND`, set by the build when it finds the library).

**Permissions:** Every function requires a wizard programmer; anyone else gets `E_PERM`. A wrong argument count (`E_ARGS`) or type (`E_TYPE`) is raised before that check.

**Threading:** `sqlite_query()` and `sqlite_execute()` run in background threads and suspend the task (section 11).

### Vector search in Barn

Barn includes [sqlite-vec](https://github.com/asg017/sqlite-vec) on connections opened by `sqlite_open()`. Use a `vec0` virtual table to store embeddings and query their nearest neighbors.

```moo
db = sqlite_open(":memory:");
sqlite_query(db, "CREATE VIRTUAL TABLE embeddings USING vec0(embedding float[2])");
sqlite_execute(db, "INSERT INTO embeddings(rowid, embedding) VALUES (1, ?), (2, ?)", {"[3,4]", "[0,0]"});
rows = sqlite_execute(db, "SELECT rowid, distance FROM embeddings WHERE embedding MATCH ? AND k = 1 ORDER BY distance", {"[0,0]"});
// => {{2, 0.0}}
sqlite_close(db);
```

---

## 1. Database Connection

### 1.1 sqlite_open

**Signature:** `sqlite_open(STR path [, INT options]) → INT`

**Description:** Opens an SQLite database, creating the file if it does not exist, and returns a handle for the other functions.

**Parameters:**
- `path`: the database file, below the files directory. `":memory:"` opens an in-memory database and `""` a temporary one.
- `options`: the sum of the option values below. Without the argument the value is 6.

| Value | Option | Effect when set | Default |
|---|---|---|---|
| 2 | `SQLITE_PARSE_TYPES` | result text that looks like a number becomes INT or FLOAT (section 6); when unset every result value is a string | set |
| 4 | `SQLITE_PARSE_OBJECTS` | result text such as `"#123"` becomes OBJ; has no effect without `SQLITE_PARSE_TYPES` | set |
| 8 | `SQLITE_SANITIZE_STRINGS` | each newline in a result string becomes a tab | unset |

The argument replaces the default, so `sqlite_open(path, 8)` turns both kinds of parsing off and `sqlite_open(path, 14)` sets all three. Only the low 8 bits are kept, and bits other than these three have no effect.

**Path resolution:** Any path other than `":memory:"` or `""` is resolved the
way the file I/O builtins resolve names ([fileio.md](fileio.md), section 1): it must pass the file I/O path check
(otherwise plain `E_INVARG`), one leading `/` is dropped, and the files
directory (`files/`) is prepended. The resolved string is what
`sqlite_info(handle)["path"]` reports: `sqlite_open("x.sqlite")`
and `sqlite_open("/x.sqlite")` both report `"files/x.sqlite"`. In-memory
databases keep `":memory:"` or `""` unresolved. `file:` URIs and `?` parameters have no
special meaning; they are part of the file name.

**Duplicate opens:** Opening a file-backed database whose resolved path is
already open raises `E_INVARG` with message `"Database already open with
handle: N"` and the existing handle `N` as the error value; no second handle is
allocated. The strings are compared, not the files: `"x.sqlite"` and `"./x.sqlite"` can both be open.
In-memory databases are never duplicates: each `sqlite_open(":memory:")`
returns a distinct handle.

**Handle numbers** start at 1 and count up. A closed handle's number is not reused while another handle is open, and an open that SQLite refuses uses up a number too. Numbering restarts at 1 when no handle is open.

**Examples:**
```moo
db = sqlite_open("data.db");         // files/data.db
tempdb = sqlite_open(":memory:");    // in memory
raw = sqlite_open("data2.db", 0);    // every result value is a string
```

**Errors**, in the order they are checked:
- E_PERM: Caller is not wizard
- E_QUOTA: Too many handles open (message `"Too many database connections open."`, value 0)
- E_INVARG: Path rejected by the file I/O path check, or the database is already open (see above)
- E_NONE: `sqlite3_open` failed; raised with SQLite's message and value 0, for example `"unable to open database file"` for a path in a missing directory

A file that is not a database is opened without an error; the first statement on it returns `"file is not a database"`.

**Limits:** `$server_options.sqlite_max_handles` is the maximum number of open handles (default 20, `SQLITE_MAX_HANDLES` in `sqlite.h`). It is read at every open. A value that is not an INT means the default, and a negative one means no limit.

---

### 1.2 sqlite_close

**Signature:** `sqlite_close(INT handle) → INT`

**Description:** Closes the connection and returns 0. The handle becomes invalid. A transaction that was not committed is rolled back.

**Errors:**
- E_PERM: Caller is not wizard
- E_INVARG: Invalid handle (message `"Invalid database handle"`, the handle as value)
- E_PERM: A threaded `sqlite_query()` or `sqlite_execute()` on the handle has not finished (message `"Handle can't be closed until all worker threads are finished"`, value 0)

**Note:** The server closes every connection when it shuts down. Handles do not survive a restart.

---

### 1.3 sqlite_handles

**Signature:** `sqlite_handles() → LIST`

**Description:** Returns the open handles, in no particular order.

**Errors:**
- E_PERM: Caller is not wizard

---

### 1.4 sqlite_info

**Signature:** `sqlite_info(INT handle) → MAP`

**Description:** Returns a map that describes an open handle:

| Key | Value |
|---|---|
| `"path"` | the resolved path (see `sqlite_open`) |
| `"parse_types"`, `"parse_objects"`, `"sanitize_strings"` | 1 if the option is set, else 0 |
| `"locks"` | the number of `sqlite_query()` and `sqlite_execute()` calls on the handle that have not finished |

**Examples:**
```moo
sqlite_info(sqlite_open("data.db"))
// => ["locks" -> 0, "parse_objects" -> 1, "parse_types" -> 1, "path" -> "files/data.db", "sanitize_strings" -> 0]
```

**Errors:**
- E_PERM: Caller is not wizard
- E_INVARG: Invalid handle

---

## 2. Query Execution

### 2.1 sqlite_query

**Signature:** `sqlite_query(INT handle, STR sql [, ANY include_headers]) → LIST | STR | ERR`

**Description:** Runs every statement in `sql` in order (`sqlite3_exec`).

**Parameters:**
- `sql`: one or more statements separated by `;`. Text with no statement in it returns `{}`.
- `include_headers`: if true, each value in the result is paired with its column's name

**Returns:** a list of rows, each a list of values converted as in section 6. Rows of several statements follow one another in one list. Statements that give no rows add nothing, so an `INSERT` or `CREATE` alone returns `{}`. With `include_headers` each value is `{column name, value}`; a query without rows still returns `{}`.

**Examples:**
```moo
db = sqlite_open(":memory:");
sqlite_query(db, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)");   // => {}
sqlite_query(db, "INSERT INTO users (name) VALUES ('Alice'); INSERT INTO users (name) VALUES ('Bob')");

sqlite_query(db, "SELECT * FROM users");
// => {{1, "Alice"}, {2, "Bob"}}

sqlite_query(db, "SELECT * FROM users", 1);
// => {{{"id", 1}, {"name", "Alice"}}, {{"id", 2}, {"name", "Bob"}}}

sqlite_query(db, "SELECT 1; SELECT 2, 3");
// => {{1}, {2, 3}}
```

**Errors:**
- E_PERM: Caller is not wizard
- An invalid handle is not raised: the call returns the value `E_INVARG`.
- An SQL error is not raised: the call returns SQLite's message as a STR. For example, a second `BEGIN TRANSACTION;` inside a transaction returns `"cannot start a transaction within a transaction"`, and `SELECT * FROM nosuch` returns `"no such table: nosuch"`. Rows already collected are lost, the statements before the failing one keep their effect, and the ones after it do not run.
- E_QUOTA: see section 11

**Threading:** see section 11.

---

### 2.2 sqlite_execute

**Signature:** `sqlite_execute(INT handle, STR sql, LIST params) → LIST | STR | ERR`

**Description:** Prepares one statement, binds `params` to its parameters and runs it. Only the first statement in `sql` is used; anything after it is ignored, even if it is not valid SQL. There is no way to ask for column names.

**Parameters:**
- `sql`: a statement with `?` placeholders, or any other parameter form SQLite accepts (`?2`, `:name`, `@name`)
- `params`: the values, by parameter number, converted as in section 6. Use `{}` if there are none. Extra values are ignored, and a parameter without a value is NULL.

**Returns:** a list of rows, as `sqlite_query()` without headers.

**Examples:**
```moo
db = sqlite_open(":memory:");
sqlite_execute(db, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)", {});   // => {}
sqlite_execute(db, "INSERT INTO users (name) VALUES (?)", {"Alice"});               // => {}
sqlite_execute(db, "SELECT * FROM users WHERE name = ?", {"Alice"});
// => {{1, "Alice"}}
sqlite_execute(db, "UPDATE users SET name = ? WHERE id = ?", {"Carol", 1});         // => {}
```

**Errors:**
- E_PERM: Caller is not wizard
- An invalid handle is not raised: the call returns the value `E_INVARG`.
- An error while the statement is prepared, or before its first row, is not raised: the call returns SQLite's message as a STR, for example `"no such table: nosuch"` or `"UNIQUE constraint failed: t.a"`.
- An error after the first row is not reported at all: the call returns the rows before it. `sqlite_query()` returns the message in that case.
- `sql` with no statement in it returns the string `"not an error"`.
- E_QUOTA: see section 11

**Threading:** see section 11.

---

## 3. Metadata and Introspection

### 3.1 sqlite_last_insert_row_id

**Signature:** `sqlite_last_insert_row_id(INT handle) → INT`

**Description:** Returns the rowid of the most recent successful INSERT on the connection into a table that has rowids, or 0 if there was none.

**Examples:**
```moo
db = sqlite_open(":memory:");
sqlite_execute(db, "CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)", {});
sqlite_execute(db, "INSERT INTO users (name) VALUES (?)", {"Alice"});
sqlite_last_insert_row_id(db);   // => 1
sqlite_execute(db, "INSERT INTO users (name) VALUES (?)", {"Bob"});
sqlite_last_insert_row_id(db);   // => 2
```

**Errors:**
- E_PERM: Caller is not wizard
- E_INVARG: Invalid handle

**Note:** An INSERT that fails, an `INSERT OR IGNORE` that is ignored, and an INSERT into a `WITHOUT ROWID` table leave the value unchanged. An `INSERT OR REPLACE` that replaces a row sets it.

---

### 3.2 sqlite_limit

**Signature:** `sqlite_limit(INT handle, STR|INT category, INT value) → INT`

**Description:** Sets one of the connection's run-time limits (`sqlite3_limit`) and returns its previous value.

**Parameters:**
- `category`: a name or number from the table. Names are case-sensitive.
- `value`: the new limit. A negative value changes nothing, so -1 reads the limit. A value above SQLite's compiled-in maximum sets that maximum.

| Name | Number | Limit | Initial value |
|---|---|---|---|
| `"LIMIT_LENGTH"` | 0 | bytes in a string, BLOB or row | 1000000000 |
| `"LIMIT_SQL_LENGTH"` | 1 | bytes in an SQL statement | 1000000000 |
| `"LIMIT_COLUMN"` | 2 | columns in a table, index, view or result, and terms in a GROUP BY or ORDER BY | 2000 |
| `"LIMIT_EXPR_DEPTH"` | 3 | depth of an expression's parse tree | 1000 |
| `"LIMIT_COMPOUND_SELECT"` | 4 | terms in a compound SELECT | 500 |
| `"LIMIT_VDBE_OP"` | 5 | instructions in a prepared statement | 250000000 |
| `"LIMIT_FUNCTION_ARG"` | 6 | arguments of a function | 127 |
| `"LIMIT_ATTACHED"` | 7 | databases attached at the same time | 10 |
| `"LIMIT_LIKE_PATTERN_LENGTH"` | 8 | bytes in a LIKE or GLOB pattern | 50000 |
| `"LIMIT_VARIABLE_NUMBER"` | 9 | highest parameter number | 250000 |
| `"LIMIT_TRIGGER_DEPTH"` | 10 | trigger recursion depth | 1000 |
| `"LIMIT_WORKER_THREADS"` | 11 | auxiliary worker threads one statement may start | 0 |

The initial values come from the SQLite library the server is linked with; these are Debian's 3.40.1.

**Examples:**
```moo
sqlite_limit(db, "LIMIT_COLUMN", -1);    // => 2000, unchanged
sqlite_limit(db, "LIMIT_COLUMN", 100);   // => 2000, now 100
sqlite_limit(db, 2, -1);                 // => 100
```

**Errors:**
- E_PERM: Caller is not wizard
- E_INVARG: Invalid handle, unknown category, or a category that is neither STR nor INT

**Reference:** [SQLite C API: run-time limit categories](https://www.sqlite.org/c3ref/c_limit_attached.html)

---

## 4. Query Control

### 4.1 sqlite_interrupt

**Signature:** `sqlite_interrupt(INT handle) → INT`

**Description:** Stops the statements running on the connection as soon as possible (`sqlite3_interrupt`) and returns 0. With nothing running it does nothing, and a statement started later is not affected. Interrupting an INSERT, UPDATE or DELETE inside a transaction rolls the whole transaction back.

An interrupted `sqlite_query()` returns the string `"interrupted"`. So does `sqlite_execute()` if it has no row yet; otherwise it returns the rows it had (section 2.2).

**Examples:**
```moo
db = sqlite_open("data.db");
fork (5)
    sqlite_interrupt(db);      // stop the query below if it is still running
endfork
result = sqlite_query(db, "SELECT count(*) FROM huge_table AS a, huge_table AS b");
// => "interrupted", or the rows if the query took less than 5 seconds
```

**Errors:**
- E_PERM: Caller is not wizard
- E_INVARG: Invalid handle (message `"Invalid database handle"`, the handle as value)

---

## 5. SQL Injection Prevention

Never build SQL text from input. Pass values as parameters of `sqlite_execute()`:

```moo
user_input = "Alice'; DROP TABLE users; --";

// WRONG: sqlite_query() runs every statement in the text, including the DROP TABLE
sqlite_query(db, "SELECT * FROM users WHERE name = '" + user_input + "'");

// RIGHT: the value is bound and never parsed as SQL
sqlite_execute(db, "SELECT * FROM users WHERE name = ?", {user_input});
```

---

## 6. Data Type Mapping

### Parameters of sqlite_execute

| MOO type | Bound as |
|---|---|
| INT | INTEGER, all 64 bits |
| FLOAT | REAL |
| STR | TEXT |
| OBJ | TEXT such as `"#123"` |
| any other type (LIST, MAP, ERR, BOOL, ...) | nothing: the parameter is NULL |

To store a list or map, convert it to a string first, for example with `toliteral()` or `generate_json()`.

### Results

Every column is read as text (`sqlite3_column_text`) and converted from that text (`string_to_moo_type`), whatever its SQLite type. With `SQLITE_PARSE_TYPES` set the first rule that fits applies:

| Column text | MOO value |
|---|---|
| NULL | the string `"NULL"` |
| `#` and then a decimal integer, with `SQLITE_PARSE_OBJECTS` set | OBJ |
| a decimal integer, with or without a sign | INT; a number beyond 64 bits becomes the nearest INT |
| any other number `strtod()` accepts: `1.5`, `1e3`, `0x10` (16.0), `inf`, `nan` | FLOAT |
| anything else, including the empty string | STR |

Spaces around a number are allowed, so `" 42 "` is 42; text before the `#` of an object is not.

Without `SQLITE_PARSE_TYPES` every value is the column's text as a STR, and NULL is `""`.

As a result:

- The type stored does not decide the type returned: the TEXT `'42'` comes back as the INT 42, and the string `"#5"` as the object `#5`. Open the database with options 0 to get the text itself.
- A NULL cannot be told from the TEXT `'NULL'`. Use SQL such as `x IS NULL` or `typeof(x)` in the query.
- SQLite writes a REAL as text with 15 significant digits, so a FLOAT can lose its last digits: `0.1 + 0.2` comes back as `0.3`. The stored value is exact.
- Text and BLOBs end at the first NUL byte. Other bytes are returned as they are, with no `~XX` encoding.

---

## 7. PCRE Regular Expressions in SQL

A server built with PCRE2 (`PCRE2_FOUND`) defines the function behind SQLite's `REGEXP` operator on every connection. `text REGEXP pattern` is 1 if the Perl-compatible pattern matches anywhere in the text, else 0. Matching is case-sensitive; start the pattern with `(?i)` to ignore case.

```moo
sqlite_query(db, "SELECT name FROM users WHERE name REGEXP '^[AC]'");
// => {{"Alice"}, {"Carol"}}
```

A NULL operand or an invalid pattern is an SQL error: `"SQLite REGEXP called with invalid string."` (the text is NULL), `"SQLite REGEXP called with invalid pattern."` (the pattern is NULL), or a message such as `"PCRE2 compile error at offset 1: missing closing parenthesis"`.

---

## 8. Transaction Management

There are no transaction built-ins. Send `BEGIN`, `COMMIT`, `ROLLBACK`, `SAVEPOINT name`, `RELEASE name` and `ROLLBACK TO name` with `sqlite_query()` or `sqlite_execute()`.

SQL errors are returned, not raised, so `try` does not catch them. Check each result:

```moo
sqlite_query(db, "BEGIN");
ok = 1;
for step in ({{"UPDATE accounts SET balance = balance - ? WHERE id = ?", {100, 1}},
              {"UPDATE accounts SET balance = balance + ? WHERE id = ?", {100, 2}}})
    result = sqlite_execute(db, step[1], step[2]);
    if (typeof(result) != LIST)
        ok = 0;
        player:tell("Transaction failed: ", result);
        break;
    endif
endfor
sqlite_query(db, ok ? "COMMIT" | "ROLLBACK");
```

A transaction belongs to the connection, not to the task. When threading is on, each call suspends the task, and statements that other tasks run on the same handle meanwhile become part of the transaction.

---

## 9. Error Handling

```moo
result = sqlite_query(db, "INVALID SQL HERE");
if (typeof(result) == STR)
    player:tell("SQL error: ", result);
elseif (typeof(result) == ERR)
    player:tell("Invalid handle.");
else
    for row in (result)
        // ... handle row ...
    endfor
endif
```

| Result | Condition |
|-------|-----------|
| E_ARGS, E_TYPE raised | Wrong number or type of arguments, checked before the caller |
| E_PERM raised | Caller is not wizard, or `sqlite_close()` on a handle in use |
| E_INVARG raised | Invalid handle, rejected path, database already open, or unknown limit category |
| E_INVARG returned | Invalid handle in `sqlite_query()` or `sqlite_execute()` |
| E_QUOTA raised | Too many open handles, or too many threads or queued tasks (section 11) |
| E_NONE raised | `sqlite3_open` failed (the message is SQLite's) |
| STR returned | SQL error (SQLite's message) |

---

## 10. File Access from SQL

Only the path given to `sqlite_open()` is checked. SQL that names a file, such as `ATTACH DATABASE 'other.db' AS other` or `VACUUM INTO 'copy.db'`, can reach any file the server process can. A relative path there starts at the server's working directory, not at the files directory.

---

## 11. Threading

`sqlite_query()` and `sqlite_execute()` run in a background thread. The task is suspended until the result is ready, and other tasks run meanwhile. The other SQLite functions never suspend.

- After `set_thread_mode(0)` in the running verb they run at once in the server's main thread. The task is not suspended, and the whole server waits for the statement.
- The server has 2 background threads (`TOTAL_BACKGROUND_THREADS`; `thread_pool()` changes the number); further calls wait for one to be free. When `$server_options.max_background_threads` calls (default 20) of all threaded builtins are unfinished, the next one raises `E_QUOTA`. So does a call that would exceed the programmer's `queued_task_limit`. Neither limit applies after `set_thread_mode(0)`.
- SQLite runs in its serialized mode, so several tasks can use one handle safely. A call on a handle that is running an `sqlite_query()` waits until that query is done. An `sqlite_execute()` lets other calls on the handle in between its rows. All calls on a handle share its transaction.
- `kill_task()` ends the waiting task, not the statement. The statement runs to its end and keeps the handle in use; `sqlite_interrupt()` stops it.
- `resume()` raises `E_INVARG` for a waiting task, and `queued_tasks()` shows it as `"waiting on thread N"` in place of its start time.
- A checkpoint saves a waiting task as interrupted: after a restart from it, the call raises `E_INTRPT`.

Each statement outside a transaction commits by itself. Put many inserts between `BEGIN` and `COMMIT` to make them much faster.
