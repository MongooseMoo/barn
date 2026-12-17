<!-- codex-stop: 01a27bcb-65fb-7433-8aef-40e126286c80 -->
- [x] Verify the upstream pending HTTP read case. | Evidence: moo-conformance-tests #347 merged after 13 successful checks. Managed Barn and stock Toast each passed 41 HTTP and admission tests locally.
- [ ] Adopt the suite and verify all Barn shards and merge checks.

# Goal
Use the conformance case that verifies a pending read_http wakes on disconnect independently of the wizard's boot_player result.

## State
Three Barn merge groups (#2321, #2323 and #2324) failed the old boot assertion with E_INVARG. The new case checks both operations.

## Decisions and why
CI reads .github/conformance-suite.sha. Adopt the merged upstream revision and keep every intervening case, including map markers and checkpoint-held suspensions.

## Surprises
The old case also left a suspended fork unrelated to the HTTP reader.

## Next step
Inspect the admission and conformance results for every shard and the merge group.
