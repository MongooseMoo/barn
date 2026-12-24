<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2526 with focused coverage | Evidence: TestAncestorsListReuse failed on storage reuse before the change and passed after it. The median direct 20-level benchmark dropped from 1013 ns and 528 bytes to 15.50 ns and zero bytes over three runs of 50000 calls.
- [x] Publish the issue fix to a separate PR against master | Evidence: PR #2559.
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
perf/store: ancestors() walks the parent chain on every call; Toast keeps the list (12x slower at 20 levels)

## State
The focused regression passes.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
CI caught the missing renewal disposition in store_hot_read_test.go. Renewal carries parent dependencies and rebuilds the cached result. Added a focused check for both parts.

## Next step
Follow the PR checks and verify merge and issue closure.
