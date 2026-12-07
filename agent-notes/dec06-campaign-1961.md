<!-- codex-stop: 01a24e13-40ff-7db0-aef2-dfb28c5281df -->
- [x] Verify Toast oracle with capability admission | Evidence: 30 passed, 2 deselected
- [x] Implement and test all ten operations | Evidence: focused Go regressions passed and managed Barn reported 30 passed, 2 deselected
- [x] Draft the pull request | Evidence: draft below

## Goal

Resolve Barn issue #1961 in the assigned worktree.

## State

The managed WSL Toast and Barn runs each passed 29 cases covering all ten reported operation families and the capability admission test. The packaged `Test.db` fixture was 2035 bytes with SHA-256 `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e`. Local raw evidence is in `.tmp/issue-1961/toast.xml` and `.tmp/issue-1961/barn.xml`. The first 27 Go cases reproduced the bare exception before the fix. The final Go regression also covers stock mixed numeric ordering and the reported operand when an anonymous object is the upper map range bound.

## Decisions and why

Reuse `typeMismatchError` at the reported sites. Mixed integer/float comparison in the stock profile uses the regular `E_TYPE` path, as verified by the managed Toast oracle. Toast uses different orders for the expected types of a range receiver and an index marker receiver. Property access selects the reported expected type from the rejected operand's type, even when the property name is valid.

## Surprises

For a map range with an invalid lower bound and a valid anonymous-object upper bound, Toast describes the upper bound in the mismatch. The regression covers this selection.

## Next step

Campaign parent publishes the branch and monitors the PR.

## PR draft

**Title** Fix type mismatch details in ten VM operation families

Closes #1961

Return the Toast-compatible `E_TYPE` message and `{{expected}, got}` payload for range loops, ordering, membership, negation, nested assignment indexing, range reads, property access and assignment, fork delays, index markers, and collection iteration.

The focused Go regressions passed. The managed WSL Toast and Barn runs each reported `30 passed, 2 deselected`, including capability admission.
