# MOO specification

These documents describe how ToastStunt behaves. ToastStunt is the reference
implementation: when it does something, the specification says so, and when it
does not, the specification does not mention it.

How far another server matches ToastStunt does not belong here. That is recorded
in conformance results and issues.

## Language and server

| Document | Subject |
|---|---|
| [grammar.md](grammar.md) | Grammar and operator precedence |
| [types.md](types.md) | Values, types, and conversions |
| [operators.md](operators.md) | Operators |
| [statements.md](statements.md) | Statements |
| [errors.md](errors.md) | Error values and when they are raised |
| [objects.md](objects.md) | Objects, properties, verbs, and inheritance |
| [tasks.md](tasks.md) | Tasks, limits, suspension, and scheduling |
| [login.md](login.md) | Connections, login, and player hooks |
| [server.md](server.md) | Startup, checkpoints, shutdown, options, and listeners |
| [vm.md](vm.md) | Compiled code, ticks, activations, and unwinding |
| [database.md](database.md) | The database file format |

## Builtin functions

Each builtin is described in one of these files.

| File | Subject |
|---|---|
| [builtins/crypto.md](builtins/crypto.md) | Hashing, encoding, and encryption |
| [builtins/exec.md](builtins/exec.md) | Running external programs |
| [builtins/fileio.md](builtins/fileio.md) | Files |
| [builtins/json.md](builtins/json.md) | JSON |
| [builtins/lists.md](builtins/lists.md) | Lists |
| [builtins/maps.md](builtins/maps.md) | Maps |
| [builtins/math.md](builtins/math.md) | Numbers |
| [builtins/network.md](builtins/network.md) | Connections and network access |
| [builtins/objects.md](builtins/objects.md) | Objects |
| [builtins/properties.md](builtins/properties.md) | Properties |
| [builtins/regex.md](builtins/regex.md) | Regular expressions |
| [builtins/server.md](builtins/server.md) | Server control and information |
| [builtins/sqlite.md](builtins/sqlite.md) | SQLite |
| [builtins/strings.md](builtins/strings.md) | Strings |
| [builtins/tasks.md](builtins/tasks.md) | Tasks |
| [builtins/time.md](builtins/time.md) | Time |
| [builtins/types.md](builtins/types.md) | Type tests and conversions |
| [builtins/verbs.md](builtins/verbs.md) | Verbs |

## What settles a question

1. The ToastStunt source, at the commit recorded in
   [`profiles/toast/stock-wsl-testdb.json`](../profiles/toast/stock-wsl-testdb.json),
   and the behavior of that build.
2. A conformance test that passes on that build. The tests are in the separate
   `moo-conformance-tests` repository. A test named in these documents as
   `server/boot_keeps_tasks.yaml` is under `src/moo_conformance/_tests/` there.
3. These documents.

Tests that have run only on another server do not show what ToastStunt does.

A document that disagrees with ToastStunt is wrong and is corrected here. Source
references name a ToastStunt file and function, not a line.

[The convergence plan](../plans/barn-toast-mongoose-convergence-workstreams.md)
describes how the managed ToastStunt server is run for conformance tests.

## Other references

These help with reading and comparison. They do not settle a question.

- [LambdaMOO Programmer's Manual](https://www.hayseed.net/MOO/manuals/ProgrammersManual.html)
- [ToastStunt documentation](https://github.com/lisdude/toaststunt-documentation)
