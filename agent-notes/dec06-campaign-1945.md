<!-- codex-stop: 01a24dd8-274f-7c72-bad7-d345dad16558 -->
- [x] Implement scalar string-row extraction for issue #1945 | Evidence: `builtins/lists.go` uses `StrCharLen` and `CharSlice` for the integer-index string-row branch.
- [x] Verify the focused regression and benchmark | Evidence: `PASS` and `ok github.com/MongooseMoo/barn/builtins 0.941s`; benchmark results below.
- [x] Draft the PR for campaign publication | Evidence: PR draft below.

## Goal

Optimize scalar slice row extraction while preserving current bounds and byte semantics.

## State

The original integer-index branch of `builtinSlice` constructed a `CharView` for each string row. `NewCharView` builds the complete `CharOffsets` table for multibyte strings. The scalar branch now uses the cached character count and extracts only the requested character.

## Decisions and why

Use the cached character count for the bounds check and single-byte decision. The existing `CharSlice` walks only to the requested character and returns the original bytes.

## Verification

`go test ./builtins -run '^TestSliceScalarStringRows$' -bench '^BenchmarkSliceScalarStringRows$' -benchtime 200ms -benchmem -cpu 1 -count 1` passed before and after the change. The benchmark checks every returned character on each iteration. One sample per build on Windows/amd64, Ryzen 9 5950X:

| Bytes per row | Before ns/op | After ns/op | Before B/op | After B/op | Before allocs/op | After allocs/op |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 64 | 8111 | 1675 | 10672 | 1456 | 34 | 18 |
| 4096 | 342750 | 1702 | 656816 | 1456 | 34 | 18 |
| 32768 | 2838986 | 1637 | 4326832 | 1456 | 34 | 18 |

## PR draft

**Avoid offset tables for scalar string-row slices**

Use the cached character count to check bounds for scalar `slice(rows, i)`. Index single-byte strings directly and use the existing UTF-8-aware slice helper for multibyte strings. The regression covers ASCII, multibyte characters, malformed bytes, and out-of-range indices.

The focused test passed. For sixteen reused 32,768-byte rows, the benchmark went from 4,326,832 to 1,456 B/op and from 34 to 18 allocs/op.

Closes #1945

## Next step

The campaign lead publishes the commit and queues the PR after exact-head checks.
