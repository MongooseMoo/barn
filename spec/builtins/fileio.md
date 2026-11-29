# MOO File I/O Built-ins

## Overview

ToastStunt's FileIO builtins (`src/fileio.cc`, compiled in with `#define FILE_IO 1`) read and write
files below the server's `files/` directory. Every one requires a wizard programmer; anyone else
gets plain `E_PERM`. `file_writelines` exists only in the Mongoose fork (mongoosemoo/toaststunt
`mongoose`).

Handles are C stdio `FILE` streams (glibc on Linux), so their buffering is visible from MOO; see
section 9.

---

## 1. Paths and the files directory

A path names something below `files/`: Toast resolves `name` as `"files/" + name`, dropping one
leading `/` (`file_resolve_path`). A name that starts with `..` or contains `/.` anywhere is
refused with `E_INVARG "Invalid pathname"`, the name as value (`file_verify_path`). Nothing else is
checked: a symbolic link inside `files/` is followed wherever it points, including outside
`files/`. Everything else is accepted, including:

- the empty name and `"/"`, which are `files/` itself (`file_open("", "r-tn")` opens the
  directory, `file_list("")` lists it, `file_size("")` stats it);
- a blank name such as `" "`, an ordinary file name;
- a trailing slash, which the kernel sees: `file_open("a.txt/", ...)` is "Not a directory".

The server never creates `files/`. When it is missing, every FileIO call fails with
`E_FILE "No such file or directory"` until `file_mkdir("")` creates it.

---

## 2. Errors

Every FileIO error is raised with a message and a value:

| Raise | Message | Value |
|---|---|---|
| a system call failed (`file_raise_errno`) | `strerror(errno)`, glibc's wording, e.g. "No such file or directory", "Not a directory", "Is a directory", "File exists", "Directory not empty", "Invalid argument" | the path, the handle's file name, or a tag named below |
| nothing was read or written and errno is 0 | `"End of file"` | `"End of file"` |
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

Catch them with `except e (ANY)`; `e[2]` is the message and `e[3]` the value.

---

## 3. Opening and closing

### file_open(STR name, STR mode) → INT

`mode` is exactly four characters: `r`, `w` or `a`; `+` (read and write) or `-`; `t` (text) or
`b` (binary); `f` (flush after every write) or `n`. It opens with `fopen` mode `r`, `w`, `a`, `r+`,
`w+` or `a+`.

- Checked in order: caller, path, mode, open-file limit, then `fopen`. A failing `fopen` raises
  `E_FILE` with strerror and value `"file_open"`.
- The limit is `$server_options.file_io_max_files` (default 256) open handles: `E_QUOTA
  "Too many files open"`.
- Handle numbers start at 1. A new handle takes the lowest unused number at or above the next
  number, and numbering restarts at 1 whenever no handle is open.

Text mode drops bytes outside printable ASCII on reading; binary mode reads and writes bytes as
`~XX` escapes.

### file_close(INT handle) → none

`fclose`: writes what is still buffered, then closes.

### file_name(INT handle) → STR

The name as given to `file_open` (`"/a.txt"` stays `"/a.txt"`).

### file_openmode(INT handle) → STR

Rebuilt from the mode bits: `r` if the handle can read, else `w`; then always `+`; then `t` or `b`;
then `f` or `n`. So `"r-tn"` gives `"r+tn"`, `"w-tn"` and `"a-tn"` give `"w+tn"`, and `"w+bf"`
gives `"r+bf"`.

### file_handles() → LIST

The open handle numbers.

---

## 4. Reading

### file_readline(INT handle) → STR

One line (`getline`), without its newline in text mode (binary mode keeps it as `~0A`). At end of
file: `E_FILE "End of file"`. A read error raises strerror with value `"readline"`.

### file_readlines(INT handle, INT start, INT end) → LIST

`start < 1` or `start > end` raises plain `E_INVARG` before the caller is checked. Otherwise it
rewinds, skips `start - 1` lines, collects lines up to line `end` or end of file, and leaves the
stream at the start of line `start`. If the file has fewer than `start - 1` lines it raises
`E_FILE "End of file"` (value `"End of file"`; a read error gives strerror and `"read_line"`) and
leaves the stream at end of file; with exactly `start - 1` lines it returns `{}`.

### file_read(INT handle, INT length) → STR

Reads with `fread` in chunks of at most 4096 bytes until it has `length` bytes or a chunk returns
nothing. From a pipe it waits for the whole count or end of file. Nothing read at all raises
`E_FILE`: "End of file" at end of file, or strerror with the handle's file name as value
(for example "Is a directory" for a handle on a directory).

### file_grep(INT handle, STR text [, FLAG all]) → LIST

Rewinds and returns `{line, number}` for the first line containing `text`, or every one when `all`
is true. The line is returned raw, without its newline but with any carriage return, and up to its
first NUL byte. A read that fails ends the search without raising.

### file_count_lines(INT handle) → INT

Rewinds and counts lines; a read that fails ends the count without raising.

---

## 5. Writing

### file_writeline(INT handle, STR line) → none

`fputs` of the line, then a newline. `fputs` stops at a NUL byte, so on a binary handle
`file_writeline(h, "a~00b")` writes `"a\n"`. A failure raises strerror with the handle's file name.

### file_writelines(handle, LIST lines) → none (Mongoose fork)

`file_writeline(handle, line)` for each line in order. An empty list does nothing and checks
nothing, not even the caller or the handle. Each line's own type errors name file_writeline:
`E_TYPE "Type mismatch (args[2] of file_writeline() expected string; got integer)"`. A failing line
stops the call; earlier lines stay written.

### file_write(INT handle, STR data) → INT

`fwrite` of all the data; returns the count written. Writing nothing (`file_write(h, "")`) raises
`E_FILE "End of file"`.

### file_flush(INT handle) → none

`fflush`: writes what is buffered and drops any read-ahead. A failure raises strerror with value
`"flushing"`.

---

## 6. Position

### file_seek(INT handle, INT offset, STR whence) → none

`whence` is `"SEEK_SET"`, `"SEEK_CUR"` or `"SEEK_END"`, in any case, nothing else. Returns 0. A
failure (such as a position before the start) raises strerror with the handle's file name:
"Invalid argument".

### file_tell(INT handle) → INT

The stream's position, counting buffered reads and writes.

### file_eof(INT handle) → INT

`feof`: 1 once a read has reached end of file, until a seek or rewind; 0 before, even when the
position is at the end.

---

## 7. File information

`file_size`, `file_mode`, `file_type`, `file_last_access`, `file_last_modify`, `file_last_change`
and `file_stat` take a path (STR) or a handle (INT). A path is `stat`ed (a missing one raises
strerror with the path as value); a handle is `fstat`ed, so its buffered writes are not counted.
Any other value raises `"Invalid FHANDLE"`.

- `file_size` → bytes.
- `file_mode` → the permission bits as three octal digits, e.g. `"644"`.
- `file_type` → `"reg"`, `"dir"`, `"fifo"`, `"block"`, `"socket"` or `"unknown"` (character
  devices are `"unknown"`).
- `file_last_access` → atime, `file_last_modify` → mtime, `file_last_change` → ctime.
- `file_stat` → `{size, type, mode, "", "", atime, mtime, ctime}`.

---

## 8. Directories and files

### file_list(STR path [, ANY detailed]) → LIST

The names in a directory, without `.` and `..`, in the order the directory gives them (not
sorted). With a true second argument each entry is `{name, type, mode, size}`. A missing path or a
file raises strerror with the path as value.

### file_mkdir(STR path) → none

One argument; `mkdir(path, 0777)`, so the umask sets the permissions. `file_mkdir("")` creates
`files/` when it is missing.

### file_rmdir(STR path) → none

`rmdir`: removes an empty directory; a regular file is refused with "Not a directory" and kept.

### file_remove(STR path) → none

`remove`: a file or an empty directory; a non-empty directory raises "Directory not empty".

### file_rename(STR from, STR to) → none

A refused `to` raises `"Invalid pathname"` with `to`. A refused `from` is renamed as `""` and fails
with "No such file or directory". Failures raise strerror with value `"rename"`.

### file_chmod(STR path, STR mode) → none

`mode` is exactly three octal digits, checked before the path. Failures raise strerror with value
`"chmod"`.

---

## 9. Buffering

A handle is a buffered stdio stream; the buffer is the file's `st_blksize` when that is below
8192, else 8192 bytes. As a result:

- Written data reaches the file when the buffer fills, on `file_flush`, `file_seek` or
  `file_close`, before a read that refills the buffer, or after every write on an `f` handle.
  Until then `file_size` of the file and other handles do not see it. 1000 `file_writeline`s of 10
  characters leave 8192 bytes on disk before `file_close`.
- A read fills the buffer, so later reads return the buffered bytes even if the file changed
  meanwhile. A `file_seek` to a position inside the buffer keeps it (after an earlier seek); a seek
  elsewhere, or when the stream's position is not yet known, reads the file again.
- End of file is sticky: once a read reaches it, `file_readline` and reads shorter than a buffer
  return "End of file" even after the file grows, until a seek. A read of a buffer or more reads
  the file directly.
- After a read error `file_readline` reports "End of file" until a rewind
  (`file_readlines`, `file_grep` and `file_count_lines` rewind).
- A write after a read on an `r+` handle goes where the read stopped.

---

## 10. Barn

Barn's `builtins/fileio_stdio.go` reproduces glibc 2.36's stdio for these calls, and its path
builtins use the resolved path with the same system calls, following symbolic links as Toast does.
On Windows, where `\` also separates components, Barn additionally refuses a name whose `..\`
would leave `files/`.
