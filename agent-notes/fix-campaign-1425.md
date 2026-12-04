<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm repeated work on the production parser using ordinary MOO source. | Evidence: ParseExpression runs the full lexical lookahead at every nested brace. Baseline depth 32 used 1,400 allocations and 63,835 ns per parse.
- [x] Preserve parsing semantics and prove the improvement with a bounded focused regression. | Evidence: nested optional-scatter precedence and lexical error ordering passed five runs. Depth 32 used 222 allocations and 20,578 ns per parse.
- [ ] Publish, pass CI, merge and verify closure.

# Barn issue 1425

## Goal

Avoid repeated lexer work on nested brace groups while preserving the parser's list/scatter behavior.

## State

Wave 27 released. Worktree cut from fetched origin/master after #1547.

`parser.go:133` calls `scatterAhead` for every brace prefix. At `parser_stmt.go:624` that clones the lexer and relexes through the next close at the brace's delimiter depth, including every nested list already scanned by its parent. Baseline strings in a four-field list at depths 1, 12, and 32 took medians 5965, 19426, and 63835 ns/op, with 36, 300, and 1400 allocations/op. The reader and lexical diagnostic positions will continue to come from the original parser lexer.

The lookahead now records positive optional-scatter starts and how far it scanned. A nested brace within that range reuses the classification. The speculative scanner tracks all delimiter depths as before and caps its brace frames at the existing parser limit. It still runs once per outer brace region, leaving the real lexer's cursor and diagnostic state untouched. The #1557 open lexer allocation repair touches lexer source only and has no shared changed files.

The Windows benchmark used an ordinary four-string list with a quoted string and delimiter text. Old to new median ns/op and allocations/op over five samples were depth 1 5965 to 5882 and 36 to 35, depth 12 19426 to 10299 and 300 to 101, depth 32 63835 to 20578 and 1400 to 222. The focused tests exercise a nested optional-scatter default inside a map value and tighter expression, and a malformed brace group before a later lexical error. Both passed five runs.

## Next step

Publish the independent branch for the full parser and MOO conformance CI.
