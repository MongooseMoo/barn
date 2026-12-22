<!-- codex-stop: 01a29c15-55ae-7a10-91ab-ed74f6e3a846 -->
- [x] Verify reported PCRE inputs with managed Toast and reproduce on Barn | Evidence: pcre_parity.yaml with admission passed 5 on Toast and failed 4 of 5 on unmodified Barn.
- [x] Fix pattern semantics, replacement flags and caught PCRE errors with tests | Evidence: managed Barn passed the same five checks as Toast, including the original 28 pattern differences.
- [ ] Commit, push and open a Barn PR
- [ ] Follow PR checks to completion

# Goal
Resolve all the PCRE issues and PR the work.

## State
All 28 #2428 examples reproduced. On the original branch builtins/regexcache.go:138 translated patterns to regexp2, which accepts different syntax. builtins/pcre.go:39 and :447 discarded compile diagnostics. The option switch at :424 rejected unknown replacement flags.

Replaced translation with the pure-Go PCRE2 compiler and matcher. Added pcre_parity.yaml to CI. Focused Go tests passed, including randomized comparisons of Go regexp with PCRE2.

## Decisions and why
One branch for both callers of the same pattern compiler and its error reporting.
Exclude unrelated builtins, merge and deployment.

## Surprises
The error and flag issues also cover other builtins and must remain open. The sibling suite checkout lacked fixture_ports. Both engines ran with the suite main worktree at .tmp/suite and the same 2035-byte Test.db.

## Next step
Publish the branch and follow the PR checks.
