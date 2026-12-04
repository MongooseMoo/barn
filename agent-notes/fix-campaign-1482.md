<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the reported string builtin costs with compatible results. | Evidence: Production callers and focused Unicode, raw-byte, and natural order cases below.
- [x] Run focused compatibility tests and compare allocation and CPU measurements. | Evidence: Three repeats of the focused test and benchmark command returned PASS, builtins 5.884s.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify native two-parent merge and issue closure.

# Barn #1482 string builtin costs

## Goal

Reduce repeated translation and comparison work and avoid per-character allocations in reversal. Preserve Barn string, translation, replacement and sort behavior.

## State

The registered `strtr` scans the same translation keys backward for each input character (`builtins/strings.go:591`), and `strsub` checks a whole character prefix at every position on its folded Unicode path (line 732). The registered `reverse` builds a character slice with one string header per input byte (`builtins/lists.go:449`, `types/strchars.go:71)). The natural string sort comparator reenters the digit-run comparison at each successive position in a run after learning that the full runs match (`builtins/lists.go:648–669`). The single-byte index helpers already perform a first-byte comparison and have no separate defect described in the report.

## Decisions and why

Use ordinary text and small compatibility fixtures, preserving raw byte and Unicode fold behavior.

Long translation mappings index ASCII fold keys in an array and remaining keys in a rune map. Assigning in source order preserves duplicate and deletion behavior. Folded multibyte replacement shares the forward search prefilter without excluding a Unicode character that folds to ASCII. Reverse scans original character boundaries from the end and copies raw bytes. Natural sort consumes already compared equal digit runs and retains both ways Toast's comparator orders differing runs.

## Measurements

Windows amd64, Ryzen 9 5950X, one Go processor, three 300 ms repetitions. Baseline and final medians per operation:

| Case | Time before | Time after | Bytes before | Bytes after |
| --- | ---: | ---: | ---: | ---: |
| Long Unicode translation mapping | 311.47 µs | 229.48 µs | 10,944 | 10,816 |
| Folded substitution on mixed Unicode text | 103.40 µs | 55.86 µs | 10,304 | 10,304 |
| ASCII reverse | 125.20 µs | 69.32 µs | 174,144 | 10,304 |
| Unicode reverse | 127.65 µs | 72.33 µs | 174,144 | 10,304 |
| Natural ordering with an equal digit run | 10.34 µs | 0.287 µs | 0 | 0 |

Translation and both reversals dropped one allocation each. The other allocation counts stayed the same. Five focused Go tests passed three repeats, covering ordinary index results, Unicode folding, raw bytes, translation key precedence and deletion, and equal digit runs with and without leading zeroes.

## Surprises

Using only a rune map removed the repeated scan but was slower on the primarily ASCII input with a Unicode translation mapping. Keeping the direct ASCII index restored the measured improvement.

## Next step

Publish the independent pull request and track exact-head CI.
