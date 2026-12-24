<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2517 with focused coverage | Evidence: Managed plaintext plus capability admission passed. The inbound and outbound TLS tests and the connection_info tests passed.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
connection_info() has no "TLS" key, so code that reads it raises E_RANGE

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
None yet.

## Next step
Follow the PR checks and verify merge and issue closure.
