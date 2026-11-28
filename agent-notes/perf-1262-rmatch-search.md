# perf/1262-rmatch-search

## Goal

Remove the rmatch() search cost left in issue #1262 (PR #1344 covers strtr,
index/rindex, case-insensitive strsub and match/rmatch result allocations).
Results, including capture offsets, must stay identical. PR against master,
"Refs #1262", not merged.

## State

Done, PR opened (see the PR for numbers). Code:

- builtins/regexcache.go: `setAnchoredScanFacts` records on every anchored
  RE2 pattern a first-byte table (`regexpFirstBytes`, nil when the pattern can
  match empty), its maximum match length in characters (`regexpMaxLen`, -1 when
  unbounded) and its program length. Greedy-prefix rightmost entries also carry
  the same pattern compiled anchored (`mooRegexp.anchored`).
- builtins/strings.go: `builtinRmatch` runs `rmatchScan` for every RE2
  pattern: starts from the end, skipping starts whose byte cannot begin a match;
  bounded patterns on ASCII subjects are tried on a maxLen+1 byte window. For
  greedy-prefix patterns on ASCII subjects the scan is budgeted
  (`rmatchAttemptCost`, budget 4 + len/64 units of ~34 ns); when the budget runs
  out, `rmatchScanCost` prices the remaining candidate attempts, and the scan
  continues unbudgeted if they cost at most len(subject) units, else falls back
  to the unchanged greedy-prefix search. Extended (regexp2) patterns unchanged.

Tests (builtins/strings_rmatch_diff_test.go): differential test against a
frozen copy of the master search over 20,000 random short and 200 random long
inputs (both case modes, ASCII, non-ASCII, invalid bytes, Kelvin sign, `$`,
`^`, `%b`, `%B`, extended patterns); budget-fallback cases; first-byte table
and maxLen unit tests. Mutation checks: dropping fold orbits from the
first-byte table, or a window without its lookahead byte, each fail the
differential test at once. Benchmarks: `BenchmarkRmatch`
(builtins/strings_rmatch_bench_test.go). Results in
experiments/2026-11-28-rmatch-search/ (benchstat-go.txt, differ-base/,
differ-new/; transcripts and binaries not committed).

## Decisions and why

- Equivalence: for RE2 patterns without `^`, `\A`, `\b`, `\B` on ASCII
  subjects, a start's leftmost-first match depends only on subject[i:] (the
  remaining assertions look right), and the greedy `(?s:.*)` prefix selects the
  greatest start, so the anchored backward scan returns the same offsets.
- Window: a match of a bounded pattern spans at most maxLen bytes on an ASCII
  subject, and an assertion at its farthest reach looks at most one byte
  further; left-looking assertions see the window start exactly as they saw
  the suffix start. So subject[i:i+maxLen+1] gives the same result as
  subject[i:]. Without the window each attempt pays Go's backtracker bitset
  clear of len(prog)*(suffix+1) bits (regexp/backtrack.go reset).
- Budget, not unbounded scan: an unbounded backward scan is quadratic on
  inputs like rmatch("ax" + 10000 "a", "a.*x"). The first version (budget
  4096 + 2*len, charge = suffix length) made those cases 2x slower than master;
  the cost model bounds the work thrown away by a fallback at ~136 ns plus ~4%
  of the greedy search (budget plus the ~1 ns/byte pricing pass), measured as
  no significant change.
- Cost units from a throwaway probe: anchored onepass attempt ~62 ns flat;
  `a.*x` attempt ~34 ns per suffix byte; greedy search ~43 ns/byte (literal) to
  ~77 ns/byte (`a.*x`) plus ~100-160 ns.
- The pricing pass runs only when the budget runs out: run up front it cost
  long/literal_end ~10 us (reads all 10 KB) even when the first attempt matched.

## Surprises

- The issue's `str_rmatch_10k` workload text is recorded nowhere (issue, PR
  #1344, repo, experiments/). experiments/2026-11-28-rmatch-search/corpus.txt
  reconstructs it as 10k calls on a ~35-byte subject plus 1k calls on ~10 KB.
- After this change the largest rmatch cost on a 10 KB subject is
  buildMatchResult's `types.CharViewOf` (CharCount over the whole subject, 49%
  of long/literal_end) plus `isASCII` (28%). buildMatchResult is #1344's area,
  so it is untouched here.
- PR #1344 edits the two `types.NewList([]types.Value{})` returns in
  builtinRmatch that this change rewrites: whichever lands second needs a
  trivial rebase.
- Extended-pattern timings wobble between runs at 40-100% machine load
  (+12%, +5%, ~) although that path's code is unchanged.

## Next step

None for this branch beyond review. For #1262: rmatch with extended patterns
(`%<`, `%>`, backreferences, regexp2) is unchanged (short_extended ~5.9x
Toast), and buildMatchResult's CharViewOf cost remains for long subjects.
