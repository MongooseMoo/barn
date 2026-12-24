# Builtin descriptors and capabilities

Each builtin family owns its implementation and descriptors in the same Go file.
`builtins.Descriptors()` assembles them in the historical name order in
`builtins/catalog.go`; that order defines the bytecode ABI. Construction helpers
provide ordinary public, transactional core defaults and explicit policy overrides.
`vm.Descriptors()` contributes complete `eval` and `pass` descriptors before
construction. `NewRegistryFromDescriptors` validates every descriptor, rejects
duplicates and layouts larger than 65536 entries, and copies its inputs. The
resulting registry has no registration or replacement API.

Descriptor order defines IDs. The default order preserves the 252 IDs from
`4eacf59`; capability filtering leaves holes rather than reassigning IDs. Append
new descriptors without reordering existing ones. Compilers snapshot the lookup
map, and compiled programs retain its fingerprint through fork extraction and
checkpoint serialization. Execution and snapshot restoration reject a different
fingerprint. Older checkpoints have no fingerprint; preserving the default IDs
and leaving disabled slots empty prevents reinterpretation of those IDs.

## Default policy

Barn enables all implemented families by default, preserving existing callable
extensions. No previously callable builtin is removed by default. Availability
is independent of runtime permissions: `OUTBOUND_NETWORK = 0` does not remove
`open_network_connection`.

With outbound networking enabled, `curl()` and `open_network_connection()`
reject loopback, private, link-local, unspecified and multicast socket
destinations by default. `curl()` checks each new connection while following
redirects. `open_network_connection()` checks the numeric endpoint it dials and raises
`E_PERM` when the policy refuses it. Each refusal is logged once at warn level.
The operator can set `OUTBOUND_ALLOWLIST` in Barn's configuration file to a
comma-separated list of IP addresses or CIDR ranges, optionally restricted
to a port. Use brackets around an IPv6 address or range with a port, as in
`[::1]:8123`. An empty exception list is the default.

When the HTTP proxy environment selects a proxy for a request, `curl()`
returns its usual error map because Barn cannot check the destination resolved
by that proxy. Normal proxy exclusions still apply.

An explicit `BUILTIN_CAPABILITIES` assignment replaces the default set:

```text
BUILTIN_CAPABILITIES = core,barn-extensions,network,sqlite
OUTBOUND_NETWORK = 0
```

| Capability | Builtins |
| --- | --- |
| `core` | Standard base functions, including VM-owned `eval` and `pass` |
| `barn-extensions` | `upcase`, `downcase`, `capitalize`, `implode`, `trim`, `ltrim`, `rtrim`, `unique`, `validate_string_lines`, `mapmerge`, `connection_option`, `finished_tasks`, `waif_owner_count`, `tz_offset`, `ord`, `tochar`, `charname`, `encode_chars`, `decode_chars`, `string_width`, `graphemes`, `coverage_start`, `coverage_stop`, `wasm_call`, `wasm_modules`, `wasm_load`, `wasm_unload` |
| `background-tasks` | `background_test` |
| `allocator-stats` | `malloc_stats` |
| `process-stdin` | `read_stdin` |
| `network` | `open_network_connection`, `curl`, `listen`, `unlisten`, `listeners` |
| `sqlite` | All `sqlite_*` functions |

`none` disables every family. Unknown or duplicate names are configuration
errors. Disabled functions have no compiler/name lookup, dynamic call target,
public introspection entry, or presence claim. `function_info()` visibility is
separate: the existing hidden extensions remain callable when enabled. Runtime
feature reporting and profile manifests obtain builtin presence from the actual
registry, including hidden functions.

Barn's no-argument `function_info()` lists visible functions alphabetically by
name. Its named form returns the same descriptor as the corresponding list
entry. Bytecode IDs use descriptor registration order independently. Stock
Toast lists its registered functions in registration order and exposes a
different set of extensions. When checking shared builtin signatures across
profiles, compare the named rows and account for the selected profile and
runtime options.

The canonical stock WSL Toast oracle does not register `background_test`,
`malloc_stats`, `read_stdin`, or `finished_tasks`. Barn's default availability of
these implementations is an explicit extension policy, not a stock Toast claim.
`builtins/testdata/descriptor_oracle/contracts.yaml` records that oracle census
and independent JSON contracts, including issue #238's third argument.

A checkpoint interrupts a pending `read_stdin()` like a pending connection
read. After restart the call raises `E_INTRPT`. The old process's waiters
consume no lines from the new process. A program can catch the interruption
and request input again.

## Named time zone offsets

`tz_offset(STR zone [, INT time]) => STR` returns a named IANA zone's UTC offset
as a sign and four digits, for example `"-0700"`. The optional time is a Unix
timestamp; when omitted, the builtin uses the current time. Daylight saving is
resolved for that timestamp. An embedded `time/tzdata` database supplies zones
even on hosts without zoneinfo, including Windows.

Unknown zones raise `E_INVARG`, wrong argument types raise `E_TYPE`, and wrong
argument counts raise `E_ARGS`. The builtin belongs to `barn-extensions` and
performs no irreversible effect. The existing `cmd/mongoose_tz` helper remains
available for Mongoose databases that still invoke it through `exec()`.

## Admission and effects

Signatures describe the positional registration checks, with optional union and
variadic rules. Semantic checks still belong to implementations. For example,
permissions and resource validity can reject arguments admitted by a signature.
The hidden `connection_option` extension admits both positional types at dispatch
because its implementation checks connection existence and permissions before
the option-name type. Moving that type check earlier would change `E_INVARG` or
`E_PERM` into `E_TYPE` for the same call.
Fixed-arity argument errors preserve their existing payloads, including plain
errors for extensions that previously validated their own arguments.

Protected-builtin redirection precedes admission and receives raw arguments.
Admission precedes an irreversible effect. Descriptors distinguish ordinary
transactional work, guarded irreversible effects, commit-gate reentry for
`dump_database`/`shutdown`, and implementation-owned SQLite statement boundaries.
`callers` and `task_stack` request line synchronization through their descriptors.

Tests substitute implementations in descriptor lists before construction. No
production mutation API exists for test injection. Callback slots in engine
fixtures allow callbacks to capture their runtime without changing its registry.

Leading argument-count and positional-type checks already guaranteed by dispatch
are omitted from leaf implementations. Semantic checks and their order remain
in the implementation. The construction helpers never run during a call.

## Determinism

Every `Descriptor` declares what its native implementation and any
option-dependent admission can observe when computing a result or error.
Choose the highest class a reachable path needs.

| Class | Inputs |
| --- | --- |
| `Pure` | Explicit arguments only. For example, `abs()` and `salt()` use the supplied values, including the random-data argument to `salt()`. |
| `Snapshot` | Explicit arguments and the task's store transaction, including its staged state. For example, `parents()` and `players()` read through that transaction. |
| `Ambient` | Any other input, including task authority or identity, runtime options or quotas, live store reads, the clock, random state, host resources, or arbitrary code reached through dynamic evaluation. For example, zero-argument `ctime()` reads the clock, and `sqrt()` has option-dependent numeric admission. |

The class describes the native builtin. A protected-builtin redirect runs a
separate MOO verb, whose behavior is outside the native descriptor. A result
classification grants no permission to skip an effect, replay a write, or
cache a call. The separate effect policy remains the authority for irreversible
boundaries. Every `Irreversible` descriptor is `Ambient`.

Catalog construction rejects missing and unknown classes, including for
unavailable or disabled descriptors. The exhaustive test pins every builtin's
class, including `eval` and `pass`. The VM call path does not read this field.
