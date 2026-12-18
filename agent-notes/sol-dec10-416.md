<!-- codex-stop: 01a2627b-688e-7ed1-932b-637e861e4800 -->
- [x] Identify current destination policy and integration dependencies. | Evidence: shared config predicate and canonical admission probe traced below.
- [x] Verify allowed and denied destinations with controlled fixtures. | Evidence: three focused race repeats and positive managed admission/fixture pair.
- [x] Commit and draft the change. | Evidence: local implementation and draft in this note.
- [x] Reserve exact managed fixture endpoints and pass them to Barn before startup | Evidence: six targeted managed passes and both cross-engine directions pass against the local companion.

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
## Managed fixture integration follow-up

Verify how the pinned harness allocates and advertises its own synthetic endpoints before Barn loads its policy. Record scoped admission and fixture evidence from the corrected managed path.

The pinned suite already passes the managed server's primary `{port}` into its command. The two ordinary secondary-listener outbound tests in network_matrix.yaml allocate their ports after startup. The hosted capability probe and three other packaged cases use the primary port. Implement the remaining secondary reservation in an isolated local companion worktree based on the suite pin, and use Barn's usual configuration parser for exact fixture allowances.

The suite companion reserves TCP ports only for selected, explicitly annotated `allocate_port` steps. It holds those reservations until the owning step requests its port and supplies their numbers through `{fixture_ports}`. The Barn launcher passes the primary and reserved ports as exact IPv4-loopback entries in a per-server config derived from the existing test profile. The startup argument route keeps its original ordering, and the launcher execs Barn directly for normal signal and restart handling.

The packaged, supplemental, and cross-engine CI launch paths use the same launcher. The paired suite controller can also invoke it for a Barn candidate that carries it, while still running older Barn revisions through their original command. The new placeholder requires the companion suite revision before the Barn implementation can run in CI.

## Follow-up verification

- Local paired suite run: `6 passed, 140 deselected`. Canonical admission, the primary listener call-shape and connection-name lookup cases, and the two secondary listener cases all ran. JUnit and admission are .tmp/416-companion.xml and .tmp/416-companion-admission.json.
- Outbound-on startup-argument control: `15 passed, 2 deselected`. Outbound-off control: `2 passed, 3 deselected`. Both included admission.
- Ordinary Barn-to-Toast and Toast-to-Barn restart controls: `2 passed, 2 deselected` in each direction.
- Suite managed-server and schema tests on Debian: `187 passed`. The new reservation test also passed on Windows. An initial broader Windows run hit existing fake-process lifecycle tests that do not supply a Windows PID; isolated reservation coverage uses simulated process cleanup.
- Barn launcher unit tests: `Ran 3 tests ... OK`. Harness dispatch tests: `Ran 4 tests ... OK`. Focused policy/network race tests returned `ok` in config, builtins and server. The launcher test checks that the source config stays intact and that generated entries are precisely the three dedicated ports.

## Follow-up draft

**Suite companion — Reserve managed outbound fixture ports before startup**

Reserve ports for explicitly annotated managed fixture steps and expose the finite reservation list to the server command. Release each port when its owning test needs to bind a listener. Extend the paired-controller Barn command to use the candidate's managed fixture launcher when available.

**Barn integration — Provision exact outbound allowances for managed fixtures**

Launch managed Barn with a copy of the existing profile and exact loopback allowances for the primary listener and the harness's reserved secondary fixtures. Preserve canonical admission, outbound-off settings, and the ordinary restart/startup paths. The production destination policy is independent of the test launcher.

Publish and merge the suite companion first, then update Barn's suite pin to the published companion commit before running required CI for #2102. The local test execution uses the companion worktree directly.

The current #2095 head remains open. A fresh dry merge still reports only the shared `server/connection_manager_test.go` content conflict. After #2095 lands, preserve its cancellation contexts and give the independent synthetic peer requests their existing exact test policies, including the TLS-only test request. The harness changes compile and pass independently.
