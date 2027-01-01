# MOO File I/O Built-ins

## Overview

ToastStunt's FileIO builtins read and write files below the server's files directory: `files/` in
the working directory (`FILE_SUBDIR` in `options.h`), or the one named by the command-line option
`--file-dir` (`-i`). A server built with `#define FILE_IO 0` in `src/fileio.cc` (the default is 1)
does not have them. This document writes `files/` for the files directory.

Every one requires a wizard programmer; anyone else gets plain `E_PERM`. A wrong argument count
(`E_ARGS`) or type (`E_TYPE`) is raised before that check, and the caller is checked before
anything else (`file_readlines` checks its line range first).

---

## 1. Paths and the files directory

A path names something below `files/`; leading slashes make no difference, so `a.txt`, `/a.txt` and
`//a.txt` are the same file. A name that starts with `..` or contains `/.` anywhere is
refused with `E_INVARG "Invalid pathname"`, the name as value. Nothing else is
checked: a symbolic link inside `files/` is followed wherever it points, including outside
`files/`. These are accepted too:

- the empty name and `"/"`, which are `files/` itself: `file_open("", "r-tn")` opens the
  directory, `file_list("")` lists it, `file_size("")` gives its size;
- a blank name such as `" "`, an ordinary file name;
- a name that starts with one dot, such as `".h"`;
- a trailing slash, but on a regular file it fails: `file_open("a.txt/", "r-tn")` raises
  `E_FILE "Not a directory"`.

The server does not create `files/`. When it is missing, every call that takes a path fails with
`E_FILE "No such file or directory"` until `file_mkdir("")` creates it.

---

## 2. Errors

Apart from the errors above, FileIO errors have these messages and values:

| Raise | Message | Value |
|---|---|---|
| a system call failed (`E_FILE`) | the system's message, such as "No such file or directory", "Not a directory", "Is a directory", "File exists", "Directory not empty", "Invalid argument" or "No space left on device" | the path, the handle's file name, or a tag named below |
| nothing was left to read, or `file_write` was given `""` (`E_FILE`) | `"End of file"` | `"End of file"` |
| refused path | `"Invalid pathname"` (`E_INVARG`) | the path |
| not an open handle | `"Invalid FHANDLE"` (`E_INVARG`) | the value given |
| read on a write-only handle | `"File is open write-only"` (`E_INVARG`) | the handle |
| write on a read-only handle | `"File is open read-only"` (`E_INVARG`) | the handle |
| bad `~XX` escape on a binary handle | `"Invalid binary string"` (`E_INVARG`) | the handle |
| bad open mode | `"Invalid mode string"` (`E_INVARG`) | the mode string |
| bad `file_chmod` mode | `"Invalid mode string"` (`E_INVARG`) | 0 |
| bad `file_seek` whence | `"Invalid whence"` (`E_INVARG`) | 0 |
| `file_read` length below 1 | `"Record length must be positive"` (`E_INVARG`) | the length |
| too many open files | `"Too many files open"` (`E_QUOTA`) | 0 |

In `except e (ANY)`, `e[2]` is the message and `e[3]` the value.

---

## 3. Opening and closing

### file_open(STR name, STR mode) → INT

`mode` is exactly four lower-case characters:

- `r` reads an existing file, `w` empties the file or creates it, `a` creates a missing file and
  always writes at its end;
- `+` allows both reading and writing, `-` only the one named by the first character;
- `t` is text, `b` binary;
- `f` flushes after every write, `n` does not.

Checked in order: caller, path, mode, open-file limit, then the file. A file that cannot be opened
raises `E_FILE` with the system's message and value `"file_open"`.

The limit is `$server_options.file_io_max_files` open handles (default 256,
`FILE_IO_MAX_FILES`): `E_QUOTA "Too many files open"`. The option is read at every open. A value
that is not an INT means the default, and a negative one means no limit.

Handle numbers start at 1 and count up; a closed handle's number is not reused while another
handle is open. An open that fails because of the file uses up a number too. Numbering restarts at
1 whenever no handle is open.

The third mode character selects how strings and bytes are converted:

| | Reading | Writing |
|---|---|---|
| `t` text | keeps the space and the printable ASCII characters; drops every other byte, including tab, newline and carriage return | the string's bytes, unchanged: `~` is an ordinary character |
| `b` binary | keeps the same characters except `~`; every other byte, and `~`, becomes `~XX` with two uppercase hexadecimal digits | `~XX` (either case) becomes that byte; a `~` without two hexadecimal digits after it is `E_INVARG "Invalid binary string"` and nothing is written |

### file_close(INT handle) → INT

Writes what is still buffered, then closes. Returns 0. A failure to write is not
reported.

### file_name(INT handle) → STR

The name as given to `file_open` (`"/a.txt"` stays `"/a.txt"`).

### file_openmode(INT handle) → STR

Not always the string given to `file_open`: `r` if the handle can read, else `w`; then always `+`;
then `t` or `b`; then `f` or `n`. So `"r-tn"` gives `"r+tn"`, `"w-tn"` and `"a-tn"` give `"w+tn"`,
and `"w+bf"` gives `"r+bf"`.

### file_handles() → LIST

The open handle numbers, in no particular order.

---

## 4. Reading

### file_readline(INT handle) → STR

One line of any length, without its newline in text mode (binary mode keeps it as
`~0A`). At end of file: `E_FILE "End of file"`. A read error raises the system's message with value
`"readline"`.

### file_readlines(INT handle, INT start, INT end) → LIST

`start < 1` or `start > end` raises plain `E_INVARG` before the caller is checked. Otherwise it
returns lines `start` to `end`, or to the end of the file, whatever the position was, and leaves the
position at the start of line `start`. If the file has fewer than `start - 1` lines it raises
`E_FILE "End of file"` and leaves the position at end of file; with exactly `start - 1` lines it
returns `{}`. A read error before line `start` raises the system's message with value `"read_line"`;
a later one ends the list without raising.

### file_read(INT handle, INT length) → STR

Reads up to `length` bytes of the file, fewer only at its end. A text handle returns a shorter string
when it drops some bytes, and a binary handle a longer one when it writes escapes. From a pipe it
waits for the whole count or end of file. When there is nothing to read it raises `E_FILE`: "End of
file" at end of file, or the system's message with the handle's file name as value (for example "Is a
directory" for a handle on a directory).

### file_grep(INT handle, STR text [, INT|BOOL all]) → LIST

Searches from the start of the file and returns a list of `{line, number}` pairs: one for the first
line containing `text`, or one for every such line when `all` is true; `{}` when there is none. Case
is ignored, and an empty `text` matches every line. `text` is compared with the file's raw bytes:
`~XX` in it is not decoded, even on a binary handle. The search stops after the line that ends it, so
the next read continues there. The line is returned raw, without its newline but with any carriage
return, and up to its first NUL byte. A read that fails ends the search without raising.

### file_count_lines(INT handle) → INT

The number of lines in the whole file, including a last one without a newline. It leaves the position
at end of file. A read that fails ends the count without raising.

---

## 5. Writing

### file_writeline(INT handle, STR line) → INT

Writes the line and a newline. On a binary handle the line ends at its first NUL byte:
`file_writeline(h, "a~00b")` writes `"a"` and a newline. Returns 0. A failure raises the system's
message with the handle's file name.

### file_write(INT handle, STR data) → INT

Writes all the data, with no newline added; returns the number of bytes written. Writing nothing
(`file_write(h, "")`) raises `E_FILE "End of file"`.

On an `f` handle both write functions flush after the write and ignore a failure of that flush.

### file_flush(INT handle) → INT

Writes what is buffered and drops any read-ahead. Returns 0. A failure raises the system's message
with value `"flushing"`.

---

## 6. Position

### file_seek(INT handle, INT offset, STR whence) → INT

`whence` is `"SEEK_SET"`, `"SEEK_CUR"` or `"SEEK_END"`, in any case, nothing else. Returns 0. A
position before the start raises `E_FILE "Invalid argument"` with the handle's file name.

### file_tell(INT handle) → INT

The position in the file, counting what is written but still buffered.

### file_eof(INT handle) → INT

1 once a read has reached end of file, until the position is set again; 0 before, even when the
position is at the end.

---

## 7. File information

Each of these takes one argument, a path (STR) or an open handle (INT). For a path, symbolic links
are followed; a missing one raises the system's message with the path as value. For a handle,
buffered writes are not counted. A value of any other type raises
`E_INVARG "Invalid FHANDLE"` with the value.

| Function | Returns |
|---|---|
| `file_size(STR path \| INT handle)` → INT | the size in bytes |
| `file_mode(STR path \| INT handle)` → STR | the permission bits as three octal digits, e.g. `"644"`, without the set-user-ID, set-group-ID and sticky bits |
| `file_type(STR path \| INT handle)` → STR | `"reg"`, `"dir"`, `"fifo"`, `"block"`, `"socket"` or `"unknown"` (character devices are `"unknown"`) |
| `file_last_access(STR path \| INT handle)` → INT | the time of the last access, in seconds since 1970 |
| `file_last_modify(STR path \| INT handle)` → INT | the time of the last change to the contents |
| `file_last_change(STR path \| INT handle)` → INT | the time of the last change to the contents or the file's status, such as its mode |
| `file_stat(STR path \| INT handle)` → LIST | `{size, type, mode, "", "", atime, mtime, ctime}`, the values the functions above give; the fourth and fifth are always empty strings |

---

## 8. Directories and files

### file_list(STR path [, ANY detailed]) → LIST

The names in a directory, without `.` and `..`, in the order the directory gives them (not
sorted). With a true second argument each entry is `{name, type, mode, size}`, each value as in
section 7. A missing path or a file raises the system's message with the path as value, and so does a
detailed listing of a directory with a broken symbolic link in it.

### file_mkdir(STR path) → INT

Makes a directory with mode 777 less the server's umask. Returns 0. `file_mkdir("")` creates
`files/` when it is missing.

### file_rmdir(STR path) → INT

Removes an empty directory and returns 0. A regular file is refused with "Not a directory" and kept.

### file_remove(STR path) → INT

Removes a file or an empty directory and returns 0; a non-empty directory raises "Directory not
empty". A symbolic link is removed itself, not the file it points to.

### file_rename(STR from, STR to) → INT

Returns 0. It can move a file to another directory, and it replaces an existing file named `to`.
A refused `to` raises `"Invalid pathname"` with `to`. A refused `from` does not: it fails
with "No such file or directory". Failures raise the system's message with value `"rename"`.

### file_chmod(STR path, STR mode) → INT

`mode` is exactly three octal digits, such as `"644"`, checked before the path. Returns 0. Failures
raise the system's message with value `"chmod"`.

---

## 9. Buffering

Reads and writes go through a buffer in the handle. Its size is the file's `st_blksize` when that is
below 8192, else 8192 bytes. As a result:

- Written data reaches the file when the buffer fills, on `file_flush`, `file_seek` or
  `file_close`, before a read that refills the buffer, or after every write on an `f` handle.
  Until then `file_size` of the file and other handles do not see it. With `st_blksize` 4096, 1000
  `file_writeline`s of 10 characters leave 8192 bytes on disk before `file_close`.
- A read fills the buffer, so later reads return the buffered bytes even if the file changed
  meanwhile. The handle's first `file_seek`, when it comes after a read, makes the next read use the
  file again. Any other seek to a position inside the buffer keeps the buffer, and one elsewhere does
  not.
- End of file is sticky: once a read reaches it, `file_readline` and reads shorter than a buffer
  raise "End of file" even after the file grows, until a seek. A read of a buffer or more reads
  the file directly.
- After a read error `file_readline` raises "End of file", even after a seek, until `file_readlines`,
  `file_grep` or `file_count_lines` has read the file.
- A write after a read on an `r+` handle goes where the read stopped.
