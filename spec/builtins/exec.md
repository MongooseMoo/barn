# MOO Process Execution Built-ins

## Overview

`exec()` (`src/exec.cc`) runs a program from the server's executables directory. It is always
registered; no server option turns it off. The calling task is suspended until the program exits.

---

## 1. Process Execution

### 1.1 exec

**Signature:** `exec(LIST command [, STR input [, LIST environment]]) → LIST`

**Description:** Starts a program, suspends the task, and returns the program's exit code and output once it has exited.

**Parameters:**
- `command`: a list of strings: the program's path (see section 2), then its arguments. The program gets the strings as they are, with no `~XX` decoding and no shell expansion. Its `argv[0]` is the path as given, without the executables directory.
- `input`: the program's standard input, as a binary string: `~XX` stands for a byte, so a newline is `~0A`. It cannot contain a NUL byte (`~00`). Without it standard input is empty.
- `environment`: strings of the form `"KEY=VALUE"` (the form is not checked), passed as they are. See section 4.3.

**Returns:** `{exit_code, stdout, stderr}`. Both outputs are binary strings: a tab, a newline, `~` and every other byte outside printable ASCII appear as `~XX`.

**Examples** (`test_io` copies its input to both outputs, `test_args` prints its arguments, `test_with_sleep` prints three lines):
```moo
exec({"test_io"}, "Hello, world!")               // => {0, "Hello, world!", "Hello, world!"}
exec({"test_args", "one", "two", "three"}, "")   // => {0, "one two three", ""}
exec({"test_with_sleep"}, "")                    // => {0, "1~0A2~0A3~0A", ""}
```

**Errors:** see section 3.1.

---

## 2. Security and Path Restrictions

### 2.1 Executables Directory

The program's path is taken below the server's executables directory: `executables/` in the working directory (`EXEC_SUBDIR` in `options.h`), or the one named by the command-line option `--exec-dir` (`-x`). `PATH` is not searched, so `exec({"ls"})` works only when `executables/ls` exists. The program runs in the server's working directory.

```moo
exec({"test_io"})             // runs executables/test_io
exec({"subdir/mycommand"})    // runs executables/subdir/mycommand
```

### 2.2 Path Restrictions

`bf_exec` refuses these paths with `E_INVARG "Invalid path"`:

- the empty string;
- a path that starts with `/`;
- a path that starts with `..`, including a name such as `"..x"`;
- a path that contains `/.` or `./` anywhere, which also excludes `"dir/.hidden"` and `"name./x"`.

```moo
exec({"/bin/ls"})             // E_INVARG: starts with "/"
exec({"./mycommand"})         // E_INVARG: contains "./"
exec({"../mycommand"})        // E_INVARG: starts with ".."
exec({"foo/../../bar"})       // E_INVARG: contains "/."
```

Nothing else is checked. A backslash or a drive letter is part of an ordinary name, `".hidden"` is accepted, and symbolic links are followed.

### 2.3 Permission Requirements

`exec()` requires a wizard programmer and raises `E_PERM` for anyone else. The check comes after the checks of the arguments and before the file is looked up.

---

## 3. Error Handling

### 3.1 MOO Errors

The checks are made in this order:

| Error | Condition |
|-------|-----------|
| E_ARGS | Fewer than 1 or more than 3 arguments |
| E_TYPE | `command` is not a list, `input` is not a string, or `environment` is not a list |
| E_INVARG | An element of `command` is not a string, or `command` is empty |
| E_INVARG `"Invalid path"` | The path is refused (section 2.2); the value is 0 |
| E_INVARG | An element of `environment` is not a string |
| E_INVARG | `input` has an invalid `~XX` escape or contains `~00` |
| E_PERM | The programmer is not a wizard |
| E_INVARG `"Does not exist"` | There is no such file; the value is 0 |
| E_INVARG `"Is not a file"` | The path names something other than a regular file, such as a directory; the value is 0 |
| E_QUOTA | 256 processes are already held (section 5) |
| E_EXEC | The pipes or the process could not be created, or `input` could not be written (section 4.2) |

### 3.2 Exit Codes

The first element of the result is the program's exit status, 0 to 255 (`WEXITSTATUS`).

- A program killed by a signal also gives 0: the signal is not reported.
- A file that exists but cannot be executed is not a MOO error. The child process reports it, and the result is `{255, "", "execve: Permission denied~0A"}`, or `"execve: Exec format error~0A"` for a script without a `#!` line.

---

## 4. Common Patterns

### 4.1 Capture Output

```moo
{code, out, err} = exec({"command", "arg1", "arg2"});
if (code == 0)
    process_output(out);
else
    log_error(err);
endif
```

`decode_binary(out)` separates the text from the other bytes.

### 4.2 Sending Input

```moo
{code, output, errors} = exec({"process_input"}, "first line~0Asecond line~0A");
```

The server writes the whole input to the program's pipe before it goes on, and never waits for the program to read. Input that does not fit in the pipe (65536 bytes on Linux) raises `E_EXEC`. The program has been started by then and is left running with the part that was written. Pass large input in a file instead.

### 4.3 Environment Variables

```moo
env = {"DEBUG=1", "LANG=en_US.UTF-8"};
{code, out, err} = exec({"myprogram"}, "", env);
```

The program does not inherit the server's environment. It gets `PATH=/bin:/usr/bin` followed by the strings in `environment`. A `PATH` among those is a second entry after the first: C's `getenv()` finds the first, while `sh` and `bash` use the last.

### 4.4 Error Checking

```moo
{code, out, err} = exec({"command"});
if (code != 0)
    raise(E_INVARG, tostr("Command failed: ", err));
endif
return out;
```

### 4.5 Async Execution with Fork

```moo
fork task_id (0)
    {code, out, err} = exec({"long_running_command"});
    process_results(code, out, err);
endfork
// This task continues at once; the forked task waits for the program.
```

---

## 5. Resource Limits

At most `EXEC_MAX_PROCESSES` (256, `options.h`) processes can be held at once; one more raises `E_QUOTA`. It is a compile-time constant with no `$server_options` property. The process of a killed task keeps its place until some program that `exec()` started exits. `exec()` does not check `queued_task_limit`.

There is no limit on the size of the output or on the running time.

---

## 6. Task Suspension Behavior

- The task is always suspended; `set_thread_mode()` has no effect on `exec()`. Other tasks run meanwhile, and several tasks can wait for programs at once.
- The task resumes once the program itself has exited. The server then takes the output that has arrived. It does not wait for processes the program left behind, and their later output is lost.
- `kill_task()` kills the waiting task, not the program, which keeps running until it exits by itself. No builtin sends a signal to the program.
- `resume()` raises `E_INVARG`.
- `queued_tasks()` lists the task with the program's path, such as `"executables/sleep"`, in place of its start time.
- A checkpoint saves the task as interrupted: after a restart from it, the call raises `E_INTRPT`.

```moo
player:tell("Starting command...");
{code, out, err} = exec({"sleep", "5"});
player:tell("Command finished!");  // 5 seconds later
```

---

## 7. Implementation Notes

- `bf_exec()` checks the arguments and the file; `exec_waiter_suspender()` starts the process with `fork()` and `execve()` and writes the input; `exec_complete()` records the exit status when `SIGCHLD` arrives; `deal_with_child_exit()` resumes the task.
- Every process that starts is written to the server log as `EXEC: <path> (<pid>)` followed by each environment string in brackets. Do not pass secrets in `environment`.
- The program starts with `SIGPIPE` and `SIGFPE` ignored and `SIGCHLD` blocked, as the server has them at the `fork()`. A program that writes to a closed pipe therefore gets an error instead of being killed: `yes | head -c 100` in a shell script leaves `"yes: standard output: Broken pipe~0A"` in `stderr`.
