<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1486 | Evidence: The focused managed Mongoose Toast run passed three tests. Two Barn regressions reproduced the reverse lookup defects before the repair and passed afterward.
- [ ] Verify PR checks and merge of the reverse lookup fix

# Barn #1486

## Goal

Confirm and disposition Barn #1486.

## State

Both verified WSL Toast source trees call outbound DNS, connect, and TLS synchronously in `src/network.cc`. Stock `src/server.cc:1451` returns a C int from `server_int_option`, and `src/timers.cc:158` takes unsigned seconds for the `src/network.cc:1122` call. Barn's `serverIntOption` returns int32 and `outboundConnectTimeout` converts it to uint32. No verified compatibility contract supports a 300-second limit, treating zero or negative as an absent property, or suspending this Toast-synchronous builtin.

Mongoose Toast `src/server.cc:3007` sends `connection_name_lookup` through `background_thread`, holding the original connection handle until cleanup. Barn `builtins/network.go:1460` performs reverse DNS inline and allows rewrite without a transaction effect boundary. The threaded Barn path should publish the lookup only after the slice commits. Inline rewrites should cross the existing irreversible-effect boundary.

The managed Mongoose Toast run reported 3 passed (capability admission and packaged lookup with and without rewrite). The JUnit and admission evidence are in `.tmp/conformance`.

[PR #1539](https://github.com/MongooseMoo/barn/pull/1539) is open and running CI. GitHub reports no closing issue references.

The first build reported `server/review_server_test.go:12:2: "github.com/MongooseMoo/barn/types" imported and not used` after the fixture stopped converting a connection ID to a MOO object ID. The correction removes the stale import from that fixture.

## Decisions

Defer the reverse lookup through the existing commit-gated threaded runner, with the exact admitted connection captured before suspension. For synchronous execution, cross the irreversible-effect boundary only if the call requests a rewrite.

Leave the outbound part open. Barn's negative timeout widening and synchronously held worker were confirmed in source and match the current Toast implementation. Barn has no documented positive limit for the option. Moving the dial into the existing suspension mechanism would introduce an observable task yield and replace asynchronous raised-error details with only the error code. Moving it into a goroutine and waiting inline would still hold the same scheduler worker. Deciding and implementing a different outbound contract is separate from this verified lookup repair.

## Next step

Publish a PR referencing #1486 without auto-closing it. Verify conformance, Elle, the merge queue, and that the remaining issue stays open.
