# Diagnose real-workload failures before optimizing

Use the existing collectors together: structured exception frames explain which
operation failed, MOO profiles identify expensive verbs, Go profiles identify
implementation work, and scheduling diagnostics explain waits. Preserve failed
runs. A faster cohort with unsettled commands is invalid performance evidence.

## Establish the error and fixture

Record source revision, binary hash, MOO and sound-catalog hashes, selected
players, repair settings, command mix, worker count, GC settings and deadlines.
Use a real sound catalog through `BARN_MONGOOSE_SOUND_DB`; an empty catalog makes
`say` exercise the error handler instead of sound playback.

Read the saved exception frames before assuming a permission mismatch. The
workload harness retains the raised error's stack after the live task stack has
unwound: verb location, receiver, player, effective programmer and line. Timeout
frames are captured before cancellation, with task state, execution lease and
family blockers. These summaries omit source, arguments and runtime values.
Resolve the indicated code from the same immutable dump using `moodb code`.

`E_PERM` and `E_NACC` are different contracts. For example, movement rejected by
a missing/falsy destination `accept` hook can raise `E_NACC` for a non-wizard.
Determine the actual hook and effective programmer before changing property or
builtin checks. Confirm uncertain behavior through managed WSL Toast conformance
with capability admission; see [mongoose-conformance.md](mongoose-conformance.md).

## TCP player-command harness

Use `scripts/bench_players.py` when measuring decoded input to first socket output.
It logs in real roster players and runs the native look/say/inventory/who/home
mix against a disposable world. Supply the real sound catalog; its source and
copy hashes are saved with the checkpoint hashes in `run.json`.

```powershell
$env:BARN_RUNTIME_DIAGNOSTICS = '1'
uv run --project C:\Users\Q\src\lambdamoo-db-py python scripts/bench_players.py --engine barn --players 1,4,16 --db C:\fixtures\mongoose.db --sound C:\fixtures\sound.sqlite --barn-exe C:\build\barn.exe --out C:\new-evidence --keep-db
```

For a paired 1- and 16-player comparison, use the same command with
`--engine both --players 1,16` and a fresh output directory. Toast and Barn run
sequentially on separate copies using the same completion probe. Each engine
retains its own report and executable identity. The paired `comparison.json`
checks source checkpoint and sound-catalog hashes, mix, levels and roster. It
marks terminal validity false if either engine has an incomplete cohort.
`valid` describes terminal acknowledgement validity. A handled exception or
killed task can receive the same acknowledgement as a normal return. For a
committed-goodput comparison, build the observer in WSL using Clang with its
BPF target and the libbpf development headers and library:

```sh
clang -target bpf -O2 -g -I/usr/include/x86_64-linux-gnu -c scripts/toast_outcomes.bpf.c -o /tmp/toast-outcomes.bpf.o
cc -O2 scripts/toast_outcomes.c -lbpf -o /tmp/toast-outcomes
```

Add `--toast-outcome-observer /tmp/toast-outcomes` to the paired command. The
observer attaches to the disposable Toast child by PID and checks the pinned
x86-64 executable hash before reading its task IDs and interpreter outcomes.
The harness enables Barn's structured task diagnostics for this comparison.
The paired command exits nonzero if either terminal or committed-goodput
validation fails. Each cohort lists successful, aborted and unknown outcomes
separately. Committed p50/p99 use the TCP completion latency of successful
commands. A lost outcome or an observed suspension without a subsequent
terminal outcome invalidates the comparison.
The default Windows driver runs Toast in WSL and Barn on Windows. To compare
both on Linux, build both executables there. Use an in-tree Toast build from
the desired MongooseMoo/ToastStunt mongoose checkout. Run in an isolated
network namespace with just the loopback device up. For example, from Barn
in Debian with permission to create a network namespace, use

```sh
unshare --net bash -c 'set -euo pipefail; ip link set lo up; exec "$@"' isolated \
  python3 scripts/bench_players.py --engine both --players 1,16,32 \
  --db /tmp/fixtures/original.db --sound /tmp/fixtures/catalog.sqlite \
  --barn-exe /tmp/barn.test --toast-exe /tmp/toast-latest/build/moo \
  --no-outbound --in-memory-bootstrap --out /tmp/new-evidence
```

The local Toast driver refuses an interface other than loopback and uses
IPv4 localhost with outbound disabled. It sends the private account setup
on stdin and continues directly from emergency mode. Neither server needs
an intermediate dump. The report records the binary digest and the checkout
HEAD at launch. Build from a clean checkout before comparing revisions.
The native outcome observer is specific to its pinned build. For a different
Toast binary omit the observer and compare terminal acknowledgements only.

Barn-only runs with `BARN_RUNTIME_DIAGNOSTICS=1` also classify native outcomes.
For an independent measurement use `--engine barn --barn-native`. It enables
diagnostics and waits for both the TCP bracket and the physical command's
`finished` event before sending the next input. After login checks the warmup
and measurement windows send no out-of-band probes. Each player has one
outstanding command. All its root tasks must finish successfully for it to
count as committed. Killed tasks count as aborts and incomplete observations
invalidate the run. The samples retain the command ID and last root task ID.
This measures closed-loop throughput including log observation delay. Use
the ordinary paired mode for comparisons with Toast.

The diagnostic opt-in selects debug logging for Barn. Read the command
records in `logs/` with `barn_logs --runtime --command ID`. The harness's terminal
latencies include an out-of-band completion probe and its scheduling delay;
use the command's `first_output` stage for time to first response. Inspect native
tracebacks and broken connections before accepting any throughput comparison.
The harness creates private accounts offline using the documented Mongoose
Toast build; it does not need live player credentials.

The offline bootstrap loads and saves the whole checkpoint through Toast. It now
requires current `lambdamoo-db-py` in the Python environment and uses its reader
to compare saved task identities, deadlines and native VM function IDs before replacing the
input copy. A mismatch aborts preparation and retains the original copy, rejected
`.boot` output and `bootstrap-schedule.json`. Supplying an existing login avoids
this bootstrap. An old installed reader without `read_v17_header` is rejected.

Toast is not schedule preserving for far-future queued tasks: the Mongoose task
1787475465 changed from Unix seconds 109290153959993 to 416145977. A reduced
stock-Toast checkpoint/restart probe also ran a future fork immediately. Do not
use offline runs that changed timers as evidence for the original checkpoint's scheduling
or as a clean Barn/Toast comparison. Preserve both checkpoint hashes and task
headers when investigating this discrepancy.

## In-process command harness

The harness drives normal command dispatch and waits for terminal output
acknowledgement. Run Go tests from the repository root with `./engine`; a prebuilt
test executable must run from `engine/`. Its file sandbox switches to the repository
root. Use an isolated worktree: setup copies the catalog into `files/sqlite/`.
No source checkpoint is opened for writing.

The [Goodput series workflow](../.github/workflows/goodput-series.yml) uses
the completion harness at 1 and 16 players. Each completed run must report
`failed=0` and `unsettled_at_return=0` at both levels. A command counts toward
goodput only after terminal acknowledgement. The series takes the median
of five runs on the workflow's pinned checkpoint and sound catalog. The
[historical completion baseline](../experiments/2026-10-04-mongoose-completion-baseline.md)
records the measurements used after the harness switched to terminal acknowledgement.

To compare this checkout with another on the same inputs, run one command from
Linux or WSL with the pinned files available at the paths in the workflow.

```sh
python3 scripts/bench_goodput.py local --base ../barn-master
```

From Windows the cluster can run the same comparison in one isolated job.

```powershell
python scripts/bench_goodput.py cluster --node node2 --base ../barn-master
```

Both commands build the two harnesses, check the pinned hashes and reverse the
order each round. Omit `--base` to measure just this checkout. Use `--levels 16`
to start directly at 16 players, or keep the series order of 1 then 16 in the
same world. The default is five rounds. Use `--runs 1` for a single observation.
These comparisons do not wait for the series runner's idle threshold.
Use `--diagnose` for a separate run with task timelines, stale reads and
scheduler turns in the private logs. Look for `deferred sweep queue at end`
and `deferred sweep blocked` to see pending work and tasks that were still
running when recent sweep attempts timed out. Those probes change the cost
of a run.

The private output directory contains one log per sample and `results.json`
with source revisions, binary hashes, rates, latency through p99.9, event
delivery counts and total deferred GC sweep service in milliseconds for each
measured window. A `-dirty` suffix flags staged, unstaged or untracked changes.
Use clean checkouts for comparisons you want to reproduce from Git.
Newer harnesses also report the count and total time reaching each sweep
barrier and stopped there, including retained history scans that precede
the service timer. These totals count pauses filed during the window,
including attempts that gave up before stopping all tasks. On failed
commands, the harness counts quota errors, timeouts, unsettled commands
and other failures before limiting the number of private traces.
Overdue counts delivery forks due but still waiting for their first turn when
the window ended. A failed sample invalidates the comparison and the command
returns nonzero after recording the remaining samples. Keep the logs private.

The runner has a cluster server to itself, so merge work does not hold a run
back. Before each sample it waits up to 30 minutes for the load left by the
build or the sample before to fall below the limit, and the run fails if it
does not. A point requires all five samples to complete.

The series has no fixed commands-per-second pass floor. Its post-merge alarm
tracks 16-player goodput, 16-player p99 latency and one-player p50 latency.
It looks for a change of at least 10% in the worse direction and a one-sided
rank-test probability below 0.01, comparing 3–10 recent points against 8–20
prior points. These are alarm thresholds. An incomplete run fails the harness
regardless of the throughput recorded so far.

When reproducing the historical Windows completion gate from #396, use the
[archived checkpoint and sound catalog](../experiments/2026-12-10-mongoose-completion-gate.md),
the five-command mix, two seconds of warm-up and eight seconds of submission.
Require three complete runs at each level and use their medians. The reference
floors are **48 acknowledged commands/s at one player** and **51 at 16
players**, the lowest complete observations in the three post-fix reference
runs. Every window must have zero failed commands, zero unsettled commands and
zero uncaught command errors. Divide acknowledged commands by elapsed time
through drain. The earlier first-suspension rates do not apply to this
gate. The rolling production series uses its independently pinned inputs and
alarm criteria above.

The harness restores queued and suspended tasks after preparing its host and
boot caches, before starting dispatch, using the same runtime loaders as the
server. It reports restored/input counts. Native restore warnings remain in
the JSON log. Unsupported or invalid suspended continuations now fail startup
and the harness before dispatch, rather than accepting a partial world. The old
loader rejected all 49 suspended/interrupted tasks in the November 5 checkpoint
with empty bytecode frames. The native importer now translates saved positions,
locals and control state without replaying source effects; focused verification
restored all 49 and preserved all 1080 queued deadlines. Native builtin
continuations, pending native-finally reasons and incompatible byte-string
iteration remain explicit unsupported errors. Detailed diagnostics go to JSON without
duplicating every record on stderr, leaving cohort results readable.

For a diagnostic run, set these alongside the ordinary workload knobs:

```powershell
$env:BARN_MONGOOSE_BENCH = '1'
$env:BARN_MONGOOSE_DB = 'C:\absolute\checkpoint.db'
$env:BARN_MONGOOSE_SOUND_DB = 'C:\absolute\sound.sqlite'
$env:BARN_MONGOOSE_PLAYERS = '1,4,16'
$env:BARN_MONGOOSE_GOGC = '400'
$env:BARN_MONGOOSE_LOG_DIR = 'C:\new-evidence\logs'
$env:BARN_MONGOOSE_MOOPROFILE = 'C:\new-evidence\moo'
$env:BARN_RUNTIME_DIAGNOSTICS = '1'
go test ./engine -run '^TestMongooseRealWorkload$' -count=1 -v
```

Create the evidence directory first and use a new prefix for each run. The MOO
collector is the same as `/debug/pprof/moo`; it writes `moo-players1.pprof`,
`moo-players4.pprof`, etc. Each profile covers its measurement window and command
drain, excluding loading, startup and warmup. Profile output refuses to overwrite
an existing file. An invalid cohort still retains its profile and failures.

```powershell
go tool pprof -top -cum -sample_index=ticks C:\new-evidence\moo-players16.pprof
go tool pprof -top -cum -sample_index=wall C:\new-evidence\moo-players16.pprof
go tool pprof -tags C:\new-evidence\moo-players16.pprof
go tool pprof -top -tagfocus='moo.verb=home' C:\new-evidence\moo-players16.pprof
go tool pprof -top -tagfocus='moo.task=^123$' C:\new-evidence\moo-players16.pprof
```

For a separate Go CPU run, set `BARN_MONGOOSE_CPUPROFILE` to an output path.
Its interval excludes database loading but includes runtime startup, warmup,
measurement, drain, idle and teardown. Inspect flat and cumulative samples and
`moo.verb`/`moo.task` labels; root labels are not the currently executing nested
verb. `BARN_MONGOOSE_MEMPROFILE` writes an end-of-run heap snapshot and paired
profiles before and after each measured player level. Use `-inuse_space` on
the final profile for retained memory. For allocation churn in the 16-player
window, subtract the paired cumulative profiles:

```powershell
go tool pprof -top -cum -alloc_space -base C:\new-evidence\workload.heap-players16-before C:\new-evidence\workload.heap-players16-after
```

The endpoints follow Go collections outside the timed command window. The
profile is a process-wide sample, so it also includes background work during
the window. The harness reports deferred GC sweep service separately from
admission waits. That counter records execution of claimed sweeps and excludes
their rendezvous and root collection. Keep collection settings explicit and
don't present an instrumented run as an uninstrumented timing comparison.
Anchor numeric task IDs with `^` and `$` when filtering labels; a bare numeric
filter can be interpreted as a numeric range instead of an exact label value.

### Rank all CPU time and find shared patterns

The MOO profile bills everything since the last 1,024-tick checkpoint to the
line running there. To see which instruction the time went to, build the harness
with the `opprofile` tag. Each Go CPU sample then names the running MOO
instruction, so one recording covers verbs, lines, instructions, builtins and Go
functions. Ordinary builds do not contain this code.

One command builds the harness, runs it and writes the rankings. Run it from a
checkout on a Linux machine with Go, or as a Slurm job:

```sh
python3 scripts/rank_workload_time.py --db /data/world.db --sound-db /data/sound.sqlite --out /new-evidence
```

It runs the ordinary build once, the tagged build twice, and the tagged build
counting how often each instruction ran, one after another at 1 and 16 players. It prints each
run's goodput and failed commands, and stops without a ranking if a command
failed. The results are `ranking-players1.txt` and `ranking-players16.txt` in the
output folder, beside the recordings. The scratch copies go to `TMPDIR`.

The ranking describes the game as of the save, so use a fresh one. Each run's
wall clock starts at the save's time, because otherwise everything that came due
since the save would run at once. The tool takes that time from the save file's
modification time. A plain copy loses it, so copy with `cp -p` or pass the time
in Unix seconds with `--clock-start`. Both times are printed and head each ranking.

Each level is measured for 30 seconds. At 60 seconds the workload outruns a queue
limit and commands fail; `--measure` changes the time. The machine should have
nothing else to do, or CPUs reserved for the job.

To rank recordings again, or several together:

```sh
go run ./cmd/barn_hotspots --counts /new-evidence/count-players16.programs.jsonl /new-evidence/op1-players16 /new-evidence/op2-players16
```

`barn_hotspots` ranks the time and groups instruction sequences, statements,
expressions and loops of the same shape across verbs. Several prefixes are added
together. The cost of the tagging is listed under its own name. The files contain
verb source; keep them private. CPU time leaves out waiting: read the harness's
wait lines for that.

## Running server

[operator-http.md](operator-http.md) lists every debug route, expvar counter and
Prometheus series. Find the actual private debug listener in the run log, or in
`debug.addr` in the log directory. The existing
`scripts/capture-mongoose-debug.ps1` saves expvar, goroutine stacks, recent logs,
Go CPU flat/cumulative reports and labels, and MOO ticks/wall profiles and labels.
It defaults to `-Profile Both`; choose `Go` or `MOO` for a single collector. Go
and MOO are captured sequentially, so the two profiles cover different windows.

Enable `barn serve --flight-recorder` to retain a rolling Go execution trace.
On the debug listener, `GET /debug/flightrecorder` downloads the retained
window as a trace file. The route returns 404 when the recorder is off, which
is the default. Inspect a downloaded file with `go tool trace flight.trace`.

The defaults are `--flight-recorder-min-age=5s`,
`--flight-recorder-max-bytes=33554432`, and
`--flight-recorder-checkpoint-threshold=1s`. Go treats the byte flag as a
window size hint. A slow checkpoint or recovered Go task panic queues a
snapshot in `--log-dir`, with a shared 30-second cooldown. Barn keeps the
newest five automatic snapshots. An empty log directory disables automatic
files while keeping the debug download available.

### Offline replay of failed commands

Start the server with `barn serve --replay-capture --log-dir <private-directory>`
to capture eligible failed foreground command verbs. Capture is off by
default. Keep the log directory private and restrict its Windows ACL when
running on Windows. A bundle contains the command strings, whole object
images including properties and source, and captured ambient builtin
values. Treat it as database content. Barn keeps the newest 20 bundles
under the directory's `replay` subdirectory.

Run `barn replay <bundle>` using the same
commit and Go toolchain. The offline runtime loads only the bundle's
recorded numbered images, runs one ordinary VM slice with the recorded
tick budget, and compares its error code, traceback and ticks. A lookup
missing from the recorded images or a difference in the ambient call
sequence fails the replay. The bundle's database exception handler and
external effects do not run during replay.

The original traceback records the bundle path or an ineligibility reason.
The `barn.replay_capture` expvar reports capture and refusal counts. Capture
excludes resumed tasks, forked tasks and children, live writes, transaction
renewals, external effects and identity-bearing images. A read of an
ordinary numbered object can still make the full image ineligible when
one of its unrelated properties holds a WAIF or anonymous identity.

For a disposable real-workload diagnostic, set
`BARN_MONGOOSE_REPLAY_CAPTURE_DIR` to the private run directory before
invoking `TestMongooseRealWorkload`. Preserve its final replay counter
record, completion denominators, fixture hashes, and host-load receipts.
Compare capture-off and capture-on runs with identical inputs.

```powershell
./scripts/capture-mongoose-debug.ps1 -RunDir <run> -DebugUrl http://127.0.0.1:<port> -Seconds 10
go run ./cmd/barn_logs --dir <log-directory> --level warn
```

`barn_logs` exit 1 means errors were found, not that capture failed. Its original
structured tracebacks can include source lines; keep raw logs local and inspect
only relevant records before sharing. The metadata tracer documented in
[TRACING.md](TRACING.md) omits payloads and supports verb filters.

Read `slow task slice` ticks and `gate_held`, external completion-to-dispatch
`queue_wait` and `ready_to_vm`, conflict census, GC/finalization statistics, and
goroutine stacks before adding instrumentation. CPU profiles omit off-CPU waits.
The Go `/debug/pprof/profile` endpoint enables `moo.task` and `moo.verb` labels
for slices that begin during its capture. Slices already executing keep the
labels selected at their entry. Conflict census tracking also enables these
labels at slice entry, including during profiles started outside that endpoint.
MOO wall samples describe active execution intervals, not suspension/admission
latency or pure CPU time. A leased running timeout needs execution/lock evidence;
a queued or suspended timeout needs readiness/completion evidence.

`shared_commit_gate` records successful ordinary and task-row-only shared
acquisitions for runtime tasks and standalone hooks. Records carry the task,
hook and command identities available at that entry; standalone system hooks
can have task ID zero and no command ID. `commit_gate` records exclusive
acquisitions. Admitted work charges both waits to admission gate-wait accounting
rather than execution service; sweep hooks have no admission scope. Canceled
acquisitions are not included in these shared records.
Earlier captures omitted task-row-only shared waits from counters and admission
accounting; their absence is not proof that a yielded command did not wait.
For example, a restored Mongoose `say` traversed 174 slices and the Go trace
attributed about 321ms to task-row commit blocking while the old task records
showed only 5.5ms of exclusive acquisition. Keep trace-derived blocking separate
from active VM wall durations and sampled CPU.

On Windows with Go 1.27.1, do not enable mutex profiling for a capture. The Go
runtime's asynchronous preemption can deadlock during GC while mutex profiling
is enabled ([upstream issue](https://github.com/golang/go/issues/80982)). Use
Go 1.27.2 or newer for mutex collection, or execution traces and block profiles
on this toolchain. The real-world harness rejects enabled mutex profiling on
Windows Go 1.27.0/1. Preserve stalled captures;
their missing terminal results are failures, not latency samples. For an external
Delve attachment, use a persistent interactive terminal or an explicit command
file that captures stacks and detaches; an attachment with immediate EOF cannot
establish the requested stacks.

Before proposing a fix, report the exact failure frames and relevant profile
rows, identify the evidence still missing, and choose a deterministic regression
for the suspected cause. Keep native application errors, benchmark fixture faults,
engine faults and terminal-completion failures distinguishable.

## Runtime phases and retry costs

`/debug/vars` exposes `barn.runtime_phases` even with ordinary logging: a fixed
set of process-wide counters with count, total/max nanoseconds, MOO ticks and
disjoint duration buckets (upper bounds in `upper_ns`; the final bucket is
unbounded). Scrapes are approximate during concurrent updates. Compare snapshots
from the same process; totals include startup and all work since process start.
`barn.async_started`, `barn.async_completed` and `barn.async_completion_rejected`
count threaded operations and completions rejected by the suspension generation
or task state. They count executed workers, not failed transaction attempts.

For task-level evidence, start the process with `BARN_RUNTIME_DIAGNOSTICS=1` and
debug logging. The command harness enables debug logging when its log directory
is set. These opt-in records omit SQL text, parameters, result values, source and
arguments. Labels identify the root task receiver/verb, not its nested activation.
Detailed logging can be expensive; do not compare an instrumented candidate with
an uninstrumented control. Disable the environment setting for performance runs.

```powershell
go run ./cmd/barn_logs --dir C:\new-evidence\logs --runtime
go run ./cmd/barn_logs --dir C:\new-evidence\logs --runtime --task 7290
go run ./cmd/barn_logs --dir C:\new-evidence\logs --runtime --task 7290 --json
```

The summary streams the file into bounded buckets, ignores `--level` and `-n`,
retains malformed-record counts, and reports missing measurements explicitly.
`--json` in runtime mode emits a single JSON document. Errors anywhere in the
original log retain exit 1, including when a task filter excludes their records.
Histogram percentile columns are upper bounds, not exact quantiles. A capture
can start or end between a threaded operation's start and completion; mismatched
counts alone do not establish a lost worker.
The completion record is logged after publishing readiness and can appear after
a resume record from another goroutine. Log-line order is not a scheduling or
isolation witness; use the measured intervals and suspension generations.

| Phase | Interval |
| --- | --- |
| `slice` | Admitted invocation through cleanup; includes retries and waits. Ticks sum all VM attempts. |
| `vm_attempt` | One call to the VM, including nested calls, lock waits, inline external work and admission preemption. Ticks are instruction-budget charges, not CPU instructions. |
| `retry_waste` | The VM interval and ticks of an unpublished attempt actually discarded for retry. Subset of `vm_attempt`; excludes commit/restore overhead. |
| `input_admission` | Input waiting for admission, before a command task exists; task ID is zero. |
| `background_admission` | A selected continuation waiting for admission, including canceled requests. |
| `readmission` | A running VM lends its execution reservation and waits to reacquire it; this does not commit its transaction. |
| `commit_gate` | Acquisition of the exclusive commit gate for escalation or an irreversible boundary. |
| `shared_commit_gate` | A successful shared acquisition of the commit gate at commit, for a runtime task or standalone hook. |
| `sqlite_handle_wait` | Acquiring the per-handle operation slot for query/execute, including rejected closed handles. |
| `sqlite_work` | Query/execute and row conversion while owning the slot, excluding slot wait. Close and last-insert-ID are not included. |
| `async_work` | A committed threaded worker's operation, including its handle wait if any. |
| `resume_queue` | Accepted external completion becoming queued through scheduler selection and admission to its next slice. Covers threaded SQLite/sort/all_members/curl and exec. |
| `resume_to_vm` | Same readiness event through entry to the saved-VM launch path, once per resumed slice; adds lease/setup/checkpoint costs. |

With debug runtime diagnostics enabled, join `scheduler dispatch` to the
following `background_admission` by task ID and slice order. For a queued
fork, `due_ns` covers the later of enqueue and deadline until first selection
or deferral. Catalog-only resumptions start at their first ready scan.
Each later interval is attributed to the last observed deferral reason.
`admission_ns` means the task could not ask for a permit yet, because enough
requests were waiting already, or had asked and was waiting for one.
`held_ns` means a hard lane, readier or yield barrier. `capacity_ns` is zero
on a server: permits bound how many slices run, and a granted task always gets a
worker. These are sampled reasons between scans. `grant_ns` is the final
request's `background_admission` duration and must not be counted twice. An
immediate continuation that keeps its worker does not go through a fresh
dispatch.

Logs from older builds also carry `lane_ns`, for a busy room lane,
a `capacity_ns` that counts occupied workers and workers reserved for command
handoffs, and `scheduler grant returned` records for requests that got a permit
and no worker. None of the three can happen now.

These intervals overlap. Do not add them to obtain command latency, or describe
wall time as CPU time. Use Go CPU profiles for CPU work and execution traces for
off-CPU attribution. `retry_waste` measures VM work retried, not necessarily all
the cost caused by contention. Record `go test -trace=C:\new-evidence\go.trace`
to retain Go goroutine states with `moo.slice task=...` regions; use `go tool
trace -pprof=sync` or `-pprof=sched` rather than expanding a huge trace dump.

Timeout failures now include a locked snapshot of admission reservation,
physical execution, input fence, external readiness time and suspension
generation, plus aggregate admission stats. Other fields are sampled separately;
the whole timeout report is not one atomic global snapshot. A saved stack at
`sqlite_execute()` does not establish that SQL is still running. Pair readiness
with that task's threaded start/completion records and phase report.

The command harness no longer prints per-shape attempt/retry counts derived from
process-wide deltas: concurrent command windows counted the same other work
multiple times, and background work could contaminate even a one-player sample.
Use the cohort commit census or task-filtered records. `max` now means the true
maximum successful-command latency observed, including outside the percentile
reservoir; `p999` is printed separately. Failed/unsettled commands remain separate.

With diagnostics and debug logging enabled, `terminal task exception` records
identify the originating task before the database's error handler runs. They
contain its task ID, root receiver/verb, native error enum, `intrinsic_eval` and
`committed`. A false `committed` identifies a terminal commit failure rather than
an application exception whose writes published. Discarded retries, caught errors,
suspensions and canceled tasks do not produce terminal exception records.
Intrinsic eval exceptions do produce records, even though they bypass the
database handler. The handler currently runs as a separate Barn task; its
`task_id()` must not be used as the originating ID.

`reason` is typed metadata from the actual VM guard: `frame_depth`, `tick_budget`
or `seconds_budget`. `unknown` includes explicit `raise(E_MAXREC)`, unclassified
errors and old checkpoints without this metadata. Error messages cannot supply
a reason. Finally/suspension carries the pending error's reason; catching or
replacing that error does not transfer it to a new exception. This metadata is
not added to MOO-visible error tuples.

`barn_logs --runtime --task ID` and its JSON output include a fixed-vocabulary
terminal exception census, split by enum, reason, intrinsic eval and commit
outcome. Detailed records exclude messages, exception values, arguments and
source. A capture with no records cannot prove there were no exceptions: it may
predate this collector, start late or have diagnostics disabled. Correlate the
origin ID with task-filtered runtime records and profiles from the same process;
an actor's latest issue can belong to unrelated work.

## Player input and first response

With `BARN_RUNTIME_DIAGNOSTICS=1` and debug logging, physical transport inputs
receive a process-local `command_id` when decoding completes, before input-buffer
backpressure. `player command` records contain IDs, classification and elapsed
nanoseconds from that receipt. They exclude input lines and output payloads.
Initial banners and forced input do not create physical-input measurements.
The player field is the identity observed at receipt; queued login transitions
can change which player eventually executes that input.

The reader continues accepting input while its existing per-connection worker
executes events in order. At most 16 transport events are outstanding with a
5 MiB aggregate payload budget; one additional decoded input can wait at that
budget. A transport message already larger than the byte budget enters alone,
preserving existing framing policy. Forced input does not wait on this budget.
The shared dispatcher is never blocked waiting for a connection worker.

| Record stage | Meaning |
| --- | --- |
| `received` | One physical input has been decoded. |
| `dequeued` | Its connection worker begins processing; elapsed time includes shared queue, connection queue and input-buffer waits. |
| `classified` | Identifies a command, login, held input, out-of-band input or delivery to `read()`. |
| `task_started` | A root command task is registered, before execution. Its elapsed time also includes admission, parsing/lookup and compilation; it is not pure admission wait. |
| `first_committed_output` | The first published notification/direct response for the initiating connection reaches the output path. This is not a successful write. |
| `first_output` | The first attributed response successfully completes its transport write. `write_ns` records time in the output path, including output serialization when measured there. |
| `output_failed` | An attributed output attempt failed; no payload or error message is retained. |
| `pending` | No successful response write or completion after 100 ms. Includes admission state and up to 64 unfinished task summaries, plus an omitted count. Emitted once while still pending. |
| `input_finished` | The first input-processing invocation returned or the input was discarded; root tasks can remain suspended. |
| `task_finished` | A correlated root task/error handler reached terminal state. |
| `finished` | Input processing and its correlated tasks ended, with explicit committed/written output flags. |

Command IDs follow `do_command`, the selected command verb, intrinsic eval,
their suspensions/retries, and database error/timeout handlers. Runtime phase,
threaded-lifecycle and terminal-exception records from those tasks include the
same ID. Discarded attempts cannot satisfy first output. Buffered notifications
retain their identity until a successful flush, which can happen after `finished`.
Prefixes/suffixes, unrelated room output, and output to a replacement connection
cannot satisfy the response measurement. Forked background tasks have independent
contexts; output produced only by a fork is not attributed to its parent's input.
Login, held input and delivery to `read()` are classified separately and do not
imply command-response coverage. Programming input is also classified separately;
its direct compile/error replies carry the input identity.

```powershell
go run ./cmd/barn_logs --dir <logs> --runtime
go run ./cmd/barn_logs --dir <logs> --runtime --command <command_id> --json
```

The summary aggregates fixed stage buckets and preserves errors from the whole
log. It distinguishes other input from classified commands. A finished-without-
write count describes the state at completion; a buffered response can be written
later. Missing output, unfinished input and absent diagnostics are not zero
latency. A task filter excludes input records without a task ID; prefer a command
filter for the full path. Stage timestamps share one receipt origin and must not
be added together. They are wall durations, not CPU time.

The pending task/admission fields are independent context snapshots, not an atomic
snapshot or evidence that a listed task caused delay. Pair them with task-filtered
runtime records, gate evidence, conflict census and profiles. Decoded-input timing
excludes network/client delays and bytes waiting before the next transport read.
A successful server write establishes neither client rendering nor audible receipt.
Detailed collection adds work; do not use differently instrumented runs as a speed
comparison.

## Contention diagnostics in the binary

[Reducing wasted ticks](reducing-wasted-ticks.md) is the procedure that uses these.

### Who invalidated a command?

Capture a read-only snapshot on the local machine. Detailed attribution
uses the existing `CONFLICT_CENSUS = 1` setting. The work counters are
available with that setting off. For example, with the debug port in
`$port` and a running server, use PowerShell from the repository root.

```powershell
Invoke-WebRequest "http://127.0.0.1:$port/debug/conflict-census" -OutFile capture.json
go run ./cmd/barn_logs --contention capture.json --reader say -n 10
```

Omit `--reader` to see all readers. The limit applies separately to pairs
and paths. Use `--contention -` for stdin or `--json` for the full contention
report. The resident harness saves the same report for its measurement window
with `BARN_MONGOOSE_CONTENTION=path.json` and enables site tracking with
`BARN_MONGOOSE_STALE_READS=1`. Multiple levels append `.<players>.json`.

* Start with process-wide `Work`. Retry ticks are a subset of VM ticks.
  The remaining ticks include killed commands and background work. They
  do not measure committed player throughput. CPU utilization divides process
  CPU seconds by elapsed seconds times GOMAXPROCS on Linux and Windows.
  GC CPU estimates update at collections. Gate and admission waits overlap.
* `Contention.Sole`, `Shared` and `Unattributed` partition actual retries
  by one, several or no identified stale keys. A validation failure without
  a retry contributes nothing. Tracking started mid-transaction can leave a
  retry unattributed. Live reads of separate counters can straddle a retry.
  Resetting a store census leaves process-wide work counters alone.
* `Contention.SQLite` counts calls by the statements stepped. SQLite's
  `sqlite3_stmt_readonly` distinguishes read-only and write-capable
  statements. Mixed batches count once. Calls that step nothing are
  unclassified. Declined speculative probes do not count. Epoch advances
  include conservative cases such as transaction control. A change in
  `sqlite3_total_changes64` during a call is evidence of row activity,
  which may later roll back. Zero delta can include schema changes.
  External edges name the first read handle and the first publisher
  after that read for each observed database when retained. Barn uses
  file identity across aliases and attachments. Private memory and
  temporary databases each get their own identity. Transactions retain
  the first observation of each database across renewal. With ATTACH,
  name resolution can depend on schema changes in another file. SQLite
  connection state and ambiguous observations can also involve multiple
  schemas on the same handle. The edge cannot prove that the
  rows read changed. Neither SQL text nor parameters are retained.
* `Pairs` groups by reader and publisher root definitions. Each pair is
  counted once per retry. OnlyPair means every reported key implicated
  the same known pair. `Edges` adds sites and resources. WAIFs group by
  class and the first field to fail validation, with an example identity.
  A whole-image, references or structure failure has no individual
  failed field.
  Opaque map key tokens are process-local. No key values are printed.
* Involved costs overlap. Do not sum them. Sole ticks give an upper bound
  for removing one stale key, not guaranteed savings. A matching value does
  not prove that permissions, lifecycle, structure or effects are unchanged.
  A projection can be rejected without proof that its observed value changed.
  Early detection potential covers only the existing sampled hot property
  checks. Read and loss ticks are positions within a slice.
* Property attribution looks up the first rewrite after the read when
  retained, otherwise the live writer. Other resources use the observed
  version. Unknown sites, tasks (zero) and writers stay explicit. The
  version cache holds 65536 recent non-property publications. The pair and
  edge tables each retain 65536 groups and count dropped contributions.
  IDs identify examples only. Join them to runtime logs and task timelines.

### Why every task stopped

A sweep of deferred finalizations, `run_gc()`, a checkpoint's capture and a
hand-over each keep every task from running. `GET /debug/pauses` reports them,
at all times and without tracking (`engine/pause_report.go`). A pause of a
second or more also logs a WARN `tasks still paused` record while it lasts, with
what is known so far, and a `tasks paused` record when it ends.

- `Recent` holds the last 32 pauses and `Longest` the 16 longest. `Totals` sums
  them by kind. `Current` holds those under way, with their times and parts so far.
- `ReachNS` is the time from asking the tasks to stop until they all had, and
  `StoppedNS` the time no task could run after that. A long `ReachNS` is the
  fault of a task that did not stop, a long `StoppedNS` of the work in `Parts`.
- `GaveUp` marks a sweep that did not happen because the tasks in `Running` did
  not stop in time. A checkpoint waits on: its `Running` names the tasks that had
  not stopped after a second. `Doing` says what each did instead: `running`, `waiting for
  a turn`, `waiting for the exclusive commit gate`, `committing` or `waiting for
  another task's retry`.
- `Sweep` is what a sweep took from the queue. Many more `Waifs` entries than
  `Distinct` WAIFs means the same ones were queued again and again. `Distinct` is
  counted after the pause, so one under way leaves it out.
- `Queue` is what waits for the next sweep and how long the oldest entry has
  waited. A queue that grows while `GaveUp` and `SkippedSweeps` do (a sweep a
  finishing task skipped because others ran) becomes one long pause later.

```bash
curl -s "http://$ADDR/debug/pauses" | jq '.Longest[0], .Queue, .Totals'
curl -s "http://$ADDR/debug/pauses" | jq '[.Recent[] | select(.GaveUp) | .Running[].Doing] | group_by(.) | map({(.[0]): length})'
```

### Existing store and gate diagnostics

The running server and the in-process harness report the same contention
data from one implementation (`engine/diag_report.go`). Two levels:

- Always on, at the cost the server already paid before these diagnostics:
  exclusive commit gate holds per holder and shared gate waits.
  `GET /debug/commit-gate` serves them as JSON; each hold row is the task's
  root verb, the cause (the frame that called an irreversible builtin, or an
  escalation reason), count and total/max hold. `Shared` counts commits that
  took the shared gate and their wait.
- With `CONFLICT_CENSUS = 1` (harness: `BARN_MONGOOSE_STALE_READS=1`), slices
  and commits take the commit gate's tracked path, the conflict census adds
  four tables and each task keeps a timeline. With tracking off none of this
  takes a lock, allocates, or adds work under the commit gate's or census's
  mutex.
  - Gate hold detail: tracked slices' holds are rows of their own, also
    split by the builtin that opened the boundary (`exec`,
    `sqlite_execute`, ...), with the number of holds (`tracked`), VM ticks
    run under the gate, acquire wait (total, max,
    histogram), the queue depth ahead at each acquire and who was ahead (the
    exclusive owner and queued exclusive requests by label, `(unlabeled)` for
    an untracked slice or the store's checkpoint snapshot, `shared` for shared
    owners or requests; the gate looks at the first 64 queued requests and
    names 8). `Shared` adds the tracked commits that queued behind an
    exclusive holder or request, with their waits.
  - `HotReads`: hot-read renewals made, refused and declined per property
    slot (at most 1024 slots, then an overflow row). They are a table of
    their own, so a renewed slot that never lost has no census key row.
  - `Paths`: losses per (key, loser root verb by its defining object, read
    site): attempt number, where validation was lost (`final`, `suspend`,
    `boundary`, `coarse`), for boundary losses the builtin and calling
    `verb@line` with its slice tick, keyed map reads made whole and by which
    path (`boundary`, `live-mutation`, `flush`, `rename`, `maphaskey`,
    `projection`), losses after a hot-read renewal of the slot, the winning writers with how they published,
    and the wall time from the read to the loss (histogram) split into
    exclusive gate wait, shared gate wait and the rest.
  - `Verbs`: per root verb, slices, attempts, retries, committed vs wasted
    ticks, retries per finished task (histogram, max) and the first
    irreversible boundary of each attempt (mean tick, builtin and site).
  - `BuiltinCalls`: calls of boundary-checking builtins (the Irreversible
    descriptors, inline SQLite, create/recycle/chparent and the other coarse
    builtins) by calling `verb@line`. Threaded SQLite calls are not counted.
  - Task timelines: per task, each slice's start, background admission wait,
    external completion queue time and wall time, and each attempt's VM time,
    ticks, outcome (`commit`, `suspend`, `exception`, `lost`,
    `lost-at-boundary`, `lost-final`, `error`), first stale key, exclusive gate
    hold and wait, and shared gate wait (and the part behind an exclusive).
    `GET /debug/task-timelines` lists running tasks' timelines and the latest
    32 finished ones that took a second or more; such a task that is a player's
    command also logs one INFO `slow task timeline` record (background loops
    that suspend between slices are kept but not logged). The record holds
    the totals and the first and last 3 attempts; the endpoint has the whole
    timeline. Bounds: the latest 16 slices, 8 attempts per slice. Switching
    tracking off through `Runtime.SetDiagnosticsTracking` releases them.

When the server stops it logs one INFO `diagnostics summary` record: headline
attributes and the text report in `report`. The harness prints the same
report per player level and, for every failed or unsettled command, its MOO
error, traceback and (with tracking) timeline. All tables are bounded and
overflow into counted rows. Timeline and table recording cost time on every
transaction; keep tracking off for performance comparisons.
