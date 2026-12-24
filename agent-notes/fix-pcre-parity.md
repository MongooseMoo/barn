<!-- codex-stop: 01a29c15-55ae-7a10-91ab-ed74f6e3a846 -->
- [x] Verify reported PCRE inputs with managed Toast and reproduce on Barn | Evidence: pcre_parity.yaml with admission passed 5 on Toast and failed 4 of 5 on unmodified Barn.
- [x] Fix pattern semantics, replacement flags and caught PCRE errors with tests | Evidence: managed Barn passed the same five checks as Toast, including the original 28 pattern differences.
- [x] Commit, push and open a Barn PR | Evidence: MongooseMoo/barn PR #2449 from fix/pcre-parity into master.
- [x] Follow PR checks to completion | Evidence: 34 successful checks on the implementation after the Jepsen memo retry. See PR #2449 for subsequent test-only checks.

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

On the first PR revision builtins/pcre.go:352 rejected empty patterns, :397 and :512 lost template and execution messages, and :687 accepted a fourth delimiter. Two expanded checks failed on Barn. After preserving the pcrs errors and distinguishing ignored flags from delimiters, both engines passed all five checks.

In Jepsen run 50977946666 the memo job timed out fetching Ubuntu package indexes for Graphviz (exit 124). Its aggregate reported the same failure. Both passed on retry.

The final managed candidate includes captures before a reset, duplicate names, a conditional's alternate branch and negative controls for possessive matching and relative references. WSL Toast and Barn each passed six checks including admission.

After #2447 landed, the combined CI build needed strings.Contains for rmatch at builtins/regexcache.go:408 and :423. Integrated master and kept its strings import.

## Next step
Check CI for the combined tree and leave PR #2449 open for review.
