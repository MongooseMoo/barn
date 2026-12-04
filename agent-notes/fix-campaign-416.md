# Issue 416

## Goal

Trace outbound destination authorization and verify defensive policy through offline fixtures.

## State

The previous default HTTP client followed redirects via a transport that did not validate socket destinations. The target policy validates the resolved socket address for every direct connection. A proxy resolves the destination independently, so a request selecting a proxy must fail closed rather than silently switching to direct.

The current raw builtin no longer waits for an accepted connection on Barn: `server/connection_manager.go:863–945` resolves the requested family, dials its first address, and registers the actual outgoing socket. Open PR #1563 changes pending-dial shutdown ownership. The named managed Barn receipt 46683530123 confirms admitted public conformance rows expect successful loopback connections on harness-selected dynamic ports, including `open_network_connection_loopback_records_outbound_state_and_boots_cleanly` and `open_network_connection_enabled_three_args_accepts_options_map`. A static wildcard loopback exception would weaken the requested protection, and disabling the rows would hide the behavioral change. Keep that builtin's policy integration pending a managed exact-endpoint configuration mechanism. Proceed with the independently verifiable curl path and reusable config policy.

## Decisions and verification

The configuration accepts IP and CIDR exceptions with an optional port. The socket callback sees the resolved numeric address, normalizes IPv4-mapped addresses, applies the default restricted categories, and reports the first refused candidate per curl invocation. The curl transport preserves normal connection reuse within a session's stable policy; replacing or closing that policy retires its idle connections. A request selecting an environment HTTP proxy returns a clear existing-style error map. No silent direct fallback is attempted; environment exclusions still select direct requests as before.

Offline test-only DNS and pipe fixtures exercise default denial, one redirected request, exact exception and different-port refusal, proxy refusal before a dial, and per-policy transport ownership. No socket, external network, or discovery execution was used. Ten race-enabled repetitions of the five new tests completed successfully (`ok github.com/MongooseMoo/barn/config 1.691s`, `ok github.com/MongooseMoo/barn/builtins 1.983s`, exit 0). The two preexisting local HTTP fixtures now allow only their ephemeral test-owned listener and retain their existing payload/accounting expectations in hosted CI.

## Next step

Publish the curl-only portion for hosted CI. Leave #416 open for raw net connection mapping to E_PERM, denial warnings, and exact-port managed conformance integration. Do not authorize all localhost ports or any test skipping.

## Hosted correction

Initial hosted unit job 142866922474 failed the existing quota and inflight-cancellation fixtures because they lacked allow-list entries for their test-owned loopback listeners. A separate ingress checkpoint fixture only checked for a normal result, which also accepts the error map. These cases now use the same exact fixture-port helper, including the latter with a required response body, so they exercise their original paths.

Replacement hosted Linux job 142874303319 reported only the new ingress body assertion. It correctly returned `hello~0D~0Aworld~0Atrailing~0D~7Etilde~00~FF` for the preexisting raw bytes; the expected assertion transcribed the LF after “world” as CR and omitted the CR after “trailing.” Both quota and cancellation fixtures passed on that same job. After correcting the literal, the named quota, cancellation and ingress fixtures passed ten race-enabled repeats (`ok github.com/MongooseMoo/barn/builtins 2.659s`, exit 0) using only the existing test-owned ephemeral fixtures.
