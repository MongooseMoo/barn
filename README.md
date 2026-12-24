# Barn

Barn is a MOO server written in Go. It loads [ToastStunt](https://github.com/lisdude/toaststunt)
databases and runs their MOO code, and the goal is for it to behave exactly
like ToastStunt, so an existing MOO can change servers without touching its
database.

What changes is underneath. ToastStunt runs MOO tasks one at a time. Barn
runs them in parallel across CPU cores: each task reads a snapshot of the
database, and if another task changed something it read before it finished,
Barn discards that attempt and runs it again. MOO code still sees the world
as if tasks ran one after another.

Barn is developed against Mongoose, a large, long-running MOO, as its real
workload.

## What's a MOO?

A MOO is a multi-user text world where everything (rooms, players, objects)
is an object with properties and verbs, and the world is programmed from
inside itself in the MOO language. LambdaMOO made the idea popular, and
ToastStunt is its actively maintained descendant.

## Status

Barn is under active development. ToastStunt compatibility is tested, not
assumed: CI runs the [moo-conformance-tests](https://github.com/MongooseMoo/moo-conformance-tests)
suite against Barn on every change. The suite's expected results are
ToastStunt's actual behaviour.

One difference is deliberate: Barn strings are Unicode text, while ToastStunt
strings are bytes. In Barn, `length("é")` is 1.

## Quick start

You need Go 1.27 or newer (see `go.mod`).

```sh
go build -o bin/ ./cmd/barn
bin/barn serve --db Test.db --port 7777
```

Connect any MOO client or telnet to `localhost:7777` and type
`connect wizard`. `Test.db` is the small test database that ships in the
repository.

To run MOO code without starting a server:

```sh
go build -o bin/ ./cmd/moo
bin/moo -e 'return 1 + 2;'
bin/moo program.moo
```

`make build` builds every tool into `bin/`. On Windows, Go adds `.exe`.

To enable `spellcheck()`, build with cgo and `go build -tags aspell ./cmd/barn`.
This requires Aspell's headers and library at build time and the `en_US`
dictionary at runtime (on Debian, install `libaspell-dev` and `aspell-en`).
Barn registers the builtin only when the dictionary initializes successfully.

On Windows, use a MinGW64 prefix with the MSYS2 packages
`mingw-w64-x86_64-aspell` and `mingw-w64-x86_64-aspell-en` installed.
With MinGW64 GCC on PATH, run
`./scripts/build-windows-aspell.ps1 -Prefix C:\msys64\mingw64` from PowerShell.
Keep the entire output directory together, including the dictionary under
`lib` and the runtime DLLs beside `bin\barn.exe`. Use `-Output` for a fresh
destination when rebuilding.

## Running a server

By default the next line can run when a command suspends. To bound how
long later input waits behind immediately requeued commands, set
`ADMISSION_COMMAND_YIELD_MS` in the server configuration. For example,
`ADMISSION_COMMAND_YIELD_MS = 10000` lets other tasks run while the
connection waits up to ten seconds in total after a zero-second yield.
The outbound-off Mongoose profile uses this setting. During the initial
sequence of immediate yields, a command with enough budget runs through
`yin()` without an extra commit. A read, timer, forced input, or disconnect
dependency releases the connection.
This can delay later input when a command repeatedly yields. To limit repeat
work while input queues, this mode takes the exclusive commit gate after
one million discarded command or input-hook ticks. The default value of
zero advances input on suspension and keeps the four-million-tick threshold.

Common `barn serve` flags:

| Flag | Purpose |
|------|---------|
| `--db <path>` | Database file (default `Test.db`) |
| `-p`, `--port <n>` | TCP port (default `7777`) |
| `--listen <url>` | Listener URL such as `tcp://:7777`; can be repeated |
| `--config <path>` | Server options file (examples in `profiles/barn/`) |
| `--checkpoint-interval <s>` | Seconds between checkpoints (default `3600`, `0` disables) |
| `--wasm-dir <path>` | Load pure WIT builtin components from an operator directory; see [the authoring guide](docs/wasm-builtins.md) |
| `-v`, `-q`, `-qq`, `--log-level` | Log debug records; only warnings; only errors; or name the level |
| `--log-dir <dir>` | Where JSON logs go (default `logs/`, empty disables) |
| `--log-file <file>` | Append text logs to this file instead of stderr. On POSIX, an unhandled SIGUSR1 reopens it after rotation. |
| `--operator-addr <addr>` | Prometheus `/metrics`, `/livez` and `/readyz` (default `127.0.0.1:0`, an ephemeral port; `off` disables) |
| `--debug-addr <addr>` | Profiles, counters and contention reports (default `127.0.0.1:0`; `off` disables); see [the listener guide](docs/operator-http.md) |
| `--flight-recorder` | Keep a rolling Go execution trace, saved on slow checkpoints and panics |
| `--replay-capture` | Save eligible failed commands for `barn replay`; see [the diagnostics guide](docs/workload-diagnostics.md#offline-replay-of-failed-commands) |
| `--trace` | Trace calls, returns and connections to stderr; see [the tracing guide](docs/TRACING.md) |

The `--config` file holds one `KEY = VALUE` per line; `#` starts a comment line.
An unknown or repeated key stops startup.

| Option | Default | Purpose |
|--------|---------|---------|
| `OUTBOUND_NETWORK` | `1` | Allow `open_network_connection()` and `curl()` |
| `OUTBOUND_ALLOWLIST` | empty | Private addresses `curl()` may still reach; see [the builtin guide](docs/builtin-descriptors.md#default-policy) |
| `BUILTIN_CAPABILITIES` | all | Builtin families to register; same guide |
| `PROMOTE_NUMBERS` | `0` | Mixed integer and float arithmetic, as Mongoose's ToastStunt build does |
| `VALID_INCARNATION` | `0` | Two-argument `valid(object, incarnation)` from Mongoose's fork |
| `PROTECT_WAIF_SLOTS` | `0` | Keep object numbers reserved while a WAIF's owner or class refers to them |
| `WASM_DIRECTORY` | empty | Same as `--wasm-dir` |
| `SQLITE_CACHE_KIB` | `262144` | Page cache for each `sqlite_open()` handle |
| `WEBSOCKET_COMPRESSION` | `0` | Accept per-message compression on WebSocket listeners, about 1.2 MB per connection |
| `CONFLICT_CENSUS` | `0` | Record the writer and reader behind each lost commit; costs time and memory |
| `ADMISSION_LIMIT` | `GOMAXPROCS` | Task slices that run at once |
| `ADMISSION_PRINCIPAL_LIMIT` | same as the limit | Slices one principal may hold at once |
| `ADMISSION_INPUT_WEIGHT` | `3` | Share of service for input, against background work |
| `ADMISSION_BACKGROUND_WEIGHT` | `1` | Share of service for background work |
| `ADMISSION_ANONYMOUS_WEIGHT`, `ADMISSION_SYSTEM_WEIGHT` | `1` | Shares for connections not logged in and for system work |
| `ADMISSION_COMMAND_YIELD_MS` | `0` | Described above |

`bin/barn help` lists every command and `bin/barn <command> --help` every flag.
Every tool prints its version and git revision with `--version` or `-V`.

Before tagging, run **Test release archives** in Actions on the candidate
branch. It uses `make dist` without creating a tag or draft. Each native
job checks its archive and uploads a `smoke-<platform>` log. A queued or
unavailable runner leaves that target unverified. Check for all five passes.
The same workflow runs on pull requests that change the packaging script,
smoke test or workflow. To repeat a native job with its downloaded archives,
check out the exact build revision and specify the sample database.

```sh
python3 scripts/smoke_release.py --dist dist --target linux-amd64 \
    --db Test.db --version v0.0.0-preflight --revision "$(git rev-parse HEAD)"
```

The smoke test copies the supplied database to its own temporary directory.

Barn can also inspect a database and exit without opening any ports:

```sh
bin/barn eval --db Test.db 'return #0.name;'
bin/barn verb-code --db Test.db '#0:do_login_command'
bin/barn obj-info --db Test.db '#2'
bin/barn dump --db Test.db copy.db     # write, reload and compare
```

There are also `list-verbs`, `verb-lookup`, `ancestry`, `dump-obj-raw`,
`grep-verbs`, `eval --file`, `memory-report` and `offline-checkpoint`.
`barn replay <bundle>` reruns a command saved by `--replay-capture`.

Before moving a database back to Toast, `bin/barn toast-check --db game.db
--builtins names.txt` names every verb that calls a builtin Barn registers and
that Toast does not, or that does not parse; `names.txt` is that Toast's
`function_info()` names, one per line (`scripts/toast-check.sh` asks a Toast
binary for them). `bin/barn offline-checkpoint --db back.db --toast-loadable`
writes `back.db.new` without the suspended tasks Toast cannot load, naming each
one; the steps are in `docs/going-back-to-toast.md`.

## Tools

| Command | What it does |
|---------|--------------|
| `barn` | The server (`serve`), plus the inspection commands above |
| `moo` | Runs MOO code against a database with no network |
| `moo_client` | Sends commands to a running server (`-c`/`--cmd`, `-f`/`--file`) |
| `barn_logs` | Reads Barn's run logs; `barn_logs --level error` shows what failed, `--group` counts repeated tracebacks, `--runtime` and `--contention` summarize diagnostics |
| `toast_oracle` | Runs an expression on a ToastStunt binary (`--bin`, `--db`) |
| `moo-fuzz-source` | Prints the MOO program a structured fuzz target generates from its choice bytes |
| `mongoose_tz` | Mongoose's timezone helper program, for Windows |

## Development

```sh
go test ./...
make conformance     # Linux or WSL: the managed conformance suite
```

`make conformance` needs a checkout of
[moo-conformance-tests](https://github.com/MongooseMoo/moo-conformance-tests)
next to this one and [uv](https://docs.astral.sh/uv/). On Windows,
`scripts/run-conformance.ps1` runs the packaged tests against a Windows Barn. It
passes no server profile or Toast manifest, so it does not replace the managed run:

```powershell
.\scripts\run-conformance.ps1 -Build -Binary .\bin\barn.exe -SourceDb .\Test_conf.db -RunDb .\Test_run.db -Port 7788
```

When Barn and ToastStunt disagree, ToastStunt is right. A new behaviour is
first written as a conformance test that passes on ToastStunt, then Barn is
fixed to pass it. [AGENTS.md](AGENTS.md) has the full rules.

Where things are:

| Path | Contents |
|------|----------|
| `parser/`, `compiler/`, `bytecode/`, `vm/` | MOO source to bytecode, and the interpreter |
| `builtins/` | Builtin functions |
| `engine/`, `task/` | Running verbs and tasks: fork, suspend, retry |
| `db/store/` | The in-memory object store and its snapshots |
| `db/format/` | Reading and writing ToastStunt database files |
| `server/`, `internal/listener/` | Connections, login, TCP/TLS/WebSocket |
| `types/` | MOO values |
| `spec/` | How ToastStunt behaves, written down |
| `docs/` | Design notes and operating guides |

## Housekeeping

Active plans live in `plans/`. See [completed plans](plans/done/README.md) for
their delivery records. Agent task notes live in `agent-notes/`.

Use PowerShell to report root scratch, delete untracked scratch on request, or
move old root notes into `notes/archive/<year>/`. An existing note with the
same archive name stops the operation before any files are changed.

```powershell
.\scripts\clean-scratch.ps1
.\scripts\clean-scratch.ps1 -Force
.\scripts\clean-scratch.ps1 -ArchiveNotes
```

## How Barn was built

Barn was written by AI coding agents (Claude Code and Codex) working under one
developer's direction, checked at every step against ToastStunt's real
behaviour by the conformance suite, fuzzing against ToastStunt, and
isolation checking. The agents' working records are kept in the repository:
`agent-notes/` holds a note per task, `experiments/` and `reports/` hold
measurements and investigations, `plans/` holds plans, and `prompts/` holds
the instructions given to them. `CLAUDE.md` and `AGENTS.md` are the rules
the agents follow.

## Further reading

- [`spec/`](spec/README.md): the MOO language and builtins as ToastStunt implements them
- [`docs/TRACING.md`](docs/TRACING.md): execution tracing
- [`docs/operator-http.md`](docs/operator-http.md): Prometheus metrics, health probes, and the debug routes and counters
- [`docs/workload-diagnostics.md`](docs/workload-diagnostics.md): diagnosing slow or failing workloads
- [`docs/pgo.md`](docs/pgo.md): the profile-guided build and how to refresh it
- [`docs/upgrading-a-running-server.md`](docs/upgrading-a-running-server.md): replacing a running server without disconnecting anyone
- [`docs/bare-metal.md`](docs/bare-metal.md): building Barn for bare metal (TamaGo) and booting it under QEMU
- [LambdaMOO Programmer's Manual](https://www.hayseed.net/MOO/manuals/ProgrammersManual.html)

## License

Barn is released under the [MIT License](LICENSE).
