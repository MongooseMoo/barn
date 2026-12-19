# Release issue 416

Plan: "Job: fix MongooseMoo/barn issue #416 (\"builtins: destination policy for outbound requests (curl can reach loopback and the debug endpoint)\") before Barn's v1.0.0 release." (team-lead brief)

- [x] Port #2102 onto current master and make the refusal raise E_PERM with one warn log: `go test ./config ./builtins ./server -count=1`. Done when a test of the refusal fails first, then those packages pass. | Evidence: `TestOutboundPolicyChecksResolvedDialTarget` failed to build before the port; `TestOpenNetworkConnectionRefusedDestinationRaisesEPERM` failed with E_INVARG "Connection failure" before the E_PERM change; then `go test ./config ./builtins ./server -count=1` ok, `go vet` and `gofmt -l` clean.
- [x] Check the launcher and checkpoint script tests: `python3 -m unittest scripts/test_managed_conformance_barn.py scripts/test_cross_engine_checkpoint.py` in WSL. Done when they pass. | Evidence: Debian WSL, "Ran 9 tests ... OK".
- [x] Run a focused managed conformance selection on Barn with the suite branch (admission, network_matrix, open_network_connection cases). Done when it passes, or the reason it cannot run is recorded. | Evidence: suite branch release/barn-issue-416, Test.db sha256 1a3f23eb..., Barn linux build af2c2ae2..., stock Toast 61dd1799...: Barn 8 passed 4 skipped, Toast 8 passed 4 skipped; skips are the four OUTBOUND_NETWORK-off cases; both network_matrix loopback cases ran.
- [x] Commit Barn with named paths and write the PR draft. Done when `git log --oneline -1` shows the commit. | Evidence: commit "Check open_network_connection destinations against the outbound policy" on release/issue-416; PR draft below.

## Goal

Fix MongooseMoo/barn#416 before v1.0.0: outbound destination policy for
builtins. curl() part landed in #1648; the open_network_connection() part is
left. Open PR #2102 (branch sol-dec10-416) holds a fix; port it onto current
master if right.

## State

Findings so far:

- Still broken on master (dcc15779): `server/connection_manager.go:992-993`
  dials `addresses[0]` with no policy check, and `builtins/connection.go:430`
  builds the request without the operator's `OutboundAllowlist`. So
  `open_network_connection("127.0.0.1", <debug port>)` connects.
- curl() is covered (#1648): `builtins/curl.go:127-139` dials through
  `config.OutboundPolicy.Dialer`, which refuses default-deny ranges and logs once.
- ToastStunt has no destination check: `src/server.cc:2686`
  bf_open_network_connection only checks wizard and options, then
  `src/network.cc:1827` network_open_connection connects. The policy is a
  Barn operator-config hardening, not Toast behaviour; no conformance test of
  Barn-only refusal belongs in the suite.
- #2102 production change is right: it checks the numeric endpoint that is
  then dialed (no TOCTOU between check and dial). It does not do what the
  issue says for a refusal: the error falls into the generic "Connection
  failure" E_INVARG branch (`builtins/connection.go:505-519`) and nothing is
  logged. The issue requires E_PERM and one warn log (builtin, destination,
  programmer). Added here.
- The conformance suite connects to loopback listeners (canonical admission
  `feature.connectable_listener_port` on the primary port, two
  network_matrix.yaml cases on ports from `allocate_port`). With default deny
  they need exact allowances. #2102 adds `scripts/managed-conformance-barn.sh`,
  which writes a per-server config allowing exactly the primary port and the
  harness-reserved fixture ports, and a suite companion
  (local suite branch sol-dec11-416-current-integration, 8df660f, never pushed)
  adds `reserve_before_start` and the `{fixture_ports}` placeholder.
  The suite pinned by Barn (`.github/conformance-suite.sha`) does not know
  `{fixture_ports}`, so the Barn side cannot pass CI until the suite change
  merges and the pin moves.

## Decisions and why

- Ported #2102 rather than writing a second design: it checks the resolved
  numeric endpoint and dials exactly that endpoint, so there is no window
  between check and connect, and it reuses `config.OutboundPolicy` from #1648.
  #2102 is to be closed in favour of this branch.
- Added what #2102 left out against the issue text: a refusal raises E_PERM
  (`builtins/connection.go`, after `cm.OpenNetworkConnection`) and logs one
  warn record `outbound destination refused` with builtin, destination
  (requested host:port), programmer, and `err` naming the resolved address.
- Conformance runs get exact allowances, never a profile-wide loopback rule:
  `scripts/managed-conformance-barn.sh` copies the profile and appends
  `OUTBOUND_ALLOWLIST` with the primary port and the suite-reserved fixture
  ports. Also switched `scripts/check-conformance.sh`,
  `scripts/check-map-conformance.sh` and the CLAUDE.md canonical command,
  which #2102 did not cover.
- No conformance test of the refusal: Toast has no destination policy
  (`src/server.cc:2686`, `src/network.cc:1827`), so it is Barn operator
  config, covered by Go tests.

## Surprises

- The suite half of #2102 was only on an unpushed local suite branch
  (sol-dec11-416-current-integration). Ported as one commit onto suite
  origin/main in branch release/barn-issue-416
  (worktree C:/Users/Q/barn-work/suite-barn-issue-416).
- A cgo cross-build from Windows fails; `CGO_ENABLED=0 GOOS=linux` builds.

## Not converted

- `scripts/repair-conformance-proof.sh` runs a base Barn revision that may
  predate `OUTBOUND_ALLOWLIST`; left on `barn serve`.
- `profiles/barn/profiles.json` command templates and
  `scripts/run-conformance.ps1` (Windows) still launch `barn serve` directly;
  network-loopback cases run through them will now get E_PERM.

## Next step

Order matters: the suite branch release/barn-issue-416 must be pushed and
merged first, then this Barn branch must set `.github/conformance-suite.sha`
to that suite commit before its CI can pass (the pinned suite does not expand
`{fixture_ports}`). Then push this branch, open the PR, close #2102.

## PR draft

**Check open_network_connection destinations against the outbound policy**

Applies the operator outbound destination policy from #1648 to
`open_network_connection()`. The connection manager resolves the host, checks
the first address and port against the policy, and dials exactly that numeric
endpoint; a refused destination is never dialed. A refusal raises `E_PERM`, as
when outbound networking is off, and logs one warn record with the builtin, the
destination, the programmer and the resolved address. Loopback, private,
link-local, unspecified and multicast destinations are refused unless
`OUTBOUND_ALLOWLIST` allows them.

Managed conformance launches go through `scripts/managed-conformance-barn.sh`,
which writes a per-server copy of the profile allowing exactly the server's
primary port and the loopback ports the suite reserves for its own listeners
(`{fixture_ports}`, MongooseMoo/moo-conformance-tests release/barn-issue-416).
There is no profile-wide loopback exception. This ports the change from #2102
onto current master, which this PR replaces.

Checked: `go test ./config ./builtins ./server` pass; the new dial-target
table test and the E_PERM test failed before the change. The launcher and
checkpoint script tests pass in WSL. A managed run of capability admission,
`network_matrix.yaml`, `open_network_connection_call_shapes.yaml` and
`open_network_connection_options.yaml` with the suite branch: Barn 8 passed,
4 skipped (outbound-off cases), stock WSL Toast the same.

Requires the suite change to merge first and `.github/conformance-suite.sha`
to move to it.

Fixes #416

## Pin (team lead, 2026-12-18)

Suite #350 (harness) and #352 (network_matrix rows) are merged; suite main is 7fe709c. The pin cannot move to main yet: master pins 1cc046d (suite PR #348, not yet on main), and main includes #351's generate_json cases, which Barn passes only once barn #2381 lands. Move .github/conformance-suite.sha to a main revision containing #348 after #2381 merges, then open this PR with Fixes #416.

Pin moved (team lead, 2026-12-19): barn #2381 merged, so .github/conformance-suite.sha is now suite 3baba09 on branch release/barn-pin-416, which merges suite main (with #350 harness and #352 network_matrix rows) with master's previous pin 1cc046d (suite PR #348, not yet on main). origin/master merged in; `go test ./builtins ./config ./server -count=1` passes.
