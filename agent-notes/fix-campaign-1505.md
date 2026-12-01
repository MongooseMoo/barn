<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix the UTF-8 truncation in #1505. | Evidence: both authored regression tests fail on the original slices and pass with the shared rune-boundary truncation.
- [ ] Open an independent PR and verify green CI.

# Barn #1505 AST diagnostics

## Goal

Preserve UTF-8 character boundaries when truncating AST diagnostics and deliver the independent PR through CI.

## State

`builtinUnparseAST` uses `astBuilder.program` and raises `E_INVARG` with `b.message()` on failure. The default statement case passes the MOO-provided node type to `b.fail` (`builtins/ast.go:1447`). At line 635 that text is sliced at byte 199, which can retain just part of a UTF-8 rune. At line 650 the path is sliced at byte 200 with the same boundary problem. The inspected path callers currently use fixed ASCII keys and numeric indices, so the real producer for the reported failure is the diagnostic body.

## Decisions and why

Keep both byte budgets and the existing path ellipsis, and move a split boundary back to the start of the rune. Exercise the error body through `unparse_ast` and the path boundary with an internal test because its current callers contribute ASCII only.

## Surprises

The issue's unknown node-type example reaches the error body without any normalization before the raw byte slice.

## Next step

Open the PR and monitor its checks.
