<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Inspect current and prior deadline coverage | Evidence: #2124 checks after compilation and around matches, but several independent calls can start after synchronous preparation expires.
- [x] Verify the focused fix | Evidence: three repetitions of the six selected builtin budget, literal and RE2 tests passed.

## Goal

Prevent new PCRE compile or search work from starting after the existing
elapsed budget has expired during preparation.

## State

Ordinary benign paths only. Preserve the existing engine and error policy.

The new checks run between the literal scan and the subsequent prefilter or
RE2 call, after rune preparation before the next independent operation, and
after sed options are normalized before the mode-aware cache lookup. The
replacement-template path was already gated on entry to replacement, and
the later UTF-8 coordinate conversion was already gated before the string
search. The literal `s/pcre preparation fixture/x/m` regression verifies
that an expired call returns E_INVARG without inserting its cache entry and
that the same call returns `x` within budget.

## PR draft

**Check the PCRE deadline at preparation boundaries**

Check the existing elapsed deadline before launching a new search after
literal or rune preparation, and before compiling a replacement pattern
after sed option processing. A focused literal replacement regression
verifies an expired request skips compilation and an in-budget request
keeps its result. Refs #1661.
