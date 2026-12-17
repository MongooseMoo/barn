# Current Barn implementation map

## Status

This document is non-normative. It maps the current Go packages and important
ownership boundaries so readers can find the implementation. Observable MOO
behavior is defined by freshly verified Toast behavior, durable conformance
tests, and the normative language sections in this directory, in that order.
Historical sketches and illustrative Go snippets are not design authority.

## Package ownership

| Package | Owns | Does not own |
|---|---|---|
| `parser` | MOO source parsing and syntax diagnostics | bytecode execution |
| `ir` | semantic program nodes, validation, and source positions | parser tokens or VM state |
| `preposition` | ordered MOO preposition aliases, canonical spellings, and wire codes | command dispatch or program IR |
| `compiler` | the complete parse/lower/source-attach pipeline, diagnostics, the program cache, and conversion of frames to and from Toast's form | bytecode instruction execution |
| `sourcekey` | the content identity of one verb body, used as the compile-cache key | compilation |
| `bytecode` | opcode definitions, programs, verification, tick charges, and disassembly | lowering or task scheduling |
| `types` | tagged MOO runtime values and value operations | object persistence |
| `db/store` | the MVCC object store: versioned objects, properties, verbs, inheritance, topology, anonymous objects, task rows, transactions, and commit validation | text database syntax |
| `db/format` | v4/v5/v17 text parsing, v17 checkpoint output, publication and recovery, startup repair, and the WAIF identity sidecar | live object mutation policy |
| `vm` | frames, stacks, opcode execution, property access, verb dispatch, anonymous-object GC, and explicit outcomes | socket lifecycle |
| `task` | task state, lifecycle and suspension, the per-task `Context` passed through the VM and builtins, and persistence snapshots | the saved interpreter or runnable-task selection |
| `engine` | task creation and catalog, the scheduler and its workers, transactions and retry, suspension handoff, checkpoint capture, and GC coordination | transport reads and writes |
| `internal/admission`, `internal/commitgate` | execution occupancy and fairness between principals; shared and exclusive commit ownership | VM state |
| `builtins` | builtin descriptors and the immutable registry, argument validation, store operations through the task's transaction, limits, and host-operation seams | parser syntax |
| `command` | player-input tokenization, intrinsic commands, object matching, and command-verb lookup | bytecode execution |
| `server`, `internal/listener` | listeners, connections, login, command ingress, and output | language semantics |
| `config` | runtime option types, parsing, defaults, and validation | CLI process lifecycle |
| `profile` | conformance profile manifests and profile-registry validation | runtime scheduling |
| `logging`, `metrics`, `trace` | structured-log setup, expvar counters, Prometheus metrics, and optional execution tracing | MOO semantics |
| `cmd/barn`, `internal/app`, `internal/cli` | subcommands and flags, composition, startup, and shutdown | reusable domain ownership |
| `internal/dbtool` | the offline inspection and rewrite commands | a second reader or evaluator |
| `cmd/*` | operational and diagnostic executables built on the owned packages | alternate domain implementations |

## Task and concurrency boundary

A MOO task is explicit in-memory data. `task.State` (`task/task.go`) holds its
limits, identity, permissions, stack metadata, wake state and task-local value;
`engine.Task` (`engine/task.go`) embeds that state and holds the saved VM.
[Execution ownership](../docs/execution-ownership.md) gives the lock order and
lifetimes.

`engine/scheduler.go` keeps waiting tasks in one ready-time heap with
enqueue-sequence ties and dispatches ready tasks to a pool of `GOMAXPROCS`
workers, so several slices can run at once. `internal/admission` bounds how many
run and shares service between principals. Each slice runs in a `db/store`
transaction at a snapshot timestamp. A commit validates what the slice read; a
stale read discards the attempt and `engine` runs the slice again. Effects that
cannot be replayed are held until the commit, or take the exclusive commit gate
before they happen.

Forking allocates the child ID and binds the optional fork variable before the
parent continues. The child is queued, including for delay zero. A suspended
task is not a blocked goroutine: its VM is saved in `engine.Task`, and it resumes
with background limits. Queued, suspended and interrupted tasks are written to
every checkpoint and restored at load ([vm.md](vm.md) section 4,
[database.md](database.md) section 6).

Goroutines serve connections, input, the scheduler's workers and selected host
builtins. Host completions update explicit task state and wake the scheduler.

## Compilation and VM boundary

`compiler` is the single owner of complete MOO source compilation: parse through
`parser`, lower the semantic `ir` nodes to bytecode, preserve diagnostics and
source, and cache `*bytecode.Program` values. Production callers use
`(*compiler.Compiler).CompileMOO()` or `CompileMOOWithKey()` rather than
reconstructing a subset of that pipeline. `bytecode.Program` contains mutable Go
slices and fields; callers treat cached programs as shared executables, but the
type does not enforce immutability.

`vm` executes cached bytecode programs against explicit frames and returns
outcomes to `engine`. Property and verb opcodes, and store-backed builtins through
`task.Context`, read and stage writes in the task's store transaction. `vm` also
coordinates anonymous-object collection. The operand stack, frames, locals,
handlers and task-local state are saved in memory across a suspension, and in
Toast's frame form, or Barn's own when Toast has none, in a checkpoint.

## Database boundary

`db/format` owns the textual codec: it reads v4, v5 and v17 and writes v17.
`db/store` owns the in-memory world and produces snapshots consumed by the writer; it does not own text database
syntax. Toast source and live oracle behavior are the format authority.
`lambdamoo-db-py` is useful for structural inspection and differential round
trips, but does not decide behavior when it differs from freshly verified
Toast.

## Verification

The shared gate is `../../moo-conformance-tests`. Focused Go tests may prove local
mechanics, but they do not replace a named conformance row or a fresh Toast
oracle observation. Package paths in this document should be updated when code
moves; normative language documents should change only when the authority
evidence changes.
