<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Identify current destination policy and integration dependencies. | Evidence: shared config predicate and canonical admission probe traced below.
- [x] Verify allowed and denied destinations with controlled fixtures. | Evidence: three focused race repeats and positive managed admission/fixture pair.
- [x] Commit and draft the change. | Evidence: local implementation and draft in this note.

## Goal

Apply the existing outbound destination policy to the exact resolved address used by open_network_connection.

## Profile and initial design

Merged #1648 applies immutable operator exceptions and default deny ranges to curl. The same predicate now checks the selected numeric endpoint before the outbound connection socket call. The production resolver selects the same family and first address, and the production dialer receives the checked address and port directly.

The managed `profiles/barn/outbound-on.conf` declares the builtin enabled and has no destination exception. The companion harness chooses actual listener ports inside `runner.py` at `allocate_port` steps, after the engine starts with its operator config. A blanket loopback exception would alter the existing profile's protection. The local managed check will use only one explicit fixture endpoint, while a full suite handoff needs the harness to arrange exact endpoint allowances.

The first managed attempt allowed the fixture port and stopped at `admission::feature.connectable_listener_port` with `E_INVARG`. The canonical admission probe calls `open_network_connection("localhost", available[1]["port"])` on the harness's distinct primary listener. The local rerun gives the managed server a known primary port and explicitly allows exactly that port and the fixture port. It keeps the admission test and comparison policy intact.

## Verification

Three race repetitions passed (`ok …/config 1.783s`, `ok …/builtins 3.206s`, `ok …/server 10.584s`). The policy table injects both resolution and the dial function. Denied addresses, port mismatches, mapped addresses and a denied first answer never call the dial function. In the permitted cases the dial callback receives exactly the resolved numeric endpoint, with `net.Pipe` in place of a socket. Existing real connection tests explicitly allow only their own synthetic loopback peer's port.

The managed run with a known primary listener and one synthetic listener passed (`2 passed, 2 deselected, 1 warning in 10.44s`). Raw outputs, admission records and fixtures are `.tmp/416-*` and `.tmp/outbound-policy-fixture`. The regular profile and full managed suite still need integration. `find_free_port` chooses test ports at execution time, while Barn loads its allowlist at process start. The harness needs to provide the actual primary endpoint and assign owned fixture ports before starting the engine, or securely provide exact fixture endpoint updates through an operator-controlled test harness facility. The existing tests and capability admission stay enabled; there is no profile-wide loopback exception.

## Integration

Current master dry-merges without conflicts. The independent #2095 cancellation patch dry-merges production code but conflicts in `server/connection_manager_test.go`. Retain #2095's context arguments and new caller/shutdown cancellation subtests, and attach each synthetic peer's exact `Policy: peer.allowlist(t)` to its dial request, including the pending TLS request inside the new table. The final patches need joint verification once the integration order is settled. Keep #416 open until normal managed admission and the dynamic fixture cases have exact allowances in CI.

## Pull request draft

**Check outbound connection destinations before dialing**

Apply the existing outbound destination policy to the selected numeric socket address used by `open_network_connection()`. The operator's exact address, range and port exceptions still apply. Offline tests verify socket-denial decisions without dialing prohibited destinations. The managed fixture passed with explicit allowances for its own two endpoints. Refs #416.
