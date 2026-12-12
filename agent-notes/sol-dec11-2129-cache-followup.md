<!-- codex-stop: 01a2627d-8a1c-7052-a4f0-8cfae170b0da -->
- [x] Verify the landed cache behavior and prepared correction | Evidence: checked the merged PR, closed issue, verb-cache interval, and session-owned PCRE statistics directly.
- [x] Verify the focused comparison filter and prepare the local follow-up | Evidence: all six ExclusionTests passed on the fresh master-based worktree and the two comparison scripts match the prepared correction byte for byte.

# Goal

Correct the comparison filter's cache comments after #2130 and guard ordinary operations against accidental exclusion.

## Findings

#2130 merged and #2129 closed. Toast's verb-cache report includes counters and bucket occupancy. Barn's store reports a clear flag and misses for its current interval. Barn caches compiled PCRE patterns and tracks its pattern and case-option lookup statistics per session. Prior lookups can change what `pcre_cache_stats()` observes.

## Decision

Keep the two cache diagnostics excluded for their dependence on engine history. Exercise the filter with plain encoding, PCRE matching, and function enumeration, which remain eligible for normal comparison.

## Next step

Coordinator publication as a follow-up PR against master.
