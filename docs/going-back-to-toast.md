# Going back to Toast

How to take a database Barn has been running and start ToastStunt on it. Each
step says what has been checked and how; anything marked **not verified** has
not been run.

## Steps

1. **Take Barn's newest checkpoint.** A running Barn writes its checkpoint to
   the `--db` path plus `.new` (`db/format.BeginCheckpoint`); an emergency
   checkpoint goes to `.new.PANIC`. The input `--db` file is never rewritten. Stop Barn, or wait
   for a checkpoint to finish, and copy `<db>.new` to a working name, for
   example `back.db`.

   On shutdown (`server/server.go` `shutdownWithCheckpoint`) Barn calls
   `#0:shutdown_started`, closes listeners and connections, stops input, and
   then writes a final checkpoint to the same `<db>.new` (through
   `dbformat.BeginCheckpoint`, not renamed afterwards) when
   `--checkpoint-interval` is above 0 (default 3600) or the shutdown came from
   SIGINT or SIGTERM (`server/signals_unix.go`). With `--checkpoint-interval 0` and any other shutdown
   (`shutdown()` from MOO) it logs `final checkpoint skipped (checkpointing
   disabled)` and writes nothing, so `<db>.new` is the last periodic
   checkpoint. A failed final checkpoint logs ERROR `final checkpoint failed`
   and shutdown continues. Before taking the file, run
   `bin/barn_logs --level error` on the run's log: it exits 1 when the run
   logged any error, and `final checkpoint failed` among them means `<db>.new`
   is not the final state. After a shutdown that did not come from a signal,
   the final checkpoint also logs `checkpoint complete`; a signal shutdown
   writes it without the checkpoint hooks and logs no completion line, so
   there the absence of the ERROR is the check. Covered by
   `server/lifecycle_hook_test.go` `TestShutdownFinalCheckpointRunsHooksBeforeRuntimeStops`
   (source read; that test was not run for this doc).

2. **Write a copy Toast can load.**

   ```
   barn offline-checkpoint --db back.db --toast-loadable
   ```

   This loads `back.db`, restores its tasks into a runtime that never runs,
   and writes `back.db.new` the way a running server writes its checkpoint,
   except that every suspended or interrupted task Barn kept in its own frame
   form is left out. No MOO code runs and `back.db` is not changed. It prints
   one line per task it left out, then the counts, and exits 0:

   ```
   read: 0 queued, 20 suspended or interrupted tasks, 0 connections
   omitted task 42: #-1:, this #-1: frame 2 (#11:pp): result local 1 does not match its caller's indexed assignment
   wrote back.db.new: 0 queued, 19 suspended or interrupted tasks, 0 connections, 1 tasks omitted for Toast
   ```

   Each line names the task id, the verb (`#object:name`, `#-1:` for an eval
   or a fork from one), `this`, and the reason Barn gives. Without
   `--toast-loadable` the same command keeps every task, and a file holding a
   Barn-form task is refused by Toast as a whole:

   ```
   *** READ_ACTIV: Bad PC for suspended task.
   *** READ_TASK_QUEUE: Bad suspended task vm, count = 7
   *** DB_LOAD: Cannot load database!
   ```

3. **Start Toast on the copy** with a build of the `mongoose` branch at
   `15a0779c634159ab3c7ab1f28cbe421b6e1a548e` or later
   (MongooseMoo/toaststunt#30). Older builds do not hold every task Barn
   writes: before #30, `b9feffe` included, Toast refuses the whole file when a
   task is suspended in a WAIF's `:_index` or `:_set_index`, and does not
   finish `create()` or `recycle()` of an anonymous object correctly after the
   load. Before #28, `1a5957f` included, it also overruns its stack when it
   loads a task suspended inside `recycle()`:

   ```
   moo back.db.new toast-out.db PORT
   ```

## What is left out, and why

A task is left out when Barn cannot write its frames in Toast's form
(`vm.ExportNativeSnapshot`, `compiler.ExportNativeFrame`). Toast reads every
saved frame as its own and stops the whole load at the first one it cannot
read. No task suspended by MOO source is known to be left out now: each of the 19
ways to suspend in `internal/dbtool/toast_loadable_test.go` is written in
Toast's form. The test makes its one left-out task by hand.

Two kinds were left out until Toast could load them (MongooseMoo/toaststunt#30):

- A task suspended inside a verb that `create()` or `recycle()` called on an
  anonymous object. Toast saves which object it is as -1000 less one more than
  the object's number in the file, and marks an object being recycled with the
  flag 1024. Barn writes both (`db/format/anonymous_state.go`).
- A task suspended in a WAIF's `:_index` or `:_set_index` verb (`w[i]`,
  `w[i] = v`).

A call whose variables Toast holds unbound depend on the path into its block
(a jump lands between an `OP_PUSH_CLEAR` and the call) was refused until
2026-12-06; it is now written in Toast's form with those variables bound, as
Toast holds them on the path that skipped the clear. On the other path they are
dead at the call (the next use is a store), so both paths continue the same.
The live Mongoose world's 2026-12-06T0050 dump held one such task; Toast
loads Barn's checkpoint of it.

Other refusals exist in `compiler/native_export.go` and `vm/persistence.go`
(operand stacks Barn no longer holds, a stack over Toast's `max_stack`, and
others) that no test has produced from MOO source.

A left-out task is gone on Toast: it does not resume, and whatever it would
have done after its suspension does not happen. The objects it created or was
recycling stay as they were at the checkpoint.

Queued (forked, not yet started) tasks are written as source and always kept.

## What was verified

Through the managed conformance harness, on the workstation's WSL Debian:

- `suspended_waif_index_checkpoint` and `suspended_anonymous_lifecycle_checkpoint`
  (`tests/mongoose-conformance/server/`) start four tasks each and restart.
  Every task finishes with the right result when Barn saves and Toast resumes,
  when Toast saves and Barn resumes, and when Toast does both, on the stock pin
  (`681328f6`) and on a `mongoose` build with #30. `1a5957f` fails both on
  Barn's files.

Earlier runs, recorded in `agent-notes/fix-toast-loadable-copy.md`, from when
Barn wrote more tasks in its own form:

- A Barn-written file holding 13 suspended tasks (6 in Toast's form, 7 in
  Barn's: path-dependent clear, `create`, `call_function("create")`,
  `recreate`, `recycle`, `call_function("recycle")`, WAIF `_set_index`):
  stock Toast (`03af4fa2`) and the Mongoose `0ff6fd7` build both refuse it;
  both load the converted copy in emergency mode with exactly the six
  Toast-form tasks, and the world walk Toast prints (every object's name,
  parents, location, contents, verbs, properties) is identical to Barn's on
  the same copy.
- Through the managed conformance harness, Barn writes the checkpoint,
  `scripts/toast-loadable-restart.sh` converts it, and stock Toast resumes:
  a task suspended in a verb call resumes with the right result while a task
  in `create()`'s `initialize` is left out; without the conversion Toast does
  not boot. All 14 of Barn's own checkpoint restart tests
  (`tests/mongoose-conformance/server/*checkpoint*.yaml`) pass through the
  conversion, so it keeps every task those tests leave for Toast.

- Each fuzz cycle, the generated cross-engine lane
  (`scripts/fuzz_cross_engine.py`, job ToastCrossEngineCheckpoint) converts
  every Barn-written checkpoint of a generated program that stock Toast does
  not boot on and requires Toast to boot on the copy; its report counts the
  omitted tasks by reason under `## converted copies`. A local run on the
  programs that found this (a task suspended in `recreate()`'s initialize and
  one in `call_function("create", ...)`'s): Toast booted on both copies, one
  task omitted for each.

- The nightly `ToastReadsBarnDatabase` job also converts a fixed Barn-written
  fixture. This exercises path-dependent variable clearing, WAIF index reads
  and assignments, and suspended `create`, `recreate`, and `recycle` callbacks,
  directly and through `call_function`, for numbered and
  anonymous objects. It checks each omitted task and reason against the fixture test, compares the source world's records with
  the converted world loaded by Toast, and checks that Toast loads the
  remaining task count.

**Not verified:** the lane on a GitHub runner; resuming the converted copy on the `0ff6fd7` build (only
loading it was run there); the command on the Mongoose dump; how many tasks of
the live game are in Barn's frame form at a given checkpoint.

## Other differences that matter when going back

- Verbs calling builtins Barn has and Toast lacks load in Toast as
  `call_function("name", ...)` and fail when they run. `barn toast-check`
  names them (issue #977; the AST builtins exist in `0ff6fd7`, not in older
  Mongoose builds).
- Barn writes indefinitely suspended tasks with Toast's `INTNUM_MAX`
  timestamp. Barn can still read older checkpoints that used 2^62 for
  the same state. The offline conversion rewrites that older timestamp.
- `ancestors()` of an object with several parents comes out in a different
  order on Barn (breadth first) than on Toast (depth first). Code that
  depends on that order behaves differently after the switch. No issue filed;
  seen by the #976 machine.
- Barn strings are Unicode; Toast's are bytes. `length()` of a non-ASCII
  string differs. By design.
