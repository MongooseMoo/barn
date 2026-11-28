# perf/1262: string builtins lag Toast

## Goal
Fix issue #1262 (strtr, rmatch, match, strsub case-insensitive, index lag Toast 2-40x) without changing results; open a PR against master, do not merge.

## State
All four costs named in the issue are fixed in `builtins/strings.go` plus a one-byte fast path in `types.CharEqual` (`types/strchars.go`). Tests and local gates pass. PR #1344 is open against master (Refs #1262, not merged).

Issue claims checked against `builtins/strings.go` on origin/master:
- `builtinStrtr` (strings.go:392-438): confirmed. Per input character it scans every `from` character with `types.CharEqual` (which re-decodes both runes when folding) and, case-insensitively, `matchCharCase` (strings.go:442-455) returns `string(unicode.ToUpper(rr))`, a fresh string per translated character (3524 allocs/op on a 10 KB subject).
- `replaceAllCaseInsensitive` (strings.go:461-499): confirmed. `CharViewOf` scans the subject, every position calls `CharEqual` per needle character, and unmatched characters are copied with one `WriteString(sv.At(i))` each.
- `builtinIndex` / `builtinRindex` (strings.go:109-229): confirmed O(N*M) `CharEqual` loops even when both strings are single-byte; multibyte strings also build a `CharOffsets` slice (80 KiB for a 10 KB subject) per call.
- `buildMatchResult` (strings.go:736-757): confirmed. Each of the 9 groups gets `types.NewList(...)` (backing array plus `sliceList` header), unused groups included. No-match paths built `types.NewList([]types.Value{})` instead of the shared `types.NewEmptyList()`.
- Sharing one `{0, -1}` list is safe: `types/list.go` sliceList doc says a nil watermark always copies on append; lists are immutable values (`emptyList` is shared the same way). Test `TestMatchUnusedGroupsShared` appends to a shared group and checks it is unchanged.

No open PR touches `builtins/strings.go` or `types/strchars.go` (#1311 touches pcre.go, pcre_re2.go, regexcache.go only).

## Decisions and why
- Fast paths key on character count == byte length (`StrIsSingleByte` / `StrCharLen`, cached on the value), not on ASCII: such strings may hold invalid high bytes (Latin-1). For those, `CharEqual` folding compares only identical bytes, and ASCII case folding leaves a high byte unchanged, so ASCII folding over bytes reproduces `CharEqual` exactly.
- Multibyte strings keep character semantics but walk forward with `charPrefixLen` (no offsets slice). A multibyte character can fold to ASCII (U+212A KELVIN SIGN lowercases to `k`, U+0130 to `i`), so the first-byte filter in `searchChars` only skips a start when both first bytes are ASCII (or bytes differ case-sensitively).
- rindex on multibyte strings scans forward and keeps the last match (character boundaries are only known going forward). The first version of that scan was 34% slower than base when the match is at the end of the string (`rindex_hit/unicode/case_insensitive` 74.6µs to 99.8µs); the inlined first-byte filter in `searchChars` fixed it (now 39.6µs vs base 100.9µs in the final run).
- strtr non-single-byte path: keys each character (`strtrCharKey`: valid rune, lowercased when folding; invalid byte as a negative number) so equality is an int compare, then scans `fromKeys` backward for last-wins. No map: `from` strings are short and a map hash per character would cost more than a short int scan.
- Behaviour check: a scratch differential test (not committed; generator kept at scratchpad `1262-gen-diff.py`) ran origin/master's index, rindex, strtr, replaceAllCaseInsensitive and buildMatchResult against the new code on 400k random inputs drawn from ASCII letters, invalid bytes (`\xc3 \xa9 \xff \x80`, truncated `\xe2\x84`), and multibyte folding characters (é É ö Ö U+212A İ ı ß ſ Σ σ ς emoji), with offsets -9..8 and a 40-byte string limit for strsub. All equal. A planted mutation in strtr's case rule was caught. The committed `builtins/strings_fastpath_test.go` pins the edge cases with explicit values.
- Reused the existing `asciiLower` / `asciiUpper` in `builtins/lists.go` instead of adding copies.

## Surprises
- The scratchpad directory is shared with other agents; my first `before.txt`/`after.txt` used generic names. Renamed to `1262-*` and checked they still held my runs.
- My first expected value for `strtr("éaéb", "éb", "E")` was wrong: default mode is case-insensitive, so `E` takes `é`'s lower case (`eae`). The code matched origin/master.

## Measurements
Workstation CPU load (shared with CI runners) during the final back-to-back run: 57% before base, 59% between, 69% after branch; strsub re-run after its last change at 43%. `-count=6 -benchtime=200ms`, base = origin/master worktree with the same benchmark file. See PR body for the table.

## Next step
PR #1344 waits on CI and review. Not yet measured: the issue's bench_differ Barn/Toast ratio gates, and rmatch's long-subject time (suffix scan, unchanged at about 21 ms). Do not merge from this task.
