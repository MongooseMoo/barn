# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

# Barn - Go MOO Server

## RULE ZERO: WHEN SOMETHING FAILS ON BARN

**STOP. DO NOT DEBUG. DO NOT MAKE TOOL CALLS.**

Before ANY debugging action, you MUST:

1. **SAY WORDS FIRST** - Explain to Q what failed and what you will test against Toast
2. **TEST AGAINST TOAST** - Run the exact same operation on Toast to see correct behavior
3. **COMPARE** - Only after seeing Toast's behavior, identify where Barn diverges

**PRE-DEBUG CHECKLIST (must complete before any Barn debugging):**
```
□ Did I test this exact operation against Toast?
□ Do I know what Toast returns/does?
□ Have I explained to Q what I'm about to verify?
```

If any box is unchecked: **DO NOT PROCEED WITH DEBUGGING.**

Your instinct on failure is to immediately start investigating Barn code. **THAT INSTINCT IS WRONG.** Override it. Test Toast first. Every single time.

**If you catch yourself debugging Barn without having tested Toast: STOP IMMEDIATELY.**

---

## CRITICAL: Preserve Conformance Truth

`C:/Users/Q/code/moo-conformance-tests` owns durable behavioral truth. Do not
weaken, skip, remove, or rewrite expectations to accommodate Barn. A genuine
behavioral discovery belongs in that repository as a Toast-passing conformance
test, committed separately from any Barn change.

Follow the Toast-first loop in
`plans/barn-toast-mongoose-convergence-workstreams.md`: prove the unchanged
scenario on the managed WSL Toast oracle, then run it on Barn. If Barn fails,
make the smallest Barn production fix. If Barn already passes, keep the test as
coverage and do not invent a Barn source change.

---

## CRITICAL: What The Spec Is

**The spec documents ToastStunt behavior. Period.**

- Toast is the reference implementation
- If Toast has a function → spec documents it
- If Toast doesn't have a function → spec should NOT document it
- Barn's implementation status is IRRELEVANT to the spec
- "[Not Implemented]" is MEANINGLESS in the spec - remove it
- The spec is NOT a Barn status document
- The spec is NOT aspirational features nobody has built

**When auditing specs:**
- Test against Toast to find what Toast ACTUALLY does
- If spec says something Toast doesn't do → FIX THE SPEC (remove it)
- If Toast does something spec doesn't say → FIX THE SPEC (add it)
- Barn matching or not matching is a separate concern

Every statement in the spec has been run on ToastStunt, or it is deleted. There is no third outcome: not "source only", not "not verified", not "needs another build". Compile-time options and failing system calls are run with `scripts/toast_run.sh`. A statement no run can show is irrelevant, even if it is true.

**Barn's job:** Implement what the spec says (which is what Toast does)

---

## CRITICAL: Test Against The Managed WSL Toast Oracle First

**SEE RULE ZERO ABOVE. This is not optional.**

When Barn produces an error running MOO code from a reference database, verify
the exact behavior through the managed conformance workflow before diagnosing
Barn or blaming the database. The only ordinary Toast server authority is the
WSL oracle documented in `plans/barn-toast-mongoose-convergence-workstreams.md`; do not substitute a
Windows Toast binary, an attached port, or a manually managed process.

---

## CRITICAL: Use The Exact Selected Fixture

The managed harness gives each engine a disposable copy of the selected input
database. Record and compare the source fixture's path, size, and freshly
computed SHA-256; a nearby database with a similar name is not a substitute.
When the unchanged test passes Toast and fails Barn on equivalent copies, the
delta is Barn-owned. When a candidate test passes both, retain the coverage and
do not invent a Barn change.

---

## CRITICAL: Fix Tooling First

When a tool doesn't work, **fix the tool** - don't work around it with debug logging or manual inspection. Time spent fixing tooling pays dividends. Time spent on workarounds compounds into more workarounds.

Examples:
- `barn verb-code` doesn't load mongoose.db → Fix Barn's inspection path, don't add printf debugging
- cow_py fails to parse database → Fix the parser or use barn's own loader
- Test harness unreliable → Fix harness, don't run tests manually

---

## CRITICAL: Bash Commands on MSYS/Windows

On the Windows workstation this environment runs MSYS (Git Bash); this section
does not apply to the Linux checkout. Common gotchas:

**sleep**: Takes `NUMBER[SUFFIX]`, not flags.
```bash
sleep 3      # Correct - sleeps 3 seconds
sleep 3s     # Correct - explicit seconds
sleep -3     # WRONG - "-3" interpreted as invalid flag
```

When a command fails with "unknown option", STOP and figure out the correct syntax before proceeding.

---

## Project Overview

Barn is a Go implementation of a ToastStunt-compatible MOO server: parser,
bytecode compiler and VM, ToastStunt-format database reader/writer, MVCC object
store, task scheduler, TCP/WebSocket server, and the builtin function library.
The goal is exact Toast behavior on the real Mongoose workload.

Paths below written as `C:/Users/Q/...` are from the Windows workstation. On the
Linux checkout (`/home/ds32/mongoose/`), the sibling repos are
`../moo-conformance-tests` and `../toaststunt` (built binary at
`../toaststunt/build/moo`), and there is no WSL layer.

The suite's ToastCore startup database (`_db/startup/toastcore/toastcore.db`)
is a git submodule: run `git submodule update --init` in every
moo-conformance-tests checkout, or managed runs fail when a suite starts it.

`AGENTS.md` holds binding operational rules (conformance discipline, the
capability-admission requirement, and the rule against unapproved manual Barn or
Toast launches, plus shell and `rg` pitfalls). Read it before conformance
work. The PowerShell `scripts/run-conformance.ps1` flow in `README.md` is the
Windows path. On Linux, use the `uv run ... moo-conformance` command below.

## Build, Lint, Test

CI (`.github/workflows/ci.yml`) is what counts. Run the same gates locally:

```bash
test -z "$(gofmt -l .)"          # formatting (pass only .go paths to gofmt)
go vet ./...
staticcheck ./...                # honnef.co/go/tools/cmd/staticcheck@v0.8.2
golangci-lint run ./...          # github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0, config in .golangci.yml
go build ./...
go test ./...
python3 -m unittest discover -s scripts -p 'test_*.py'   # bench driver tests
```

- The self-hosted CI runners (`Q-barn-wsl-x64` and `-02` to `-08`) are eight services in one WSL Debian distro on the workstation, running as the same user, and several jobs run at once. Before adding a step to CI, run two copies of its command concurrently: a tool that takes a machine-wide lock or writes a shared path fails there (`golangci-lint` did until `.golangci.yml` set `allow-parallel-runners`). Heavy local work on the workstation (`-race` suites, WSL builds) competes with those jobs for the same CPUs.
- Runner routing is decided by the labels on the organisation's runners, which no file in this repository holds (`gh api orgs/MongooseMoo/actions/runners` lists them). GitHub has no job priority: a runner takes a job only when it carries every label the job asks for. Merge-queue jobs ask for `MERGE_QUEUE_RUNNER_LABELS` (`barn-merge`); pull-request CI from this repository's own branches asks for `PR_RUNNER_LABELS` (`barn-pr`), and from a fork always runs GitHub-hosted, because it runs a stranger's code; every other job asks for `CI_RUNNER_LABELS` (`barn`) or `WORKSTATION_RUNNER_LABELS` (`barn`, `workstation`). Pull-request runs of the Toast checkpoint comparison ask for `PR_CHECKPOINT_RUNNER_LABELS` (`pr-checkpoint`), carried by `Q-barn-wsl-x64` to `-03` and by `hylozoist-barn-01` to `-03`. Those three are WSL runners on the laptop `hylozoist` (reach it as `ssh q@hylozoist.home.q-continuum.net`; its default SSH shell is `cmd`), launched at logon by the same `run-hidden.vbs`. They carry no `workstation` label. Workstation runners `Q-barn-wsl-x64` to `-03` carry `barn`, `workstation`, `barn-merge` and `pr-checkpoint`. `Q-barn-wsl-x64-04` to `-08`, `mongoose-barn-ci` and `mongoose-barn-ci-02` to `-06` carry `barn-merge` only, so those eleven are reserved for the merge queue: a merge group is about 18 self-hosted jobs, and with only three reserved runners the head entry's jobs waited behind pull-request checkpoint jobs (2026-12-02). Every guest holds a verified fixture copy at `/var/lib/barn-fixtures`, and every production runner service has a `restart.conf` drop-in (`Restart=always`): before it, one OOM kill left `mongoose-barn-ci` offline for two hours. `python scripts/merge_queue.py` shows the queue, the head entry's jobs with their runners or waiting time, what every `barn-merge` runner is running, and superseded queued runs; `python scripts/merge_queue.py cancel-superseded` cancels those queued runs and never a running job. The seven-server Slurm cluster (`C:/Users/Q/projects/server-cluster`; `barn-runners/runners.conf` lists every runner there with its labels) runs `cluster-ci-*` (`barn`, `barn-merge`), `cluster-pr-*` (`barn-pr`), `cluster-fuzz-*` (`barn-fuzz`) and `cluster-goodput-1` (`barn-goodput`), which has node7 to itself for the goodput series. Only the fuzz and goodput runners there see the pinned Mongoose dump. Never give a `cluster-pr` runner `barn` or `barn-merge`. `macmini-barn-ci` is a native ARM64 guest (3 CPUs, 3.5 GiB) on `q@macmini` and carries `barn` only, so `CI_RUNNER_LABELS` must not name `X64`, and a change can pass on the x86-64 runners and fail there (Go fuses multiply-add on ARM64; #1349). Give a runner `barn-merge` only when it can run every merge-queue job, fixture included, and never give a reserved runner `barn`: pull-request jobs then take it, and the queue waits behind them.
- After a Go toolchain bump, reinstall `staticcheck` and `golangci-lint` with the new toolchain. A `staticcheck` built with an older Go prints internal import errors and exits 0, so it checks nothing; `golangci-lint` refuses to run.
- Single test: `go test ./vm -run 'TestName$' -count=1`
- Race: `go test -race ./db/store ./engine` (the concurrency/MVCC tests are the ones that matter)
- Binaries: `make build` (`go build -o bin/ ./cmd/...`) puts every `cmd/` tool in the gitignored `bin/`; Go adds `.exe` on Windows. Never build into the repo root. For one tool, `go build -o bin/ ./cmd/barn`; verify the package first with `go list ./cmd/barn`, since the repo root is not a command.
- Deployment build: `make build-linux-amd64` (GOAMD64=v3, writes `bin/barn-linux-amd64`). `cmd/barn/default.pgo` is applied automatically; `-pgo=off` gives a baseline.
- On Linux/WSL, `make conformance` builds Barn and runs the managed suite below. `conformance-v` is verbose, `conformance-x` stops on the first failure, and `conformance-k K=pattern` keeps canonical admission alongside the selection. `make conformance-toast` runs the stock WSL Toast oracle. Set `CONFORMANCE_SUITE` for a differently located harness checkout; `CONFORMANCE_ENV` names a Linux-only uv environment outside the checkout. `CONFORMANCE_PATHS` can narrow packaged files. The harness owns server and disposable database lifecycles; no pre-launched server is needed.

CI's managed conformance invocation, which is the canonical Linux form:

```bash
uv run --project ../moo-conformance-tests --frozen moo-conformance \
  -m "admission or conformance" \
  --server-command "$PWD/scripts/managed-conformance-barn.sh --fixture-launch $PWD/bin/barn $PWD/profiles/barn/outbound-on.conf {server_dir} {port} fixture_ports={fixture_ports} --db {db} --profile-id=barn-linux-testdb-outbound-on --profile-manifest={manifest}" \
  --server-db=../moo-conformance-tests/src/moo_conformance/_db/Test.db \
  --server-db-dir=../moo-conformance-tests/src/moo_conformance/_db/startup \
  --moo-host=127.0.0.1 \
  --oracle-profile-manifest=$PWD/profiles/toast/stock-wsl-testdb.json \
  --fail-on-unexpected-skip --strict-markers -q
```

Narrow it with `-k`, and keep the `capability_admission` test in any focused
selection (see `AGENTS.md`). Runtime profiles live in `profiles/barn/*.conf`, and
Toast oracle manifests live in `profiles/toast/*.json`.

## Architecture

Request flow: `server` (connections, login, input) → `engine.Runtime`
(task creation, verb calls, eval, fork/suspend/resume, retry) → `vm`
(executes `bytecode.Program`) → `builtins` → `db/store`.

- **Source to execution:** `parser` (lexer, AST, unparser) → `compiler` (owns
  complete source compilation, with a cache keyed by `sourcekey`) → `bytecode`
  (opcodes, verifier, disassembler) → `vm`. `ir` holds the
  semantic program IR. `preposition` owns the shared preposition vocabulary.
  `command` does player command parsing and
  verb/object matching.
- **State:** `db/store` is an MVCC store. Tasks read at a snapshot timestamp and
  stage writes, and commits validate their read sets. A stale read aborts, and
  `engine` retries the task. Anonymous objects bypass per-object COW and take the
  coarse exclusive lock. `db/format` is the only ToastStunt on-disk reader/writer
  (versions v4/v5/v17, checkpoint, startup repair). It builds
  objects through `store.ObjectBuilder`.
- **Tasks and fairness:** `task` (task state, queues, suspend generations,
  tracebacks), `internal/admission` (execution occupancy and per-principal
  fairness; it owns no VM state), and `internal/commitgate`. `task.Context`
  is the per-task context passed into builtins.
- **Values:** `types` (MOO values, persistent lists/maps, waifs, error codes,
  activation frames).
- **Wiring:** `cmd/barn` (cobra subcommands) → `internal/app`. `internal/cli`
  gives every `cmd/` tool the same shape: GNU flags, `--version`/`-V` from
  `internal/buildinfo`, `-v`/`-q`/`--log-level`, exit 2 on a command-line
  mistake. `internal/dbtool` implements the
  `eval`/`verb-code`/... inspection commands and the in-process path used by
  `scripts/bench_differ.py`. `internal/listener` holds the TCP/TLS/WebSocket
  listeners, and `config` parses the server options and capabilities.
- **Observability:** `logging` (slog), `metrics` (expvar), `trace`
  (`docs/TRACING.md`).

Repo conventions: active plans are in `plans/`, measured results in
`experiments/`, durable prose in `docs/`, and agent task notes in `agent-notes/` (older notes remain in `notes/`).
`repository_hygiene_test.go` fails `go test` if any of a list of retired root
scratch files comes back. `scripts/clean-scratch.ps1` lists and removes
untracked root scratch.

## Reference Implementations

| Name | Path | Description |
|------|------|-------------|
| ToastStunt | `/root/src/toaststunt/` in WSL | Primary reference; pinned release binaries and SHAs are in `plans/barn-toast-mongoose-convergence-workstreams.md` |
| moo-conformance-tests | `C:/Users/Q/code/moo-conformance-tests/` | YAML-based conformance test suite and managed server harness |
| moo_interp | `~/code/moo_interp/` | Python MOO interpreter |
| cow_py | `~/code/cow_py/` | Python MOO server (no longer has conformance tests) |
| lambdamoo-db-py | `~/src/lambdamoo-db-py/` | LambdaMOO database parser |

## Managed Conformance Workflow

Tests live in
`C:/Users/Q/code/moo-conformance-tests/src/moo_conformance/_tests/` and run via
the local checkout's `moo-conformance` CLI. Ordinary conformance work must use
its managed server lifecycle with explicit `--server-command` and `--server-db`;
do not attach to a pre-launched server or manage Barn or Toast manually.

For the exact stock and Mongoose WSL Toast commands, pinned engine identities,
disposable database behavior, login-script environment mechanism, required run
record, and cross-repository Toast-green/Barn-red/Barn-green loop, follow
`plans/barn-toast-mongoose-convergence-workstreams.md`.

Manual reproduction (launching a Barn or Toast server yourself) is exceptional
and requires the user's explicit approval, as specified in `AGENTS.md`.
Investigating Barn needs no approval: read the code, write a Go test, run
`bin/moo` or `barn eval`, or use a debugger. "That would need a manual repro"
is never a reason to stop at "I don't know".

## Reviewing What Happened On A Run

Every run writes a structured JSON log to `logs/latest.jsonl` (the previous run is
rotated to `logs/run-<timestamp>.jsonl`; the newest 10 are kept). This is on by
default — no flag needed.

**To find out what went wrong on the last run:**

```bash
go build -o bin/ ./cmd/barn_logs
./bin/barn_logs --level error    # failures only; exits 1 if the run logged an error
./bin/barn_logs                  # warnings and errors
./bin/barn_logs --run list       # available runs
./bin/barn_logs --group          # repeated MOO tracebacks counted by fingerprint
./bin/barn_logs --runtime        # phase timings; needs BARN_RUNTIME_DIAGNOSTICS=1 and debug logging
./bin/barn_logs --contention census.json   # a saved /debug/conflict-census, ranked by retry ticks
```

Every uncaught task exception is **one** `uncaught exception` record carrying the
rendered traceback, the structured frames (verb, object, line, **source line**), the
error code, `error_msg` (the `raise()` message when one was given), `forked`, and
`handled`. Forked tasks and failures of `#0:handle_uncaught_error` itself are
included. An error a database hook handled (`#0:handle_uncaught_error` returned
true or suspended, or `handle_task_timeout` took it) logs at WARN; an unhandled one
at ERROR, so `--level error` still means "nothing caught it". A recovered panic
carries a Go stack. `barn_logs` prints those indented under the failure. The files
are line-delimited JSON, so `jq` works too:

```bash
jq -c 'select(.level=="ERROR")' logs/latest.jsonl
jq -c 'select(.msg=="uncaught exception" and .handled)' logs/latest.jsonl
```

**Heap growth.** A watchdog reads live heap (`/gc/heap/live:bytes`) every 5 s
against the reading after database load. At 2x, then each further doubling, it logs
one WARN `heap growth` record (`live_bytes`, `baseline_bytes`, `tasks_live`,
`unfinished_tasks`, and up to 20 unfinished `tasks` with id, verb, this,
programmer, state). With a log directory it then writes
`heap-<unix>.pprof`, `goroutine-<unix>.pprof` and a 5 s `moo-<unix>.pprof` there
and names them in a `heap growth profiles` record (the MOO profile is skipped,
with a note, while another MOO profile session is running).

**Caveat:** `Test.db` has genuinely broken object refs, so every boot logs ~30
`src=startup_repair` warnings (Toast repairs them too — conformance *asserts* these
messages). Use `--level error` to see what actually broke.

### Log flags and the debug endpoint

| Flag | Default | Purpose |
|------|---------|---------|
| `--log-level` | `info` | `debug`, `info`, `warn`, `error`; or `-v` (debug), `-q` (warn), `-qq` (error) |
| `--log-dir` | `logs` | Empty disables the JSON file sink |
| `--debug-addr` (`serve`) | `127.0.0.1:0` | pprof, expvar and contention reports; `off` disables |
| `--operator-addr` (`serve`) | `127.0.0.1:0` | Prometheus `/metrics`, `/livez`, `/readyz`; `off` disables |

The debug endpoint binds an **ephemeral port**; its bound address is written to
`debug.addr` in the log directory (servers sharing a log directory overwrite it;
the `debug endpoint listening` record has it too):

```bash
ADDR=$(cat logs/debug.addr)
curl -s "http://$ADDR/debug/vars" | jq 'with_entries(select(.key|startswith("barn.")))'
curl -s "http://$ADDR/debug/pprof/heap" > heap.out
curl -s "http://$ADDR/debug/pprof/moo?seconds=30" > moo.pprof  # MOO verb stacks, not Go functions
go tool pprof -top moo.pprof                                    # values: ticks, wall; label moo.verb
curl -X POST "http://$ADDR/debug/loglevel?level=debug"   # no restart needed
curl -s "http://$ADDR/debug/conflict-census" | jq '.Keys[:5]'  # what lost commits were stale on
curl -s "http://$ADDR/debug/commit-gate"        # exclusive gate holds, shared gate waits
curl -s "http://$ADDR/debug/pauses" | jq '.Longest[0]'  # what stopped every task, and why
curl -s "http://$ADDR/debug/task-timelines"     # running and slow tasks; needs CONFLICT_CENSUS = 1
curl -s "http://$ADDR/debug/flightrecorder" > flight.trace   # needs serve --flight-recorder
```

[Operator and debug HTTP listeners](docs/operator-http.md) lists every route,
expvar counter and Prometheus series.

`/debug/conflict-census` serves the store's MVCC conflict census as JSON: lost
commits per key, sole and refused counts, and the labels that lost. With
`CONFLICT_CENSUS = 1` in the `--config` file, tracking is on and each property and
map-key row also names the writer (label, verb and line) of the version the loser
went stale on, the loser's first-read site and slice ticks, how many losses were on
an unchanged value, and the ticks thrown away; `SliceAttempts` is a histogram of
attempts per task slice. `EarlyDetection` counts what an early abort would save:
at each 1024-tick checkpoint a task with staged writes checks whether a hot property
it read has since been rewritten (count only, execution is unchanged), and
`SavableTicks` sums the ticks from that detection to the loss (per key too). `Work`
(process-wide ticks, retries, CPU and waits) is served with tracking off as well;
`Contention`, `Paths`, `Verbs`, `BuiltinCalls` and `HotReads` are explained in
`docs/workload-diagnostics.md`. Tracking
costs time and memory on every transaction, so it is off by default.

The passive operator listener serves per-server task, connection, checkpoint,
GC, and recovered-panic metrics. See [Operator and debug HTTP listeners](docs/operator-http.md)
for the scrape contract.

### Rules when touching logging

- **Log through `slog`, never the stdlib `log` package.** Use typed attrs
  (`slog.String`, `slog.Int64`) — the key/value variadic silently corrupts records on
  an odd arg count.
- **A MOO error code is not a Go error.** `slog.Any("err", E_TYPE)` emits `"err":1`.
  Use `slog.String("error", types.NewErr(code).String())` → `"error":"E_TYPE"`.
- **Some log message TEXT is a conformance contract.** `assert_log` pins
  `"CHECKPOINTING"` (dump_database), the startup-repair wording, and `server_log()`'s
  message. Keep the text byte-identical; structured attrs are *additive*. Grep the
  conformance suite for `assert_log` before rewording anything.
- Attr conventions: `task_id`, `player`, `this` (object a verb runs on), `verb`,
  `conn_id`, `error` (E_* name), `err` (Go error), `go_stack`, `traceback`, `frames`.

## Benchmarking Against Toast

`scripts/bench_differ.py` times Barn and Toast **in-process** — no servers,
ports, or sockets. Both engines run inside WSL (Barn as a linux cross-build,
Toast in emergency mode), each workload is timed by `ftime(1)` bookends inside
MOO, and the two engines' return values are compared as a correctness check.

```bash
python scripts/bench_differ.py                       # ten built-in workloads, 5 repeats
python scripts/bench_differ.py --repeats 7 --out experiments/bench-$(date +%Y%m%d)
python scripts/bench_differ.py --corpus probes.txt   # `name: moo statements` per line
python scripts/bench_differ.py --help
```

Report (`<out>/report.md`, `results.json`, raw transcripts) is sorted by
Barn/Toast ratio and records the fixture SHA-256, Barn binary SHA-256, and git
HEAD. Median/min normally agree within ~1%; wider spread means the workload is
too short — loop it up. Barn runs the probe as an emergency-mode runtime
task. The timed interval surrounds the inner eval and ends before the
enclosing task completes. Use
`moo-conformance-tests/bench/bench.py` or `scripts/benchmark-mongoose.ps1` for
end-to-end latency. Single-thread Go microbenchmarks stay in
`vm/perf_bench_test.go` (`go test ./vm -run='^$' -bench=BenchmarkVM -benchmem`).

## Database Inspection Tools

Build the `barn` binary once; each inspection is a subcommand that takes the
same `--db` flag as `barn serve` and exits without starting listeners. `barn
help` lists them; `barn <command> --help` shows each one's flags. Every Barn
tool prints its version and git revision with `--version` (`-V`).

```bash
go build -o bin/ ./cmd/barn

./bin/barn verb-code --db Test.db '#0:do_login_command'
./bin/barn list-verbs --db Test.db '#0'
./bin/barn obj-info --db Test.db '#2'
./bin/barn eval --db Test.db '1 + 2'
./bin/barn eval --db Test.db --file probes.moo  # one input per line
./bin/barn dump-obj-raw --db Test.db '#2'
./bin/barn verb-lookup --db Test.db '#2:look'
./bin/barn ancestry --db Test.db '#2'
./bin/barn grep-verbs --db Test.db 'notify\('
./bin/barn dump --db Test.db copy.db  # writes, reloads, and compares persistence fields
./bin/barn memory-report --db Test.db --profile heap.pprof  # retained heap and property-slot counts after load
```

## Running MOO Code Without A Server

`moo` is a MOO interpreter with no listeners. Code runs as the database's first
wizard through the same eval path as `barn eval`, and prints the same result
lines (`=> VALUE`, `Error: CODE`, `Compile error: ...`).

```bash
go build -o bin/ ./cmd/moo

./bin/moo -e '1 + 2'         # one input: statements, or one expression
./bin/moo program.moo        # a whole file as one program
./bin/moo                    # stdin, one input per line (prompts on a terminal)
```

Without `--db` the database is an in-memory Minimal.db: `#0` System Object, `#1`
Root Class, `#2` The First Room and `#3` Wizard, with no verbs or properties.
`--db path` loads a database file instead. Nothing is written to disk either way.
`-e` and a file exit 1 on a compile error, an uncaught error, or a panic; stdin
mode exits 0 at EOF. There is no host (`builtins/host.go`), so no connection
exists for `notify()` to deliver to.

## Spec Audit Workflow

Two-agent loop for finding and fixing specification gaps:

1. **blind-implementor-audit.md** - Audits spec as if implementing from scratch, documents gaps
2. **spec-patcher.md** - Takes gaps, researches implementations, patches spec

See `prompts/README.md` for details.

## Go Tools Available

| Tool | Install | Usage |
|------|---------|-------|
| gorename | `go install golang.org/x/tools/cmd/gorename@latest` | Type-safe renaming: `gorename -from '"github.com/MongooseMoo/barn/vm".Type.method' -to foo` |

Use these instead of manual string replacement for refactoring.
