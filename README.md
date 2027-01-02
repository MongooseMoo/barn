# Barn

Barn is a MOO server written in Go. It loads
[ToastStunt](https://github.com/lisdude/toaststunt) databases and runs their
code the way ToastStunt does, so an existing MOO can switch servers without
rewriting its world.

Unlike ToastStunt, which runs one MOO task at a time, Barn runs tasks in parallel
across your CPU cores. Each task works from a snapshot of the database. If
something it read has changed by the time it commits, Barn throws that attempt
away and runs it again. Your MOO code needs no locks and still sees the world as
if tasks ran one after another.

You can also upgrade Barn without disconnecting players. Start the new version
while the old one is running, and it takes over the world and the open
connections, TLS and WebSocket included. Barn does this itself. There is no
proxy or helper daemon to run.
[More on upgrades](#upgrading-while-people-are-playing).

Barn is developed against Mongoose, a large MOO that has been running for years.

## What's a MOO?

A text world that many people share and program from the inside. Rooms, players
and things are all objects with properties and verbs, and the verbs are written
in the MOO language by the people who live there. LambdaMOO made the idea
popular. ToastStunt is its actively maintained descendant.

## Try it

There are no releases yet, so you need Go 1.27.4 or newer to build it.

```sh
git clone https://github.com/MongooseMoo/barn
cd barn
go build -o bin/ ./cmd/barn
bin/barn serve --db Test.db
```

Point a MUD client or telnet at `localhost`, port 7777, and type
`connect wizard`. `Test.db` is a small test world that comes with the source.

To try the language without a server or a database:

```sh
go build -o bin/ ./cmd/moo
bin/moo -e 'return 1 + 2;'
bin/moo program.moo
bin/moo                      # reads one line at a time
```

## What it supports

- The ToastStunt language and builtins, including maps, WAIFs, anonymous
  objects, multiple inheritance, file I/O, SQLite, JSON, `curl()`, Argon2 and
  Perl-compatible regular expressions.
- Plain TCP, TLS, and WebSocket listeners with or without TLS.
- Builtins written in Rust or any other language that compiles to a WebAssembly
  component. MOO code calls them with `wasm_call()`; see
  [the authoring guide](docs/wasm-builtins.md).
- Profiles of a running server in terms of MOO verbs, readable with
  `go tool pprof`, and Prometheus metrics.

Barn strings are Unicode text, where ToastStunt strings are bytes. This is
deliberate: `length("é")` is 1 in Barn. If your MOO's code behaves differently in
some other way, please [open an issue](https://github.com/MongooseMoo/barn/issues).

## Running your MOO on it

```sh
bin/barn serve --db game.db --listen tcp://:7777
```

Barn never writes to the database file you give it. It saves to `game.db.new`
every hour and at shutdown. Start from that file next time.

`--listen` can be repeated, one URL per listener:

```sh
bin/barn serve --db game.db \
    --listen tcp://:7777 \
    --listen 'tls://:7443?cert=cert.pem&key=key.pem' \
    --listen 'wss://:8443/moo?cert=cert.pem&key=key.pem'
```

Other flags you are likely to want:

| Flag | Purpose |
|------|---------|
| `--config <file>` | Server options, [listed below](#server-options) |
| `--checkpoint-interval <seconds>` | Time between saves when the database has no `$server_options.dump_interval` (default 3600; 0 turns them off whatever the database says) |
| `-O`, `--no-outbound` | Stop MOO code from opening outbound connections |
| `--log-dir <dir>` | Where JSON logs go (default `logs`) |
| `--operator-addr <addr>` | Prometheus `/metrics`, `/livez` and `/readyz`; picks a free local port unless you set it |
| `--debug-addr <addr>` | Profiles, counters and contention reports, also on a free local port by default |

`bin/barn serve --help` has the rest.

### Upgrading while people are playing

Leave the old server running and start the new build with the same database and
listeners:

```sh
bin/barn serve --db game.db --listen tcp://:7777
```

The new process finds the running one through a private directory next to the
database. The old server saves the world, the new one loads it, and then the
listening ports and players' sockets are passed straight from one process to the
other. The old process exits.

Players see a pause while the database loads. Whatever they type during it is
kept and runs afterwards. TLS sessions continue without a new handshake,
suspended and forked tasks carry on, and a task waiting in `read()` is still
waiting. If the new server can't load the world, it exits and the old one
carries on.

This works on Linux and Windows, and under systemd as `systemctl reload`. A few
things can't be moved, such as open file handles and `curl()` calls in progress.
[The upgrade guide](docs/upgrading-a-running-server.md) lists them and has a
unit file.

### When something goes wrong

Every run writes a structured log. `barn_logs` prints the parts that matter,
with MOO tracebacks:

```sh
go build -o bin/ ./cmd/barn_logs
bin/barn_logs --level error     # what failed in the last run
bin/barn_logs --group           # repeated tracebacks, counted
```

For a server that is slow, see [workload diagnostics](docs/workload-diagnostics.md)
and [the debug listener](docs/operator-http.md).

### Going back to ToastStunt

Barn saves in ToastStunt's database format, so you can go back.
[The guide](docs/going-back-to-toast.md) has the steps. They include finding
verbs that call builtins only Barn has, and dropping suspended tasks that
ToastStunt cannot load.

## Looking inside a database

These commands read a database and exit. They don't open any ports.

```sh
bin/barn eval --db game.db 'return #0.name;'
bin/barn verb-code --db game.db '#0:do_login_command'
bin/barn obj-info --db game.db '#2'
bin/barn grep-verbs --db game.db 'notify\('
```

`bin/barn help` lists the others.

## How we know it matches ToastStunt

ToastStunt decides what is correct. The
[conformance suite](https://github.com/MongooseMoo/moo-conformance-tests)
records what ToastStunt does, and Barn has to pass it before a pull request
merges. CI also:

- passes one world back and forth between Barn and ToastStunt, restarting on
  each other's saves
- has ToastStunt load a Mongoose database that Barn saved, and compares the two
  worlds
- runs concurrent tasks and checks the results with
  [Elle](https://github.com/jepsen-io/elle) to show that some one-at-a-time
  order explains them
- crashes and pauses the server under load with
  [Jepsen](https://github.com/jepsen-io/jepsen) to test its saves

Fuzzers run separately, some of them comparing Barn's answers with ToastStunt's.

## Working on Barn

```sh
make build           # every tool, into bin/
go test ./...
make conformance     # on Linux or WSL
```

`make conformance` needs [uv](https://docs.astral.sh/uv/) and a checkout of
[moo-conformance-tests](https://github.com/MongooseMoo/moo-conformance-tests)
beside this one. To change behaviour, first write a conformance test that passes
on ToastStunt, then make Barn pass it. [AGENTS.md](AGENTS.md) has the full rules.
Before tagging a release, run the **Test release archives** workflow and check
that all five platforms pass.

| Path | Contents |
|------|----------|
| `parser/`, `compiler/`, `bytecode/`, `vm/` | MOO source to bytecode, and the interpreter |
| `builtins/` | Builtin functions |
| `engine/`, `task/` | Running tasks: fork, suspend, retry |
| `db/store/` | The object store and its snapshots |
| `db/format/` | ToastStunt database files |
| `server/`, `internal/listener/` | Connections, login, upgrades |
| `spec/` | [How ToastStunt behaves](spec/README.md), written down |
| `docs/` | [Guides](docs/index.md) |

Barn is written by AI coding agents, Claude Code and Codex, under one
developer's direction. Their notes, plans and measurements are in `agent-notes/`,
`plans/` and `experiments/`.

## Server options

`--config` takes a file with one `KEY = VALUE` per line. Lines starting with `#`
are comments. An unknown or repeated key stops startup. There are examples in
`profiles/barn/`.

| Option | Default | Purpose |
|--------|---------|---------|
| `OUTBOUND_NETWORK` | `1` | Allow `open_network_connection()` and `curl()` |
| `OUTBOUND_ALLOWLIST` | empty | Private addresses those two may reach; they are [refused by default](docs/builtin-descriptors.md#default-policy) |
| `BUILTIN_CAPABILITIES` | all | [Families of builtins](docs/builtin-descriptors.md#default-policy) to include |
| `PROMOTE_NUMBERS` | `0` | Allow arithmetic that mixes integers and floats |
| `VALID_INCARNATION` | `0` | Two-argument `valid(object, incarnation)`, from Mongoose's ToastStunt fork |
| `PROTECT_WAIF_SLOTS` | `0` | Don't reuse an object number while a WAIF's owner or class refers to it |
| `RESPOND_TO_WAIFS` | `0` | `respond_to()` accepts WAIFs and always returns the definer and names, as in Mongoose's ToastStunt; stock ToastStunt raises `E_INVARG` for a WAIF |
| `OFFLINE_URL_CODING` | `0` | `url_encode()` and `url_decode()` work with outbound networking off, as in Mongoose's ToastStunt; stock ToastStunt raises `E_PERM` |
| `WASM_DIRECTORY` | empty | Directory of WebAssembly builtins, same as `--wasm-dir` |
| `SQLITE_CACHE_KIB` | `262144` | Page cache for each `sqlite_open()` handle |
| `WEBSOCKET_COMPRESSION` | `0` | Compress WebSocket messages; costs about 1.2 MB per connection |
| `COMMIT_LOG` | `0` | Save every change between checkpoints, so a crash loses about a second instead of everything since the last one |
| `COMMIT_LOG_INTERVAL_MS` | `100` | How often the log is written and synced |
| `COMMIT_LOG_WARN_BEHIND_MS` | `1000` | Log a warning when the oldest unsaved change is older than this |
| `COMMIT_LOG_CHECKPOINT_MIB` | `1024` | Ask for a checkpoint when a log file reaches this size; the checkpoint starts a new file |
| `COMMIT_LOG_DIRECTORY` | the database path with `.commitlog` added | Where the log files go; never share it between databases |
| `COMMIT_LOG_IGNORE_DAMAGE` | `0` | Start from a damaged log anyway, keeping only the changes before the damage |
| `CONFLICT_CENSUS` | `0` | Record which tasks made each other rerun; costs time and memory |
| `ADMISSION_LIMIT` | `GOMAXPROCS` | How many tasks run at once |
| `ADMISSION_PRINCIPAL_LIMIT` | same as the limit | How many of those one player may hold |
| `ADMISSION_INPUT_WEIGHT` | `3` | Share of the server for player input |
| `ADMISSION_BACKGROUND_WEIGHT` | `1` | Share for background tasks |
| `ADMISSION_ANONYMOUS_WEIGHT` | `1` | Share for connections that haven't logged in |
| `ADMISSION_SYSTEM_WEIGHT` | `1` | Share for system work |
| `ADMISSION_COMMAND_YIELD_MS` | `0` | Longest time a player's next line waits behind a command that keeps yielding with `suspend(0)`. At 0 it can run as soon as the command suspends |

### Spell checking

`spellcheck()` needs Aspell and a cgo build. On Debian, install `libaspell-dev`
and `aspell-en`, then run `go build -tags aspell -o bin/ ./cmd/barn`. On Windows,
install the MSYS2 packages `mingw-w64-x86_64-aspell` and
`mingw-w64-x86_64-aspell-en`, put MinGW64 GCC on your PATH, and run
`./scripts/build-windows-aspell.ps1 -Prefix C:\msys64\mingw64`. Keep the whole
output directory together, because it holds the dictionary and DLLs.

## License

[MIT](LICENSE)
