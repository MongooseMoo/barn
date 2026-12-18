<!-- codex-stop: 01a2627d-8a1c-7052-a4f0-8cfae170b0da -->
- [x] Identify and retain the four generated artifacts | Evidence: private copies match all four original Git blob IDs.
- [x] Fix the generating test | Evidence: the original test emitted one matching blob into its invoking directory; the fixed test file passed all six cases and left that directory empty.

# Goal

Remove accidental checkpoint test output from the outbound checks branch.

## State

The merge introduced four temporary configuration files. Nothing tracked reads their names. The fake harness used its invoking directory as the server directory, while the managed harness owns and cleans its temporary directory.

## Decision

Give the fake harness its test-owned directory. Preserve all four files in the private campaign evidence before removing them from Git. Leave launcher behavior and test assertions unchanged.

## Next step

Coordinator handoff for publication on the existing PR.
