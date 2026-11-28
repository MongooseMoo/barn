# perf-1297: pcre_match lags Toast

## Goal
Fix Barn issue #1297 (pcre_match 6.9-14.9x slower than Toast) without changing
Toast-observable behavior; open a PR against master, not merged.

## State
- All four costs addressed except the pcre_cache_stats ledger lock (see
  Decisions). Unit, differential and fuzz tests pass; PR opened against master.

## Findings (issue claims checked against origin/master)
- builtins/pcre.go:51-64: pcreByteOffsets (RuneCountInString), pcreSubjectRunes
  (ValidString) and []rune(mapped) per call: confirmed.
- Issue says StrIsSingleByte proves valid single-byte UTF-8: WRONG.
  types/strchars.go:106 compares character count to byte length, and an invalid
  byte counts as one character, so the one-byte string 0xFF is single-byte but not valid UTF-8.
  StrIsSingleByte may only replace pcreByteOffsets (offsets nil), never the
  validity check that drives the private-use mapping.
- pcre.go:70-91,184-201: fresh NewStr keys "0","match","position",Itoa per
  capture per match: confirmed (NewStr allocates a strRep, types/str.go:32).
- pcre.go:57: pcreMatchMaxIterations -> serverIntOption, two property reads per
  call (store_reads.go:169): confirmed. Clamp to >=100 makes the limit check
  dead for loops < 100.
- regexcache.go: every pcre pattern runs on regexp2: confirmed.
- BenchmarkWave2_PcreMatch named in the issue does not exist in the repo; wrote
  builtins/pcre_bench_test.go BenchmarkPcreMatch with the issue's shapes.
- regexp2 v1.12.0 RE2 mode: \s is tab, LF, FF, CR, space (syntax/charclass.go:41),
  \w and \d are ASCII (ECMA classes); word boundary uses Unicode IsWordChar
  (agrees on ASCII). regexp2 word boundary and ^ see the whole text when
  searching from an offset (runner.go:1544, startpos 0), so slicing text[pos:]
  for Go regexp is only exact for patterns without ^, \A, \b, \B.

## Baseline (go test ./builtins -bench BenchmarkPcreMatch -count=6, CPU load 91% before / 99% after)
raw: scratchpad pcre-before.txt
| case | ns/op | B/op | allocs/op |
|---|---|---|---|
| ShortASCII_Single | ~19.5k | 3056 | 40 |
| LongASCII_Single | ~11.9k | 6088 | 30 |
| ShortASCII_NoMatch | ~520 | 224 | 2 |
| ShortASCII_FindAll | ~47k | 22824 | 302 |
| MongooseURL_NoMatch | ~19.1k | 400 | 2 |
| MongooseURL_Match | ~12.3k | 1480 | 19 |
| NonASCII_Single | ~21k | 3472 | 41 |

## After (interleaved A/B, two test binaries alternated 8x, -benchtime 300ms, load 96% before / 90% after)
| case | before ns/op | after ns/op | before allocs | after allocs |
|---|---|---|---|---|
| ShortASCII_Single | 19952 | 7454 (-63%) | 40 | 21 |
| LongASCII_Single | 13911 | 4039 (-71%) | 30 | 16 |
| ShortASCII_NoMatch | 645 | 356 (-45%) | 2 | 1 |
| ShortASCII_FindAll | 58030 | 34160 (-41%) | 302 | 149 |
| MongooseURL_NoMatch | 20304 | 502 (-97.5%) | 2 | 0 |
| MongooseURL_Match | 12900 | 6404 (-50%) | 19 | 18 |
| NonASCII_Single | 21130 | 21280 (~, p=0.88) | 41 | 35 |
Sequential -count=6 runs at 99% load swung 2x run to run (ShortASCII_NoMatch
294ns in one run, 601ns in the next); the interleaved A/B is the measurement.

## Decisions and why
- Go regexp fast path (builtins/pcre_re2.go) only on ASCII subjects and only for
  a whitelisted syntax subset whose meaning is the same in Go and regexp2 RE2
  mode. ASCII-only because Go's (?i) folds s with U+017F and k with U+212A,
  regexp2's ToLower does not fold U+017F.
- Repeats over a nullable subexpression are refused: the random differential
  test found (a*)* on "a" (regexp2 group 1 "" at 2, Go "a") and
  (?:[^a]{0,1}?\n{0,}|1*|[a-c1])* (regexp2 stops the whole match early).
- $ is Go end-of-text only; patterns with $ use Go only when the subject has no
  newline. ^, \b, \B use Go only for the first search (regexp2 sees text before
  the offset; a sliced Go subject does not); later passes switch to regexp2.
- Lookaround patterns: prefilter = pattern with lookarounds removed (superset),
  plus required literals from its syntax tree. No literal / no prefilter match
  -> {} without regexp2; otherwise regexp2 starts at the prefilter's leftmost
  match start, and findAll stops once the tail holds no required literal.
- Option read pcre_match_max_iterations deferred to pass 100 (limit clamped >=
  100, so the check cannot fire earlier). Removes two property reads from the
  task read set on every call with < 100 passes; value is the same snapshot.
- Group keys and "match"/"position" keys precomputed; entry pair buffer reused
  per call (types.NewMap copies its pairs, types/map.go:778).
- pcre_cache_stats ledger lock NOT changed: RWMutex + atomic hit counter
  measured slower under b.RunParallel (67-69 ns/op vs 39-44 ns/op with the
  Mutex), because every hit still writes the same shared counter. 40 ns is not
  a measurable cost next to a 7 us match. Reverted.
- Known divergence: where regexp2 hits its 2 s wall-clock MatchTimeout (E_INVARG)
  on a pattern the Go path or prefilter handles, the result is now the linear
  time answer. The timeout is load-dependent and not Toast's PCRE2 match limit.
  The differential test skips exactly this case (E_INVARG from regexp2 on an
  ASCII subject, the only source of E_INVARG there).
- pcre_replace untouched. PR #1286 only edits pcreCaptureGroups; the Go path
  refuses every (? construct except (?: and lookaround, so comment groups always
  take regexp2.

## Evidence of identical results
- TestPcreRE2MatchesRegexp2: 39 patterns x 26 subjects x case x findAll, Go path
  vs same pattern with re2/prefilter cleared (regexp2 only), pass limit 100.
- TestPcreRE2MatchesRegexp2Random: 5000 generated patterns (seed 1297). Ran once
  locally with 200000 cases: pass. Path split on 5000: re2 2140, prefilter 2227,
  regexp2 only 595.
- FuzzPcreRE2MatchesRegexp2: 3 min local fuzz, no failure.

## Surprises
- BenchmarkWave2_PcreMatch from the issue does not exist in the repo.
- StrIsSingleByte does not mean valid UTF-8 (see Findings).
- The first prefilter version made MongooseURL_Match 10-16% slower (Go
  MatchString then full regexp2 scan); fixed by starting regexp2 at the
  prefilter's match start and stopping findAll when the tail has no literal.
- Bash heredocs in this environment turned backslash escapes into control
  characters in Go source; edit Go files with the Edit tool.

## Next step
An origin-sensitive assertion inside a lookaround must keep the original
search offset. The managed stock Toast and repaired Barn runs each passed
three tests including admission. The original PR failed one of the three.
Watch required CI on the repaired head before queue admission.
