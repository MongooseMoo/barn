<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1486 | Evidence: Managed Mongoose Toast passed the three lookup and six lifecycle tests. Barn reproduced the missing effect boundary, and the proposed threaded implementation lost ToastCore login input in managed conformance.
- [x] Verify PR checks | Evidence: GitHub reported all 32 checks SUCCESS on the narrowed PR head.
- [ ] Verify merge of the rewrite effect fix, with issue #1486 remaining open

# Barn #1486

## Goal

Confirm and disposition Barn #1486.

## State

Both verified WSL Toast source trees call outbound DNS, connect, and TLS synchronously in `src/network.cc`. Stock `src/server.cc:1451` returns a C int from `server_int_option`, and `src/timers.cc:158` takes unsigned seconds for the `src/network.cc:1122` call. Barn's `serverIntOption` returns int32 and `outboundConnectTimeout` converts it to uint32. No verified compatibility contract supports a 300-second limit, treating zero or negative as an absent property, or suspending this Toast-synchronous builtin.

Mongoose Toast `src/server.cc:3007` sends `connection_name_lookup` through `background_thread`, holding the original connection handle until cleanup. Barn `builtins/network.go:1460` performs reverse DNS inline and previously allowed rewrite without a transaction effect boundary. Rewrites should cross the existing irreversible-effect boundary before touching the host.

The managed Mongoose Toast run reported 3 passed (capability admission and packaged lookup with and without rewrite). The JUnit and admission evidence are in `.tmp/conformance`.

[PR #1539](https://github.com/MongooseMoo/barn/pull/1539) passed all 32 checks on the narrowed head and entered the native merge queue. GitHub reports no closing issue references.

The first build reported `server/review_server_test.go:12:2: "github.com/MongooseMoo/barn/types" imported and not used` after the fixture stopped converting a connection ID to a MOO object ID. The correction removes the stale import from that fixture.

## Surprises

The next CI run compiled, but the native catalog test detected the changed effect-policy column. MOO conformance shard 2 also reported five ToastCore lifecycle failures, with timeouts or empty command output. The real ToastCore login hook invokes the reverse lookup before its switch or login decision. A focused managed run reproduced a wizard probe timeout on Barn, with the initial wizard socket closing without a player switch. The managed Mongoose Toast fixture passed all six cases after enabling its verified ToastCore fixture feature. Its scheduler dispatches another login slice when no read is awaiting input. Barn's `server/input_processor.go:769–779` explicitly discards pre-login input while another non-read-suspended login task is alive.

## Decisions

Keep `connection_name_lookup` synchronous in this patch and cross the irreversible-effect boundary only if the call requests a rewrite. The regression verifies both that only a rewrite crosses the boundary and that a refused boundary never runs the host lookup. Pin the new implementation-owned effect policy alongside the unchanged descriptor fields.

Leave threading open. Matching Toast's overlapping pre-authentication login task behavior would change Barn's existing per-connection ownership, while waiting for a generic login task to settle could obstruct its `read()` or disconnect path. The initial threaded implementation was removed from the PR after the reproduced regression, without changing the conformance expectations or adding a login-only builtin policy.

Leave the outbound part open. Barn's negative timeout widening and synchronously held worker were confirmed in source and match the current Toast implementation. Barn has no documented positive limit for the option. Moving the dial into the existing suspension mechanism would introduce an observable task yield and replace asynchronous raised-error details with only the error code. Moving it into a goroutine and waiting inline would still hold the same scheduler worker. Deciding and implementing a different outbound contract is separate from this verified lookup repair.

The narrowed fix passed eight managed Barn cases (capability admission, all five ToastCore lifecycle cases, and both lookup cases). Both focused rewrite tests and the catalog fingerprint passed.

## Next step

The queue ejected this PR for a merge conflict. Current master and this PR both amended the native catalog effect fingerprint for separate builtins. The reconciliation preserves the cache statistics and the name lookup effect policies, and the combined fingerprint and focused name-lookup tests pass. Publish the reconciliation, then verify the rerun, queue re-entry, two-parent merge, and that #1486 stays open.
