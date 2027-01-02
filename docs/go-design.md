# Barn implementation map

This document maps Barn's Go packages so that a reader can find the code for a
subject, and says what Barn does differently from ToastStunt on purpose. How MOO
behaves is described in the [specification](../spec/README.md), from ToastStunt.

## Package ownership

### Language

| Package | Owns | Does not own |
|---|---|---|
| `parser` | lexing, parsing, syntax errors, and formatting a program back to source | execution |
| `ir` | semantic program nodes, their validation, and source positions | tokens and VM state |
| `preposition` | the preposition table: aliases, canonical spellings, and database codes | command dispatch |
| `internal/moonames` | names shared by the parser, compiler, and values, such as built-in variables | name lookup |
| `compiler` | parsing and lowering as one operation, compile errors, the program cache, and converting saved frames to and from Toast's form | running instructions |
| `sourcekey` | the content identity of one verb body, used as the cache key | compilation |
| `bytecode` | opcodes, programs, verification, tick charges, and disassembly | lowering and scheduling |
| `internal/slotop` | descriptions of how code uses a property value, used as validation hints | results of instructions |
| `types` | MOO values and the operations on them, and activation frames | object storage |
| `internal/floattext` | the spelling of a float, for values and for printed code | parsing |

### World and files

| Package | Owns | Does not own |
|---|---|---|
| `db/store` | the MVCC object store: versioned objects, properties, verbs, inheritance, anonymous objects, task rows, transactions, and commit validation | the database file format |
| `internal/publication` | the timestamps given to completed commits | commit validation |
| `db/format` | reading and writing database files, checkpoint publication and recovery, and startup repair | changes to a running world |
| `db/commitlog` | the optional log of changes made since the last checkpoint, and recovery from it | checkpoints |

### Execution

| Package | Owns | Does not own |
|---|---|---|
| `vm` | frames, the operand stack, instruction execution, property access, verb calls, and finding anonymous objects and WAIFs to finalize | sockets and scheduling |
| `task` | task state, suspension, the `Context` passed to the VM and builtins, and the saved form of a task | the saved VM and choosing what runs |
| `engine` | task creation and the task catalog, the scheduler, transactions and retry, checkpoint capture, and garbage-collection coordination | reading and writing connections |
| `engine/internal/finalization` | the engine's state for values waiting to be finalized | the visible order of `:recycle` calls |
| `internal/admission` | how many tasks run at once, and sharing that between principals | VM state |
| `internal/commitgate` | shared and exclusive ownership of the commit gate | what a commit contains |
| `internal/replay` | the saved form of the values and builtin results of a captured command, so that it can be run again offline | retrying a live task |
| `builtins` | the builtin functions and their registry, argument checks, and the interface to the host | MOO syntax |
| `internal/argon2` | the Argon2id hash | password policy |
| `internal/wasmbuiltins` | builtins loaded from WebAssembly components | native builtins |
| `coverage` | verb line coverage, `coverage_start()` and `coverage_stop()` | Go test coverage |

### Server and tools

| Package | Owns | Does not own |
|---|---|---|
| `command` | parsing player commands, intrinsic commands, and matching objects and verbs | bytecode execution |
| `server` | listeners, TCP, TLS, and WebSocket connections, login, input, and output | language behavior |
| `internal/listener` | the description of a listener shared by configuration and `server` | sockets |
| `config` | server options: types, parsing, defaults, and validation | the process |
| `profile` | conformance profiles and their manifests | scheduling |
| `cmd/barn`, `internal/app`, `internal/cli` | commands and flags, startup, and shutdown | MOO behavior |
| `internal/dbtool` | the offline database commands | a second reader or evaluator |
| `internal/baremetal` | starting Barn on a virtual machine with no operating system | the server |
| `internal/buildinfo` | the version and revision every tool prints | releases |
| `logging`, `metrics`, `trace` | log setup, counters, Prometheus metrics, and execution tracing | MOO behavior |
| `internal/mooprof`, `internal/flightrecorder` | profiles of MOO verbs; the recent Go execution trace | log records |
| `internal/parallel` | splitting a loop across processors | task scheduling |
| other `cmd/` packages | tools built on the packages above | a second implementation |

`internal/changecheck`, `internal/fuzzcrash`, `internal/fuzzseed`,
`internal/isolationprobe`, and `internal/leakcheck` support tests and special
test builds.

## Tasks and concurrency

`task.State` holds a task's identity, limits, permissions, wake state, and
task-local value. `engine.Task` contains that state and the saved VM.
[Execution ownership](execution-ownership.md) gives the lock order and
lifetimes.

`engine/scheduler.go` keeps waiting tasks in one heap ordered by the time they
become ready, with ties in the order they were queued. It gives ready tasks to a
pool of `GOMAXPROCS` workers, so several tasks can run at once.
`internal/admission` limits how many do and shares the time between principals.

Each slice of a task runs in a `db/store` transaction at one snapshot timestamp.
The commit checks what the slice read. If something it read has changed, the
attempt is discarded and `engine` runs the slice again. An effect that cannot be
undone is held until the commit, or the task takes the exclusive commit gate
before performing it.

A forked task gets its ID, and the `fork` variable is set, before the parent
continues. The child always goes through the queue, including for a delay of 0.
A suspended task is not a blocked goroutine: its VM is stored in `engine.Task`.
Queued, suspended, and interrupted tasks are written to every checkpoint
([Saved tasks](#saved-tasks), [Database files](#database-files)).

Goroutines serve connections, input, the scheduler's workers, and some host
operations. When a host operation finishes, it updates the task's state and wakes
the scheduler.

### Differences from ToastStunt

[tasks.md](../spec/tasks.md) describes ToastStunt. Barn differs on purpose in
these places:

- **Task IDs** come from a counter that starts above the highest loaded ID,
  wraps to 1 after 2147483647 and skips IDs still in use
  (`engine/runtime.go` `newTaskID`), not from a PRNG.
- **Concurrent slices.** Barn runs several task slices at once, each in an MVCC
  transaction; a commit that read stale data is retried. It keeps Toast's order
  only among tasks that share an order (`task/order.go`,
  `engine/task_order.go`): what one slice forks or resumes, tasks taking turns
  with equal suspensions, and what one player's commands leave behind. Other
  tasks may run side by side where Toast would run them one after another.
- **`queued_tasks()`** also lists forked or resumed tasks that are running in
  another slice at that moment, never the caller. In Toast only the caller can
  be running.
- **`yin()`** yields for 0 seconds, even when the thresholds are not reached, in a
  task that was not forked, whose current slice started after a suspension and
  has run at least 10000 ticks, and that is not holding back a task it has made
  ready (`builtins/tasks.go` `builtinYin`). The yield commits the slice.

## Compiling and running

Barn compiles to its own bytecode. The opcodes, operands, and stack layout of
[vm.md](../spec/vm.md) sections 1 to 3 are not used, so `disassemble()` prints
Barn's instructions.

### Compilation

| Stage | Package or file | Result |
|---|---|---|
| Parse | `parser` | semantic nodes of `ir` |
| Lower | `compiler/lower*.go` | bytecode, constants, locals, and line table |
| Cache | `compiler/cache.go` | one `*bytecode.Program` for each source text |
| Execute | `vm` | a `types.Result` returned to `engine` |

`(*compiler.Compiler).CompileMOO()` runs these stages for a list of source lines.
`CompileMOOWithKey()` is the same for a caller that already has the source's
content key. Programs in the cache are shared; callers must not change them.

`bytecode/program.go` defines `bytecode.Program` and explains each field.
`bytecode/opcodes.go` holds the opcode numbers, names, and tick charges.

- Integers from -10 through 143 have their own opcodes.
- A constant is addressed with one byte, or two from index 256. A program with
  more than 65,536 constants or 65,535 local variables is refused; Toast has no
  such limits.
- A builtin ID above 255 is called through a wide form of the call instruction.
- New code uses jump, loop, fork, and handler instructions with four-byte
  offsets. The VM also runs the older narrow forms.

`bytecode.InstructionTicks()` charges each instruction what the Toast opcodes it
stands for would charge. For example, a call with arguments also pays for
`MAKE_SINGLETON_LIST`. An `OP_TICKS` prefix adds a charge where no single
instruction matches.

`bytecode.StackHeights()` computes the operand-stack height at every reachable
instruction and rejects malformed code, including a loop that charges no tick.
It is used when a saved task is restored. The VM does not check the code it runs.

### Execution

`vm/vm.go` defines the `VM` and `StackFrame` types. All frames of a VM share one
operand stack. Exception handlers and pending `finally` reasons are kept in
the frame, not on the operand stack.

The VM stops with one of the `types.ControlFlow` values of `types/result.go`, for
example `FlowReturn`, `FlowException`, `FlowSuspend`, or `FlowFork`. For a fork,
`engine` creates the child task, gives the VM its ID, and continues the parent.

Property and verb operations read the world at the task's snapshot timestamp and
stage writes in its `db/store` transaction. When the commit finds a stale read,
`engine` runs the slice again.

### Saved tasks

A suspended task keeps its `*vm.VM` in `engine.Task`. For a checkpoint,
`VM.PersistenceVMSnapshot()` captures it and `vm.ExportNativeSnapshot()` converts
each frame to the Toast activation of [database.md](../spec/database.md)
section 6.4. The compiler computes Toast's code layout for the same source
(`compiler/native_layout*.go`) to find the pc, error pc, and operands Toast would
have. A `for` loop over a string is written as a loop over a list of its
characters. A task with a frame that cannot be converted is saved in Barn's own
form ([Database files](#database-files)).

`vm.RestoreVMSnapshot()` converts Toast activations back
(`compiler/native_import.go`) or compiles the saved source of a Barn frame again,
and then checks each position and stack height.

### Using the compiler

Callers compile MOO source through `(*compiler.Compiler).CompileMOO()` or
`CompileMOOWithKey()`, which return a shared `*bytecode.Program`. The program
holds ordinary Go slices; nothing in its type stops a caller from changing it, and
no caller may.

Property and verb instructions, and builtins through `task.Context`, read and
stage writes in the task's transaction.

## Database files

`db/store` gives `db/format` a snapshot of the world to write. The format is
described in [database.md](../spec/database.md).

`db/format` is Barn's only reader and writer of this format. It reads versions 4,
5, and 17 and writes version 17. Any other header is refused.

Deliberate differences in what Barn writes:

- **Verb source.** Barn writes each verb's stored source instead of unparsing it
  again, and spells float literals exactly, so no literal is rounded. The body of
  a queued fork is unparsed as Toast does it, again with exact floats.
- **Lines that start with a dot.** Source kept as it was written can contain such
  a line, for example in `eval()` code. Barn writes it with one leading space,
  and ends a program only at a line that is exactly `.`
  (`server/dot_source_line_checkpoint_restart.yaml`).
- **Tasks with no Toast form.** Barn converts each frame of a suspended task to
  the activation of [database.md](../spec/database.md) section 6.4
  (`compiler/native_export.go`) and back
  (`compiler/native_import.go`). If any frame cannot be converted, the whole task
  is saved in Barn's own form and a warning says that Toast cannot load the
  checkpoint. In that form the pc line is `<ip> 0 <ip>`, and the temporary value
  is a list that begins with `__barn_vm_frame_v2` or, when the frame also saves a
  caller value, `__barn_vm_frame_v3`. The list names the program's origin and its
  SHA-256 fingerprint. On load Barn compiles the saved source again. If the
  result does not have that fingerprint, Barn logs an error, drops the task, and
  continues to start. `barn offline-checkpoint --toast-loadable` writes a file
  without such tasks.

`db/format` carries string bytes unchanged in both directions.

**Checkpoint files.** For a database `<path>`, Barn writes `<path>.tmp`, syncs
it, and renames it to `<path>.new`. A panic dump uses `<path>.tmp.PANIC` and
`<path>.new.PANIC`. Barn never replaces `<path>` itself. An ordinary checkpoint
pauses tasks while it captures the world at one store timestamp, and writes the
file while they run. Shutdown and panic dumps keep tasks paused until the file
is published. See [Checkpoint recovery](checkpoint-recovery.md).

## Keeping this document true

Change it when code moves. A change to Barn never requires a change to the
specification.
